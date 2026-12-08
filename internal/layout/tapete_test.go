package layout

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// A consolidation column report ("Tapete"): codes in row 1, group flags in
// rows 2-3, codes again in row 4 (one differs), names in row 5; total and
// consolidation columns have a name but no code; spacer columns between.
func tapeteSheet(t *testing.T) [][]any {
	t.Helper()
	return [][]any{
		{nil, "Buchungskreis", 1001, 1005, " ", nil, nil, nil, nil, nil, nil, nil, nil},
		{nil, "Teilkonzern Nord = 1", 1, 0, nil, nil, nil, nil, nil, nil, nil, nil, nil},
		{nil, "Teilkonzern Süd = 1", 1, "x", nil, nil, nil, nil, nil, nil, nil, nil, nil},
		{nil, nil, 1002, 1005},
		{nil, nil, "Holding", "Werk AG", nil, "SUMME", nil, "KapKo", "Schuko", "A und E", "Sonstiges", "Gesamt-Konzern", "12/31/2025"},
		{"1", "Umsatz"},
		{"2.1", "Material Dritte"},
		{"2", "Material"},
	}
}

func TestTapeteColumns(t *testing.T) {
	s := buildSheet(t, tapeteSheet(t))
	ov := Overrides{
		HeaderRow: 1, NameRow: 5, CheckRow: 4, GroupRows: []int{2, 3},
		FirstRow: 6, LastRow: 8, CodeCol: 1, TextCol: 2, FromCol: 3, ToCol: 13,
		Skip: []string{"12/31/2025"},
	}
	l, err := DetectWith(s, ov)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, vc := range l.ValueCols {
		got = append(got, strings.Join([]string{vc.Letter, string(vc.Type), vc.EntityCode, vc.EntityName, strings.Join(vc.Groups, ";")}, "|"))
	}
	want := []string{
		"C|entity|1001|Holding|Teilkonzern Nord;Teilkonzern Süd",
		"D|entity|1005|Werk AG|Teilkonzern Süd",
		"F|sum|SUMME|SUMME|",
		"H|elimination|KapKo|KapKo|",
		"I|elimination|Schuko|Schuko|",
		"J|elimination|A und E|A und E|",
		"K|entity|Sonstiges|Sonstiges|", // too generic for the built-in rules: columns.types
		"L|consolidated|Gesamt-Konzern|Gesamt-Konzern|",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("value columns:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// E (header " "), G: empty spacers; M: skipped by its name-row text
	if !reflect.DeepEqual(l.EmptyCols, []int{5, 7}) {
		t.Errorf("empty columns = %v", l.EmptyCols)
	}
	if len(l.Warnings) != 1 || l.Warnings[0].Cell != "C4" || l.Warnings[0].Actual != "1002" || l.Warnings[0].Expected != "1001" {
		t.Errorf("warnings = %+v", l.Warnings)
	}

	// columns.types match the name row, too
	ov.Types = []TypeRule{{Pattern: regexp.MustCompile(`(?i)^sonstiges$`), Type: Elimination}}
	l, err = DetectWith(s, ov)
	if err != nil {
		t.Fatal(err)
	}
	for _, vc := range l.ValueCols {
		if vc.Letter == "K" && vc.Type != Elimination {
			t.Errorf("Sonstiges = %s, want elimination", vc.Type)
		}
	}
}

func TestSameCode(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"0500", "500", true}, {"500", "0500", true}, {"0050", "50", true}, {"PC 1000", "pc 1000", true},
		{"1002", "1001", false}, {"0500", "5000", false}, {"0", "", false}, {"A500", "500", false},
	} {
		if got := sameCode(tt.a, tt.b); got != tt.want {
			t.Errorf("sameCode(%q, %q) = %v", tt.a, tt.b, got)
		}
	}
}

func TestExpectName(t *testing.T) {
	s := buildSheet(t, tapeteSheet(t))
	ov := Overrides{HeaderRow: 1, NameRow: 5, FirstRow: 6, LastRow: 8, CodeCol: 1, TextCol: 2, FromCol: 3, ToCol: 4,
		Expect: []ExpectedHeader{{Col: 4, Header: "1005", Name: "Werk GmbH"}}}
	if _, err := DetectWith(s, ov); err == nil || !strings.Contains(err.Error(), `column D name is "Werk AG", config expects "Werk GmbH"`) {
		t.Errorf("err = %v", err)
	}
}

func TestEndScanFrom(t *testing.T) {
	// three empty rows between two statements end last_row: auto unless the
	// scan starts at the last statement
	rows := [][]any{{nil, nil, "C100"}, {"1", "A", 1}, {nil}, {nil}, {nil}, {"1", "B", 2}, {"2", "C", 3}}
	s := buildSheet(t, rows)
	l, err := DetectWith(s, Overrides{HeaderRow: 1, FirstRow: 2, CodeCol: 1, TextCol: 2})
	if err != nil || l.LastDataRow != 2 {
		t.Fatalf("without EndScanFrom: last row %d, %v", l.LastDataRow, err)
	}
	l, err = DetectWith(s, Overrides{HeaderRow: 1, FirstRow: 2, EndScanFrom: 6, CodeCol: 1, TextCol: 2})
	if err != nil || l.FirstDataRow != 2 || l.LastDataRow != 7 {
		t.Fatalf("with EndScanFrom: rows %d-%d, %v", l.FirstDataRow, l.LastDataRow, err)
	}
}
