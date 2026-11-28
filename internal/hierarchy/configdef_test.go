package hierarchy

import (
	"errors"
	"strings"
	"testing"
)

func TestConfigDefinitions(t *testing.T) {
	// values pasted, no formulas: 3. is a plain leaf until the config makes it a calc total
	grid := [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta"},
		{"1.", "Umsatz", 100, 50},
		{"2.", "Material", -30, -20},
		{"3.", "Rohergebnis", 70, 30},
		{"4.", "Personal", -10, -5},
		{"5.", "EBIT", fx{60, "C4+C5"}, fx{25, "D4+D5"}}, // calc total by formula
		{"6.", "Steuern", -6, -2},
		{nil, "Ergebnis", 54, 23},
	}
	sh, l := loadGrid(t, grid)
	opts := DefaultOptions()
	opts.CalcDefinitions = []ConfigDefinition{
		{Name: "rohergebnis", Components: []ConfigComponent{{1, "1"}, {1, "2."}}},
		{Name: "Ergebnis", Components: []ConfigComponent{{1, "5. EBIT"}, {1, "6"}}}, // 5 is a calc total by formula
		{Name: "Gibt es nicht", Components: []ConfigComponent{{1, "1"}}},
	}
	tree, err := Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"3. Rohergebnis = [1] + [2] (config)",
		"5. EBIT = [3. Rohergebnis] + [4] (formula)",
		"Ergebnis = [5. EBIT] + [6] (config)",
	}
	checkLines(t, "definitions", defs(tree), want)
	if n := tree.Find("3"); n.Type != CalcTotal {
		t.Errorf("3 type = %s", n.Type)
	}
	// "Ergebnis" is named by a definition: a configured calc total, no "not in the list" warning
	checkWarnings(t, tree, []string{`config: calc_total_definitions: no level-1 row "Gibt es nicht" in the sheet`})
}

func TestConfigDefinitionErrors(t *testing.T) {
	grid := [][]any{
		{"Nr", "Text", "C100 Alpha"},
		{"1", "Umsatz", 100}, {"1.1", "Inland", 100},
		{"2", "Material", -30},
		{nil, "Jahresergebnis", 70},
	}
	sh, l := loadGrid(t, grid)
	tests := []struct {
		def  ConfigDefinition
		want string
	}{
		{ConfigDefinition{Name: "1", Components: []ConfigComponent{{1, "2"}}}, `"1" (A2) has children`},
		{ConfigDefinition{Name: "Jahresergebnis", Components: []ConfigComponent{{1, "2"}}}, `"Jahresergebnis" is the grand total`},
		{ConfigDefinition{Name: "2", Components: []ConfigComponent{{1, "9"}}}, `"2": component "9" is no level-1 row`},
		{ConfigDefinition{Name: "2", Components: []ConfigComponent{{1, "2"}}}, `"2" references itself`},
		{ConfigDefinition{Name: "2", Components: []ConfigComponent{{2, "1"}}}, `component "1" has sign 2`},
		{ConfigDefinition{Name: "2"}, `"2" has no components`},
	}
	for _, tt := range tests {
		opts := DefaultOptions()
		opts.CalcDefinitions = []ConfigDefinition{tt.def}
		_, err := Build(sh, l, opts)
		if !errors.Is(err, ErrConfigDefinition) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%+v: err = %v, want %q", tt.def, err, tt.want)
		}
	}
}
