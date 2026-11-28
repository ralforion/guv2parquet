package hierarchy

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// defs renders "label = formula (source)" for every calc total.
func defs(t *Tree) []string {
	var out []string
	for _, n := range t.Nodes {
		if n.Type != CalcTotal {
			continue
		}
		if n.Calc == nil {
			out = append(out, n.Label+" = ?")
			continue
		}
		out = append(out, fmt.Sprintf("%s = %s (%s)", n.Label, n.Calc.Formula(), n.Calc.Source))
	}
	return out
}

func TestCalcDefinitionsReferenceWorkbook(t *testing.T) {
	sh, err := excel.Load(refWorkbook, "GuV")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.Detect(sh)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := Build(sh, l, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	// Golden facts PLAN §2.3: 3 = 1+2 · 7 = 3+4+5+6 · 9 = 7+8 · 11 = 9+10 ·
	// 13 = 11+12 · 15 = 13+14 → 14 components, all +1.
	want := []string{
		"3. Gesamtleistung = [1] + [2] (formula)",
		"7. EBITDA = [3. Gesamtleistung] + [4] + [5] + [6] (formula)",
		"9. EBIT = [7. EBITDA] + [8] (formula)",
		"11. EBIT nach Umlagen = [9. EBIT] + [10] (formula)",
		"13. EBT = [11. EBIT nach Umlagen] + [12] (formula)",
		"15. Jahresueberschuss = [13. EBT] + [14] (formula)",
	}
	if got := defs(tree); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("definitions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := tree.ComponentCount(); got != 14 {
		t.Errorf("components = %d, want 14", got)
	}
	for _, n := range tree.Nodes {
		if n.Calc == nil {
			continue
		}
		for i, c := range n.Calc.Components {
			if c.Sign != 1 || c.Seq != i+1 || c.Node == nil {
				t.Errorf("%s component %d = %+v", n.Code, i, c)
			}
		}
	}
	ebitda := tree.Find("7").Calc.Components
	if ebitda[0].Type != CompCalcTotal || ebitda[0].Code != "3. Gesamtleistung" || ebitda[1].Type != CompSection || ebitda[1].Code != "4" {
		t.Errorf("EBITDA components = %+v", ebitda)
	}
	if len(tree.Warnings) != 0 {
		t.Errorf("warnings = %v", tree.Warnings)
	}
}

func TestCalcDefinitions(t *testing.T) {
	head := []any{"Nr", "Text", "C100 Alpha", "C200 Beta", "C300 Gamma"}
	tests := []struct {
		name     string
		grid     [][]any
		want     []string
		warnings []string
	}{
		{
			name: "signs, SUM with semicolons, unnumbered calc total referenced by name",
			grid: [][]any{head,
				{"1.", "Umsatz", 100, 50, 10},
				{"2.", "Material", 30, 20, 5},
				{nil, "Rohergebnis", fx{70, "C2-C3"}, fx{30, "D2-D3"}, fx{5, "SUM(E2)-E3"}},
				{"3.", "Personal", 20, 10, 1},
				{"4.", "Abschreibung", 5, 5, 1},
				{nil, "EBIT", fx{45, "SUM(C4;-C5)-C6"}, fx{15, "D4-SUM(D5:D6)"}, fx{3, "E4-E5-E6"}},
			},
			want: []string{"Rohergebnis = [1] - [2] (formula)", "EBIT = [Rohergebnis] - [3] - [4] (formula)"},
		},
		{
			name: "leading minus, merged and cancelling references; component order does not matter",
			grid: [][]any{head,
				{"1.", "Aufwand", 10, 10, 10},
				{"2.", "Ertrag", 30, 30, 30},
				{"3.", "Saldo", fx{20, "-C2+C3+C2-C2"}, fx{20, "-D2+D3"}, fx{20, "E3-E2"}},
			},
			want: []string{"3. Saldo = -[1] + [2] (formula)"},
		},
		{
			name: "majority across columns wins",
			grid: [][]any{head,
				{"1.", "A", 1, 1, 1},
				{"2.", "B", 1, 1, 1},
				{"3.", "C", fx{2, "C2+C3"}, fx{0, "D2-D3"}, fx{0, "E2-E3"}},
			},
			want:     []string{"3. C = [1] - [2] (formula)"},
			warnings: []string{`A4: calc total "3. C" is defined differently per entity column (C4: [1] + [2]; D4: [1] - [2]; E4: [1] - [2]); using [1] - [2]`},
		},
		{
			name: "double counting rejected; calc total without formula",
			grid: [][]any{head,
				{"1.", "A", 1, 1, 1},
				{"2.", "B", fx{2, "C2+C2"}, fx{2, "D2+D2"}, fx{2, "E2+E2"}},
				{nil, "EBITDA", 5, 5, 5},
			},
			want: []string{"2. B = ?", "EBITDA = ?"},
			warnings: []string{
				"A3: formula C3 (C2+C2) gives no calc-total definition: row 2 (1. A) counted 2 times",
				"A3: formula D3",
				"A3: formula E3",
				`A3: calc total "2. B": no definition derivable from formulas`,
				`A4: calc total "EBITDA": no definition derivable from formulas`,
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
			if got := defs(tree); strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("definitions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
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

func TestCalcDefFormula(t *testing.T) {
	d := CalcDef{Components: []Component{{Code: "EBITDA", Sign: 1}, {Code: "6", Sign: -1}, {Code: "7", Sign: 1}}}
	if got := d.Formula(); got != "[EBITDA] - [6] + [7]" {
		t.Errorf("Formula = %q", got)
	}
	d = CalcDef{Components: []Component{{Code: "4", Sign: -1}}}
	if got := d.Formula(); got != "-[4]" {
		t.Errorf("Formula = %q", got)
	}
}
