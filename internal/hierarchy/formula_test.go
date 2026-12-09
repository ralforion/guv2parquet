package hierarchy

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// termsString renders terms as "+C3 -D4 +C5r" (r = from a range).
func termsString(ts []Term) string {
	var parts []string
	for _, t := range ts {
		sign := "+"
		if t.Sign < 0 {
			sign = "-"
		}
		r := ""
		if t.FromRange {
			r = "r"
		}
		parts = append(parts, sign+cellName(t.Row, t.Col)+r)
	}
	return strings.Join(parts, " ")
}

func TestParseFormula(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"C3+C4", "+C3 +C4"},
		{"=C8+C9+C12+C15", "+C8 +C9 +C12 +C15"},
		{"D12+D20-D35", "+D12 +D20 -D35"},
		{"SUM(D12;D20)-D35", "+D12 +D20 -D35"},
		{"SUM(D12,D20)-D35", "+D12 +D20 -D35"},
		{"D41-SUM(D42:D44)", "+D41 -D42r -D43r -D44r"},
		{"sum(C2:C3)", "+C2r +C3r"},
		{"-(C3+C4)", "-C3 -C4"},
		{"-(C3-C4)", "-C3 +C4"},
		{"+C3--C4", "+C3 +C4"},
		{" $C$3 + C$4 ", "+C3 +C4"},
		{"SUM(C3:C4,-C5)", "+C3r +C4r -C5"},
		{"SUM(C3,SUM(C4:C5))", "+C3 +C4r +C5r"},
		{"SUM(B2:C2)", "+B2r +C2r"},
		{"C4:C3", ""}, // range outside SUM
	}
	for _, tt := range tests {
		terms, err := ParseFormula(tt.in)
		if tt.want == "" {
			if !errors.Is(err, ErrUnsupportedFormula) {
				t.Errorf("ParseFormula(%q) err = %v, want unsupported", tt.in, err)
			}
			continue
		}
		if err != nil || termsString(terms) != tt.want {
			t.Errorf("ParseFormula(%q) = %q, %v; want %q", tt.in, termsString(terms), err, tt.want)
		}
	}
}

func TestParseFormulaUnsupported(t *testing.T) {
	for _, in := range []string{
		"", "C3*2", "C3/C4", "C3+100", "ROUND(C3,0)", "Sheet2!C3", "'Other sheet'!C3+C4",
		"C3+", "(C3+C4", "SUM(C3:C4", "SUM()", "TRUE", "C3 C4", "C3&C4", "#REF!",
	} {
		if _, err := ParseFormula(in); !errors.Is(err, ErrUnsupportedFormula) {
			t.Errorf("ParseFormula(%q) err = %v, want ErrUnsupportedFormula", in, err)
		}
	}
}

// fx is a formula cell with its cached value.
type fx struct {
	v any
	f string
}

// loadGrid writes rows (nil = empty) to a workbook and returns sheet + layout.
func loadGrid(t *testing.T, grid [][]any) (*excel.Sheet, *layout.Layout) {
	t.Helper()
	return loadGridWith(t, grid, layout.Overrides{})
}

