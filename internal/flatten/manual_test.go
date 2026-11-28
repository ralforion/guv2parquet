package flatten

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/model"
)

// manualFixture: three entities, an elimination and a Gesamt column, with a
// hardcoded override, highlighted cells, comments and an override in a footer row.
func manualFixture(t *testing.T) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	const s = "Sheet1"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	grid := [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta", "C300 Gamma", "Eliminierung", "Gesamt"},
		{"1", "Umsatz", 30, 20, 99, -1, 1}, // C2/D2 formulas, E2 hardcoded; F2/G2 constants (not entity: no rule 1)
		{"1.1", "Inland", 20, 10, 5, 0, 35},
		{"1.2", "Ausland", 10, 10, 5, 0, 25},
		{"2", "Material"},
		{"2.1", "Roh", 1, 2, 3, 0, 6},
		{"2.2", "Fremd", 1, 2, nil, 0, 3},
		{nil, "Summe 2", 2, 9, 3, 0, 9}, // C8/E8 formulas, D8 hardcoded
	}
	for r, row := range grid {
		for c, v := range row {
			if v != nil {
				ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
				must(f.SetCellValue(s, ref, v))
			}
		}
	}
	for ref, formula := range map[string]string{"C2": "C3+C4", "D2": "D3+D4", "C8": "SUM(C6:C7)", "E8": "SUM(E6:E7)"} {
		must(f.SetCellFormula(s, ref, formula))
	}
	yellow, err := f.NewStyle(&excelize.Style{Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"FFFF00"}}})
	must(err)
	orange, err := f.NewStyle(&excelize.Style{Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"FFC000"}}})
	must(err)
	blue, err := f.NewStyle(&excelize.Style{Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"D9E1F2"}}})
	must(err)
	must(f.SetCellStyle(s, "D3", "D3", yellow))
	must(f.SetCellStyle(s, "E4", "E4", orange))
	must(f.SetCellStyle(s, "C6", "C6", blue)) // not a manual colour
	must(f.AddComment(s, excelize.Comment{Cell: "C4", Author: "CO", Text: "per Mail korrigiert"}))
	must(f.AddComment(s, excelize.Comment{Cell: "E4", Author: "CO", Text: "Schätzung"}))
	p := filepath.Join(t.TempDir(), "manual.xlsx")
	must(f.SaveAs(p))
	return p
}

func manualSummary(res Result) []string {
	var out []string
	for _, m := range res.Manual {
		out = append(out, fmt.Sprintf("%s %s %s %s", m.Ref, strings.Join(m.Reasons, "+"), m.Node.Label, m.Column.EntityCode))
	}
	return out
}

func TestManualDetection(t *testing.T) {
	res := flattenFile(t, manualFixture(t), Meta{Scenario: "ACT", LoadTS: time.Unix(0, 0), Values: DefaultValueOptions(), Manual: DefaultManualOptions()})
	want := []string{
		"E2 hardcoded 1 Umsatz C300",
		"D3 fill_color 1.1 Inland C200",
		"C4 comment 1.2 Ausland C100",
		"E4 fill_color+comment 1.2 Ausland C300",
		"D8 hardcoded 2 Material C200", // footer row supplies the values of section 2
	}
	if got := manualSummary(res); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("manual cells:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	manual := map[string]bool{}
	for _, r := range res.Records {
		if r.IsManual {
			manual[str(r.SourceCell)] = true
		}
	}
	if len(manual) != len(want) || !manual["E2"] || !manual["D8"] || manual["F2"] || manual["G2"] || manual["C6"] || manual["E7"] {
		t.Errorf("records with is_manual: %v", manual)
	}
	if res.Manual[2].Comment != "per Mail korrigiert" {
		t.Errorf("comment = %q", res.Manual[2].Comment)
	}
}

func TestManualOptions(t *testing.T) {
	path := manualFixture(t)
	tests := []struct {
		name string
		opts ManualOptions
		want string
	}{
		{"off", ManualOptions{}, ""},
		{"hardcoded only", ManualOptions{HardcodedInFormulaRows: true}, "E2 D8"},
		{"comments only", ManualOptions{Comments: true}, "C4 E4"},
		{"fill colours, case and # ignored", ManualOptions{FillColors: []string{"#ffff00"}}, "D3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := flattenFile(t, path, Meta{Scenario: "ACT", Values: DefaultValueOptions(), Manual: tt.opts})
			var refs []string
			for _, m := range res.Manual {
				refs = append(refs, m.Ref)
			}
			if got := strings.Join(refs, " "); got != tt.want {
				t.Errorf("manual = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestManualReferenceWorkbook(t *testing.T) {
	// inputs are constants in every column (blue font), totals are formulas in
	// every entity column: nothing is a manual correction
	res := flattenFile(t, refWorkbook, Meta{Scenario: "ACT", Values: DefaultValueOptions(), Manual: DefaultManualOptions()})
	if len(res.Manual) != 0 {
		t.Errorf("manual cells in the reference workbook: %v", manualSummary(res))
	}
	for _, r := range res.Records {
		if r.IsManual && r.RecordType == model.RecordValue {
			t.Fatalf("record %s is manual", str(r.SourceCell))
		}
	}
}
