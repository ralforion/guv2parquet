package validate

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/flatten"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
	"github.com/ralforion/guv2parquet/internal/model"
)

const refWorkbook = "../../testdata/GuV_Beispiel.xlsx"

func pipeline(t *testing.T, path string) Input {
	t.Helper()
	sh, err := excel.Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.Detect(sh)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := hierarchy.Build(sh, l, hierarchy.DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	res := flatten.Flatten(sh, l, tree, flatten.Meta{SourceFile: "x.xlsx", SourceSheet: sh.Name, Scenario: "ACT",
		LoadTS: time.Unix(0, 0), Values: flatten.DefaultValueOptions()})
	return Input{Layout: l, Tree: tree, Records: res.Records, Issues: res.Issues}
}

type fx struct {
	v any
	f string
}

func workbook(t *testing.T, grid [][]any) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	for r, row := range grid {
		for c, v := range row {
			ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
			var err error
			switch v := v.(type) {
			case nil:
			case fx:
				if err = f.SetCellValue("Sheet1", ref, v.v); err == nil {
					err = f.SetCellFormula("Sheet1", ref, v.f)
				}
			default:
				err = f.SetCellValue("Sheet1", ref, v)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	p := filepath.Join(t.TempDir(), "v.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func findings(r *Report) []string {
	var out []string
	for _, f := range r.Findings {
		out = append(out, f.String())
	}
	return out
}

func TestValidateReferenceGolden(t *testing.T) {
	rep := Validate(pipeline(t, refWorkbook), DefaultOptions())
	// PLAN §2.3: 0 rollup deviations, 0 calc-total deviations, one warning for Konzernumlagen.
	if rep.Errors() != 0 || rep.Warnings() != 1 || rep.Count("", CheckRollup) != 0 || rep.Count("", CheckCalcTotal) != 0 || rep.Count("", CheckColumnTotal) != 0 {
		t.Fatalf("findings:\n%s", strings.Join(findings(rep), "\n"))
	}
	f := rep.Findings[0]
	if f.Check != CheckNetZero || f.Position != "10. Konzernumlagen (CO)" || f.Entity != "Gesamt" || f.Cell != "H23" ||
		f.Actual != "-920000.0000" || f.Expected != "0.0000" {
		t.Errorf("net-zero finding = %+v", f)
	}
}

func TestValidateSeededFaults(t *testing.T) {
	head := []any{"Nr", "Text", "C100 Alpha", "C200 Beta", nil, "C100 Dup", "Gesamt"}
	in := pipeline(t, workbook(t, [][]any{head,
		{"1", "Umsatz", fx{100, "C4+C5"}, 55, 1, 1, fx{157, "SUM(C2:F2)"}}, // D2: manual override (Σ children 50)
		{nil, "davon IC", 10, 10, 0, 0, 20},                                // thereof: not part of the rollup
		{"1.1", "Inland", 60, 30, 1, 1, 92},
		{"1.2", "Ausland", 40, 20, 0, 0, 60},
		{"2", "Material", "#REF!", "n/a", 0, 0, -9},
		{"3", "Rohergebnis", fx{100, "C2+C6"}, fx{999, "D2+D6"}, 1, 1, 148}, // D7 cached 999 ≠ 55 + 0
		{"4.1.1", "Lücke", 1, 1, 0, 0, 2},                                   // parent gap
	}))
	rep := Validate(in, DefaultOptions())
	want := []string{
		"error [entity_header] E1: value column E has no header",
		`error [entity_header] F1 C100: entity code "C100" in column F already used in column C`,
		"warning [hierarchy] A8: parent gap: position 4.1 has no parent row 4; virtual parent created",
		"warning [hierarchy] A8: parent gap: position 4.1.1 has no parent row 4.1; virtual parent created",
		"error [cell_value] C6 2 Material C100: Excel error value #REF!",
		`warning [cell_value] D6 2 Material C200: text "n/a" is not a number; value NULL`,
		"warning [rollup] D2 1 Umsatz C200: aggregate 55.0000 ≠ Σ children 50.0000 (difference 5.0000) — manual correction?",
		"warning [rollup] G2 1 Umsatz Gesamt: aggregate 157.0000 ≠ Σ children 152.0000 (difference 5.0000) — manual correction?",
		"warning [column_total] G6 2 Material Gesamt: consolidated column -9.0000 ≠ Σ of the entity + elimination columns 0.0000 (difference -9.0000)",
		"warning [column_total] G7 3 Rohergebnis Gesamt: consolidated column 148.0000 ≠ Σ of the entity + elimination columns 1101.0000 (difference -953.0000)",
		"warning [calc_total] D7 3 Rohergebnis C200: calc total 999.0000 ≠ recomputed 55.0000 from its definition (difference 944.0000)",
	}
	got := findings(rep)
	// the duplicate C100 column also duplicates keys; check those separately
	var rest []string
	dupKeys := 0
	for _, g := range got {
		if strings.Contains(g, "[unique_key]") {
			dupKeys++
			continue
		}
		rest = append(rest, g)
	}
	if strings.Join(rest, "\n") != strings.Join(want, "\n") {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(rest, "\n"), strings.Join(want, "\n"))
	}
	if dupKeys != 9 { // 8 positions + 1 thereof row in the duplicate column
		t.Errorf("unique_key findings = %d, want 9", dupKeys)
	}
	if rep.Count(Error, "") != 3+dupKeys || rep.Count(Warning, CheckRollup) != 2 || rep.Count(Warning, CheckColumnTotal) != 2 {
		t.Errorf("errors %d, rollup warnings %d", rep.Errors(), rep.Count(Warning, CheckRollup))
	}
}

func TestValidateRecordFaults(t *testing.T) {
	base := pipeline(t, refWorkbook)
	clone := func() Input {
		in := base
		in.Records = append([]model.Record(nil), base.Records...)
		return in
	}
	find := func(recs []model.Record, lvl1, recType string) int {
		for i, r := range recs {
			if str(r.Lvl1) == lvl1 && r.RecordType == recType {
				return i
			}
		}
		t.Fatalf("no %s record for %s", recType, lvl1)
		return -1
	}
	tests := []struct {
		name   string
		mutate func(*Input)
		want   []string // substrings of all non-net_zero findings, in order
	}{
		{"duplicate value record", func(in *Input) { in.Records = append(in.Records, in.Records[0]) }, []string{
			"error [unique_key] C2 1. Umsatzerloese PC 1000: duplicate key of a value record",
			"error [row_count]: 163 value records, expected 162 (27 positions × 6 value columns)",
		}},
		{"missing calc_component record", func(in *Input) {
			i := find(in.Records, "3. Gesamtleistung", model.RecordCalcComponent)
			in.Records = append(in.Records[:i], in.Records[i+1:]...)
		}, []string{
			"error [row_count]: 13 calc_component records, expected 14 (Σ components of all calc totals)",
			"warning [calc_total] C8 3. Gesamtleistung PC 1000: calc total 12370000.0000 ≠ recomputed 320000.0000",
		}},
		{"grouping flags", func(in *Input) {
			r := &in.Records[0]
			r.GroupingLvl2, r.GroupingLvl3 = 0, 1 // 0 0 1 1 but id 7, lvl1 aggregate
			in.Records[1].IsLeaf = true
			in.Records[2].GroupingLvl1, in.Records[2].GroupingID = 1, 15
			in.Records[3].GroupingLvl2 = 2
			in.Records[4].GroupingLvl3 = 0 // 0 1 0 1
		}, []string{
			"error [grouping] C2 1. Umsatzerloese PC 1000: grouping_id 7 is not the bitmask 3",
			"error [grouping] D2 1. Umsatzerloese PC 2000: grouping_id 7 but is_leaf true",
			"error [grouping] E2 1. Umsatzerloese PC 3000: grouping_lvl1 = 1 but lvl1 is set",
			"error [grouping] F2 1. Umsatzerloese PC 9000: grouping_lvl2 = 2; grouping_id 7 is not the bitmask 11",
			"error [grouping] G2 1. Umsatzerloese PC 9999: flags not monotonic at level 3; grouping_id 7 is not the bitmask 5",
		}},
		{"unknown component, bad sign, bad type", func(in *Input) {
			i := find(in.Records, "3. Gesamtleistung", model.RecordCalcComponent)
			in.Records[i].CompCode = model.Str("99")
			in.Records[i+1].CompSign = model.I32(2)
			j := find(in.Records, "9. EBIT", model.RecordCalcComponent)
			in.Records[j].CompType = model.Str("magic")
			k := find(in.Records, "11. EBIT nach Umlagen", model.RecordCalcComponent)
			in.Records[k].CompCode = model.Str("EBIT")
		}, []string{
			`error [calc_component] 3. Gesamtleistung: component unknown level-1 section "99"`,
			"error [calc_component] 3. Gesamtleistung: component sign 2 (must be +1 or -1)",
			`error [calc_component] 9. EBIT: component unknown comp_type "magic"`,
			`error [calc_component] 11. EBIT nach Umlagen: component unknown calc total "EBIT"`,
		}},
		{"cycle", func(in *Input) {
			i := find(in.Records, "3. Gesamtleistung", model.RecordCalcComponent)
			in.Records[i].CompType, in.Records[i].CompCode = model.Str("calc_total"), model.Str("9. EBIT")
		}, []string{
			"error [calc_component] 3. Gesamtleistung: calc-total definitions form a cycle: 3. Gesamtleistung → 9. EBIT → 7. EBITDA → 3. Gesamtleistung",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := clone()
			tt.mutate(&in)
			rep := Validate(in, DefaultOptions())
			var got []string
			for _, f := range rep.Findings {
				if f.Check != CheckNetZero {
					got = append(got, f.String())
				}
			}
			if len(got) < len(tt.want) {
				t.Fatalf("findings:\n%s\nwant at least:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
			for i, w := range tt.want {
				if !strings.HasPrefix(got[i], w) {
					t.Errorf("finding %d = %q\nwant prefix %q", i, got[i], w)
				}
			}
		})
	}
}

func TestValidateCalcInRollup(t *testing.T) {
	agg := &hierarchy.Node{Code: "1", Label: "1 A", Depth: 1, Type: hierarchy.Aggregate, Ref: "A2"}
	calc := &hierarchy.Node{Label: "EBIT", Depth: 2, Type: hierarchy.CalcTotal, Ref: "A3", Parent: agg}
	agg.Children = []*hierarchy.Node{calc}
	in := Input{Layout: &layout.Layout{}, Tree: &hierarchy.Tree{Nodes: []*hierarchy.Node{agg, calc}}}
	got := findings(Validate(in, DefaultOptions()))
	want := []string{
		"error [calc_in_rollup] A3 EBIT: calc total is a child of 1 A and would be rolled up",
		"error [calc_in_rollup] A3 EBIT: calc total is part of the hierarchy (it must be a level-1 node without parent or children)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestValidateNetZeroWithoutConsolidatedColumn(t *testing.T) {
	in := pipeline(t, workbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta", "Eliminierung"},
		{"1", "Umsatz", 10, 10, 0},
		{"2", "Konzernumlagen", -5, 5, 0},  // nets to 0
		{"3", "Cost allocation", -5, 2, 1}, // -2
	}))
	got := findings(Validate(in, DefaultOptions()))
	want := "warning [net_zero] 3 Cost allocation Σ entities + elimination: allocations should net to 0 in the group, but Σ entities + elimination = -2.0000"
	if len(got) != 1 || got[0] != want {
		t.Errorf("findings = %v\nwant [%s]", got, want)
	}
	off := DefaultOptions()
	off.NetZero = nil
	if n := Validate(in, off).Warnings(); n != 0 {
		t.Errorf("net-zero off: %d warnings", n)
	}
}

func TestReportHelpers(t *testing.T) {
	r := &Report{Findings: []Finding{
		{Severity: Warning, Check: CheckRollup, Message: "w"},
		{Severity: Error, Check: CheckGrouping, Message: "e"},
	}}
	if r.Errors() != 1 || r.Warnings() != 1 || r.Count("", "") != 2 || r.Count(Warning, CheckGrouping) != 0 {
		t.Error("counts")
	}
	if s := r.Sorted(); s[0].Severity != Error || r.Findings[0].Severity != Warning {
		t.Errorf("sorted = %v (original must be unchanged)", s)
	}
	if got := fmt.Sprint(Finding{Severity: Error, Check: "x", Message: "m"}); got != "error [x]: m" {
		t.Errorf("String = %q", got)
	}
}

func TestValidateSumColumn(t *testing.T) {
	in := pipeline(t, workbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta", "Summe Gesellschaften", "Eliminierung", "Konzern"},
		{"1", "Umsatz", 10, 20, 30, -5, 25},
		{"2", "Material", -4, -6, -9, 0, -10}, // Summe off by 1; Konzern = 10 entities + 0 elimination → ok
	}))
	got := findings(Validate(in, DefaultOptions()))
	want := "warning [column_total] E3 2 Material Summe Gesellschaften: sum column -9.0000 ≠ Σ of the entity columns -10.0000 (difference 1.0000)"
	if len(got) != 1 || got[0] != want {
		t.Errorf("findings = %v\nwant [%s]", got, want)
	}
}

func TestValidateComputedAggregates(t *testing.T) {
	sh, err := excel.Load(workbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "Gesamt"},
		{"2", "Material"},
		{"2.1", "Roh", -10, -10},
		{"2.2", "Fremd", -5, -5},
	}), "")
	if err != nil {
		t.Fatal(err)
	}
	l, _ := layout.Detect(sh)
	opts := hierarchy.DefaultOptions()
	opts.Footer.MissingValues = "sum_children"
	tree, err := hierarchy.Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	res := flatten.Flatten(sh, l, tree, flatten.Meta{Scenario: "ACT", Values: flatten.DefaultValueOptions()})
	rep := Validate(Input{Layout: l, Tree: tree, Records: res.Records, Issues: res.Issues}, DefaultOptions())
	if len(rep.Findings) != 0 {
		t.Errorf("computed aggregates must validate cleanly: %v", findings(rep))
	}
}