// loadGridWith is loadGrid with layout overrides (e.g. Codes for a code_regex).
func loadGridWith(t *testing.T, grid [][]any, ov layout.Overrides) (*excel.Sheet, *layout.Layout) {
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
	p := filepath.Join(t.TempDir(), "f.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	sh, err := excel.Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.DetectWith(sh, ov)
	if err != nil {
		t.Fatal(err)
	}
	return sh, l
}

func TestAnalyzeFormulas(t *testing.T) {
	// Columns: A code, B text, C/D entities, E elimination, F Gesamt.
	head := []any{"Nr", "Text", "C100 Alpha", "C200 Beta", "Eliminierung", "Gesamt"}
	tests := []struct {
		name     string
		grid     [][]any
		want     string   // "code|type|class" per node
		warnings []string // substrings in order
	}{
		{
			name: "aggregate by +, aggregate by SUM range with empty row, calc total with minus and calc-total ref",
			grid: [][]any{head,
				{"1.", "Umsatz", fx{30, "C3+C4"}, fx{3, "D3+D4"}, 0, fx{33, "SUM(C2:E2)"}},
				{"1.1", "Inland", 20, 2, 0, fx{22, "SUM(C3:E3)"}},
				{"1.2", "Ausland", 10, 1, 0, fx{11, "SUM(C4:E4)"}},
				{"2.", "Material", fx{-5, "SUM(C6:C8)"}, fx{-1, "SUM(D6:D8)"}, 0, fx{-6, "SUM(C5:E5)"}},
				{"2.1", "Roh", -3, -1, 0, nil},
				nil,
				{"2.2", "Fremd", -2, 0, 0, nil},
				{"3.", "Rohergebnis", fx{25, "C2+C5"}, fx{2, "D2+D5"}, 0, fx{27, "SUM(C9:E9)"}},
				{"4.", "Steuern", -5, -1, 0, nil},
				{"5.", "Ergebnis", fx{20, "C9-(-C10)"}, fx{1, "SUM(D9,D10)"}, 0, fx{21, "SUM(C11:E11)"}},
			},
			want: "1|aggregate|aggregate 1.1|leaf| 1.2|leaf| 2|aggregate|aggregate 2.1|leaf| 2.2|leaf| 3|calc_total|calc_total 4|leaf| 5|calc_total|calc_total",
		},
		{
			name: "columns disagree, majority wins; formula leaving out a child",
			grid: [][]any{head,
				{"1.", "Umsatz", fx{20, "C3"}, fx{3, "D3+D4"}, fx{0, "E3+E4"}, nil},
				{"1.1", "Inland", 20, 2, 0, nil},
				{"1.2", "Ausland", 10, 1, 0, nil},
				{"2.", "EBIT", fx{30, "C2"}, fx{3, "D2*1"}, nil, nil},
				{"3.", "Kosten", -1, -1, nil, nil},
			},
			want: "1|aggregate|aggregate 1.1|leaf| 1.2|leaf| 2|calc_total|calc_total 3|leaf|",
			warnings: []string{
				"A2: formula C2 (C3) leaves out child rows 1.2",
				"A5: entity columns disagree on the row's formula (C5: calc_total, D5: other); using calc_total",
			},
		},
		{
			name: "unsupported formulas, level-2 row combining level-1 rows, calc formula on an aggregate",
			grid: [][]any{head,
				{"1.", "Umsatz", fx{30, "C3+C5"}, fx{3, "D3+D5"}, nil, nil},
				{"1.1", "Inland", fx{20, "C6*2"}, fx{2, "D6*2"}, nil, nil},
				{"1.2", "Quote", fx{1, "C5"}, fx{1, "D5"}, nil, nil},
				{"2.", "Material", -5, -1, nil, nil},
				{"3.", "Steuer", fx{-1, "C2+C5"}, fx{-1, "D2+D5"}, nil, nil},
			},
			want: "1|aggregate|other 1.1|leaf|other 1.2|leaf|other 2|leaf| 3|calc_total|calc_total",
			warnings: []string{
				"A2: formula C2 (C3+C5) is not a plain sum of position rows: mixes rows inside and outside its own section",
				"A3: formula C3 (C6*2) is not a plain sum of position rows: unsupported formula",
				"A4: formula C4 (C5) is not a plain sum of position rows: combines level-1 rows but sits at level 2",
			},
		},
		{
			name: "references to own row, another column, a non-position row and a thereof row",
			grid: [][]any{head,
				{"1.", "Umsatz", fx{1, "C2+C3"}, fx{1, "C3"}, nil, nil},
				{"1.1", "Inland", 1, 1, nil, nil},
				{nil, "davon IC", 1, 1, nil, nil},
				{"2.", "Material", fx{1, "C4"}, fx{1, "D9"}, nil, nil},
			},
			want: "1|aggregate|other 1.1|leaf| davon IC|thereof| 2|leaf|other",
			warnings: []string{
				"A2: formula C2 (C2+C3) is not a plain sum of position rows: references its own row",
				"A5: formula C5 (C4) is not a plain sum of position rows: references thereof row 4",
			},
		},
		{
			// a percentage row divides: its formula is no sum and is not analysed
			name: "ratio rows are not analysed",
			grid: [][]any{head,
				{"1.", "Umsatz", 100, 10, nil, nil},
				{"2.", "Material", -40, -5, nil, nil},
				{nil, "in %", fx{40, "IF(C2=0,0,-C3/C2*100)"}, fx{50, "IF(D2=0,0,-D3/D2*100)"}, nil, nil},
				{"3.", "Rohergebnis", fx{60, "C2+C3"}, fx{5, "D2+D3"}, nil, nil},
				{nil, "in % vom Umsatz", fx{60, "C5/C2*100"}, fx{50, "C2+C3"}, nil, nil},
			},
			want: "1|leaf| 2|leaf| in %|ratio| 3|calc_total|calc_total in % vom Umsatz|ratio|",
		},
		{
			// only verified-empty cells of a SUM range may be skipped: an
			// unlabelled amount would silently be missing from the definition
			name: "SUM range over an unlabelled row holding an amount",
			grid: [][]any{head,
				{"1.", "Umsatz", 10, 1, nil, nil},
				{nil, nil, 20, 2, nil, nil},
				{"2.", "Kosten", 5, 1, nil, nil},
				{nil, nil, nil, nil, nil, nil},
				{"3.", "EBITDA", fx{35, "SUM(C2:C5)"}, fx{4, "SUM(D2:D5)"}, nil, nil},
			},
			want: "1|leaf| 2|leaf| 3|leaf|other",
			warnings: []string{
				"A6: formula C6 (SUM(C2:C5)) is not a plain sum of position rows: its range includes C3 = 20 in row 3, which is no position row",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh, l := loadGrid(t, tt.grid)
			tree, err := Build(sh, l, DefaultOptions())
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, n := range tree.Nodes {
				key := n.Code
				if key == "" {
					key = n.Label
				}
				got = append(got, fmt.Sprintf("%s|%s|%s", key, n.Type, n.FormulaClass))
			}
			if g := strings.Join(got, " "); g != tt.want {
				t.Errorf("nodes = %s\nwant    %s", g, tt.want)
			}
			if len(tree.Warnings) != len(tt.warnings) {
				t.Fatalf("warnings = %v\nwant %v", tree.Warnings, tt.warnings)
			}
			for i, w := range tt.warnings {
				if !strings.Contains(tree.Warnings[i].String(), w) {
					t.Errorf("warning %d = %q\nwant containing %q", i, tree.Warnings[i], w)
				}
			}
		})
	}
}

func TestAnalyzeIgnoresNonEntityColumns(t *testing.T) {
	// Only the Gesamt and elimination columns hold formulas: no classification.
	sh, l := loadGrid(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "Eliminierung", "Gesamt"},
		{"1.", "Umsatz", 30, fx{0, "D3"}, fx{30, "SUM(C2:D2)"}},
		{"1.1", "Inland", 30, 0, fx{30, "SUM(C3:D3)"}},
		{"2.", "EBIT", 30, fx{0, "D2"}, fx{30, "SUM(C4:D4)"}},
	})
	tree, err := Build(sh, l, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range tree.Nodes {
		if len(n.Formulas) != 0 || n.FormulaClass != ClassNone {
			t.Errorf("%s: formulas %v class %q, want none", n.Code, n.Formulas, n.FormulaClass)
		}
	}
	if n := tree.Find("2"); n.Type != Leaf {
		t.Errorf("2 type = %s, want leaf (no entity formula)", n.Type)
	}
	if len(tree.Warnings) != 0 {
		t.Errorf("warnings = %v", tree.Warnings)
	}
}
