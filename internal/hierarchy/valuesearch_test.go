package hierarchy

import (
	"fmt"
	"testing"
)

func TestValueSearch(t *testing.T) {
	head := []any{"Nr", "Text", "C100 Alpha", "C200 Beta", "C300 Gamma", "Gesamt"}
	small := DefaultOptions()
	small.ValueSearch.MaxSections = 1
	off := DefaultOptions()
	off.ValueSearch.Enabled = false
	tests := []struct {
		name     string
		grid     [][]any
		opts     Options
		want     []string
		warnings []string
	}{
		{
			name: "from scratch resolved by a second column, running totals, ambiguous zero section",
			grid: [][]any{head,
				{"1", "Umsatz", 100, 200, 50, 350},
				{"2", "Bestandsveränderung", 0, 10, 0, 10}, // only column D tells 1+2+3 from 1+3
				{"3", "Material", -40, -90, -20, -150},
				{nil, "Rohergebnis", 60, 120, 30, 999}, // Gesamt is ignored
				{"4", "Personal", -20, -30, -10},
				{"5", "Sonstige", -5, -5, -5},
				{nil, "EBITDA", 35, 85, 15},
				{"6", "Abschreibung", 0, 0, 0},
				{nil, "EBIT", 35, 85, 15}, // EBITDA ± 6 both fit
				{"7", "Finanzergebnis", 1, 2, 3},
				{nil, "EBT", 36, 87, 18}, // EBIT (no definition, but values) + 7
			},
			opts: DefaultOptions(),
			want: []string{
				"Rohergebnis = [1] + [2] + [3] (value_search)",
				"EBITDA = [Rohergebnis] + [4] + [5] (value_search)",
				"EBIT = ?",
				"EBT = [EBIT] + [7] (value_search)",
			},
			warnings: []string{`A10: calc total "EBIT": value search is ambiguous ([EBITDA] + [6]; [EBITDA] - [6]); add it to calc_total_definitions`},
		},
		{
			name: "running total does not fit, from scratch does; no fit at all; no values",
			grid: [][]any{head,
				{"1", "Umsatz", 100, 50},
				{"2", "Material", -30, -20},
				{nil, "EBITDA", 70, 30},
				{"3", "Abschreibung", -10, -5},
				{nil, "EBIT", 90, 45}, // not EBITDA ± 3, but 1 + 3
				{nil, "EBT", 12345, 1},
				{nil, "Jahresüberschuss", nil, "n/a"}, // label-only rows only count inside the data area
				{"4", "Steuern", -1, -1},
			},
			opts: DefaultOptions(),
			want: []string{
				"EBITDA = [1] + [2] (value_search)",
				"EBIT = [1] + [3] (value_search)",
				"EBT = ?",
				"Jahresüberschuss = ?",
			},
			warnings: []string{
				`A7: calc total "EBT": no definition derivable from formulas or values (no combination of the sections fits all entity columns)`,
				`A8: calc total "Jahresüberschuss": no definition derivable from formulas or values (no values)`,
			},
		},
		{
			name: "aggregate without caption values counts as the sum of its children; subtraction",
			grid: [][]any{head,
				{"1", "Umsatz", 100, 50},
				{"2", "Material"},
				{"2.1", "Roh", 20, 10},
				{"2.2", "Fremd", 10, 5},
				{nil, "Rohergebnis", 70, 35},
			},
			opts:     DefaultOptions(),
			want:     []string{"Rohergebnis = [1] - [2] (value_search)"},
			warnings: []string{"aggregate 2 Material has no values in its caption row"},
		},
		{
			name:     "search limit",
			grid:     [][]any{head, {"1", "A", 1, 1}, {"2", "B", 2, 2}, {nil, "EBIT", 3, 3}},
			opts:     small,
			want:     []string{"EBIT = ?"},
			warnings: []string{"2 level-1 sections exceed the search limit of 1"},
		},
		{
			name:     "value search off",
			grid:     [][]any{head, {"1", "A", 1, 1}, {"2", "B", 0, 0}, {nil, "EBIT", 1, 1}},
			opts:     off,
			want:     []string{"EBIT = ?"},
			warnings: []string{`calc total "EBIT": no definition derivable from formulas or values (value search off)`},
		},
		{
			name:     "formula definitions are kept, value search only fills gaps",
			grid:     [][]any{head, {"1", "A", 1, 1}, {"2", "B", 2, 2}, {nil, "EBIT", fx{3, "C2+C3"}, fx{3, "D2+D3"}}},
			opts:     DefaultOptions(),
			want:     []string{"EBIT = [1] + [2] (formula)"},
			warnings: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh, l := loadGrid(t, tt.grid)
			tree, err := Build(sh, l, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			checkLines(t, "definitions", defs(tree), tt.want)
			checkWarnings(t, tree, tt.warnings)
		})
	}
}

func TestSignCombos(t *testing.T) {
	if got := fmt.Sprint(signCombos(2, []int{1, -1})); got != "[[1 1] [1 -1] [-1 1] [-1 -1]]" {
		t.Errorf("combos = %s", got)
	}
	if n := len(signCombos(10, []int{1, -1, 0})); n != 59049 {
		t.Errorf("3^10 combos = %d", n)
	}
	if got := signCombos(0, []int{1, -1}); len(got) != 1 || len(got[0]) != 0 {
		t.Errorf("zero positions = %v, want one empty combo", got)
	}
}