// TestValidateSignOverrides: with expenses flipped, the output is
// consistent — rollups and recomputed calc totals match.
func TestValidateSignOverrides(t *testing.T) {
	sh, err := excel.Load(workbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "Gesamt"},
		{"1", "Umsatz", 100, 100},
		{"2", "Material", fx{30, "C4+C5"}, fx{30, "D4+D5"}},
		{"2.1", "Roh", 20, 20},
		{"2.2", "Fremd", 10, 10},
		{nil, "Rohergebnis", fx{70, "C2-C3"}, fx{70, "D2-D3"}},
	}), "")
	if err != nil {
		t.Fatal(err)
	}
	l, _ := layout.Detect(sh)
	opts := hierarchy.DefaultOptions()
	opts.Signs = []hierarchy.SignOverride{{Ref: "Material", Sign: -1}}
	tree, err := hierarchy.Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	res := flatten.Flatten(sh, l, tree, flatten.Meta{Scenario: "ACT", Values: flatten.DefaultValueOptions()})
	values := map[string]string{}
	for _, r := range res.Records {
		if r.RecordType == model.RecordValue && str(r.EntityCode) == "C100" {
			values[label(&r)] = model.DecimalFromBytes16(*r.Value).String()
		}
		if r.RecordType == model.RecordValue && str(r.Lvl1) == "Rohergebnis" && str(r.CalcFormula) != "[1] + [2]" {
			t.Errorf("calc_formula = %s", str(r.CalcFormula))
		}
	}
	if values["2 Material"] != "-30.0000" || values["2.1 Roh"] != "-20.0000" || values["1 Umsatz"] != "100.0000" || values["Rohergebnis"] != "70.0000" {
		t.Errorf("values = %v", values)
	}
	if rep := Validate(Input{Layout: l, Tree: tree, Records: res.Records, Issues: res.Issues}, DefaultOptions()); len(rep.Findings) != 0 {
		t.Errorf("flipped output must validate cleanly: %v", findings(rep))
	}
}
