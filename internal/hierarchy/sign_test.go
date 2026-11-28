package hierarchy

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// positiveExpenses: expenses shown positive, subtracted in the formulas.
var positiveExpenses = [][]any{
	{"Nr", "Text", "C100 Alpha", "C200 Beta"},
	{"1", "Umsatz", 100, 50},
	{"2", "Material", fx{30, "C4+C5"}, fx{15, "D4+D5"}},
	{"2.1", "Roh", 20, 10},
	{"2.2", "Fremd", 10, 5},
	{"3", "Personal", 10, 5},
	{nil, "Rohergebnis", fx{70, "C2-C3"}, fx{35, "D2-D3"}},
	{nil, "EBIT", fx{60, "C7-C6"}, fx{30, "D7-D6"}},
}

func signsOf(t *Tree) string {
	var parts []string
	for _, n := range t.Nodes {
		key := n.Code
		if key == "" {
			key = n.Label
		}
		parts = append(parts, fmt.Sprintf("%s:%+d", key, n.Sign))
	}
	return strings.Join(parts, " ")
}

func TestSignOverrides(t *testing.T) {
	sh, l := loadGrid(t, positiveExpenses)
	tests := []struct {
		name  string
		signs []SignOverride
		want  string
		defs  []string
	}{
		{"none: sheet terms", nil,
			"1:+1 2:+1 2.1:+1 2.2:+1 3:+1 Rohergebnis:+1 EBIT:+1",
			[]string{"Rohergebnis = [1] - [2] (formula)", "EBIT = [Rohergebnis] - [3] (formula)"}},
		{"expenses flipped by code and name: definitions in output terms", []SignOverride{{"2", -1}, {"Personal", -1}},
			"1:+1 2:-1 2.1:-1 2.2:-1 3:-1 Rohergebnis:+1 EBIT:+1",
			[]string{"Rohergebnis = [1] + [2] (formula)", "EBIT = [Rohergebnis] + [3] (formula)"}},
		{"closest override wins: 2.2 exempt", []SignOverride{{"2", -1}, {"2.2.", 1}},
			"1:+1 2:-1 2.1:-1 2.2:+1 3:+1 Rohergebnis:+1 EBIT:+1",
			[]string{"Rohergebnis = [1] + [2] (formula)", "EBIT = [Rohergebnis] - [3] (formula)"}},
		{"flipped calc total", []SignOverride{{"Rohergebnis", -1}},
			"1:+1 2:+1 2.1:+1 2.2:+1 3:+1 Rohergebnis:-1 EBIT:+1",
			[]string{"Rohergebnis = -[1] + [2] (formula)", "EBIT = -[Rohergebnis] - [3] (formula)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.Signs = tt.signs
			tree, err := Build(sh, l, opts)
			if err != nil {
				t.Fatal(err)
			}
			if got := signsOf(tree); got != tt.want {
				t.Errorf("signs = %s\nwant    %s", got, tt.want)
			}
			checkLines(t, "definitions", defs(tree), tt.defs)
		})
	}
}

func TestSignOverrideErrors(t *testing.T) {
	sh, l := loadGrid(t, [][]any{
		{"Nr", "Text", "C100"},
		{"1", "Umsatz", 10}, {"1.1", "Sonstige", 10},
		{"2", "Material", 5}, {"2.1", "Sonstige", 5},
	})
	opts := DefaultOptions()
	opts.Signs = []SignOverride{{"Sonstige", -1}}
	if _, err := Build(sh, l, opts); !errors.Is(err, ErrSign) || !strings.Contains(err.Error(), `"Sonstige" matches 2 positions (A3, A5, …); use the code`) {
		t.Errorf("ambiguous: err = %v", err)
	}
	opts.Signs = []SignOverride{{"2.1", 2}}
	if _, err := Build(sh, l, opts); !errors.Is(err, ErrSign) {
		t.Errorf("sign 2: err = %v", err)
	}
	opts.Signs = []SignOverride{{"9", -1}}
	tree, err := Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	checkWarnings(t, tree, []string{`config: signs: no position "9" in the sheet; ignored`})
}
