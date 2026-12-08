package layout

import (
	"errors"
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
		{nil, "Buchungskreis", 7101, 7105, " ", nil, nil, nil, nil, nil, nil, nil, nil},
		{nil, "Teilkonzern Nord = 1", 1, 0, nil, nil, nil, nil, nil, nil, nil, nil, nil},
		{nil, "Teilkonzern Süd = 1", 1, "x", nil, nil, nil, nil, nil, nil, nil, nil, nil},
		{nil, nil, 7102, 7105},
		{nil, nil, "Muster Holding", "Muster Werk AG", nil, "SUMME", nil, "KapKo", "Schuko", "A und E", "Sonstiges", "Gesamt-Konzern", "12/31/2025"},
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
		"C|entity|7101|Muster Holding|Teilkonzern Nord;Teilkonzern Süd",
		"D|entity|7105|Muster Werk AG|Teilkonzern Süd",
		"F|sum|SUMME|SUMME|",
		"H|consolidation|KapKo|KapKo|",
		"I|consolidation|Schuko|Schuko|",
		"J|consolidation|A und E|A und E|",
		"K|entity|Sonstiges|Sonstiges|", // too generic for the built-in rules: columns.types
		"L|corporate_group|Gesamt-Konzern|Gesamt-Konzern|",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("value columns:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// E (header " "), G: empty spacers; M: skipped by its name-row text
	if !reflect.DeepEqual(l.EmptyCols, []int{5, 7}) {
		t.Errorf("empty columns = %v", l.EmptyCols)
	}
	if len(l.Warnings) != 1 || l.Warnings[0].Cell != "C4" || l.Warnings[0].Actual != "7102" || l.Warnings[0].Expected != "7101" {
		t.Errorf("warnings = %+v", l.Warnings)
	}

	// columns.types match the name row, too
	ov.Types = []TypeRule{{Pattern: regexp.MustCompile(`(?i)^sonstiges$`), Type: Consolidation}}
	l, err = DetectWith(s, ov)
	if err != nil {
		t.Fatal(err)
	}
	for _, vc := range l.ValueCols {
		if vc.Letter == "K" && vc.Type != Consolidation {
			t.Errorf("Sonstiges = %s, want consolidation", vc.Type)
		}
	}
}

func TestSameCode(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"0700", "700", true}, {"700", "0700", true}, {"0070", "70", true}, {"PC 1000", "pc 1000", true},
		{"7102", "7101", false}, {"0700", "7000", false}, {"0", "", false}, {"A700", "700", false},
	} {
		if got := sameCode(tt.a, tt.b); got != tt.want {
			t.Errorf("sameCode(%q, %q) = %v", tt.a, tt.b, got)
		}
	}
}

func TestExpectName(t *testing.T) {
	s := buildSheet(t, tapeteSheet(t))
	ov := Overrides{HeaderRow: 1, NameRow: 5, FirstRow: 6, LastRow: 8, CodeCol: 1, TextCol: 2, FromCol: 3, ToCol: 4,
		Expect: []ExpectedHeader{{Col: 4, Header: "7105", Name: "Muster Werk GmbH"}}}
	if _, err := DetectWith(s, ov); err == nil || !strings.Contains(err.Error(), `column D name is "Muster Werk AG", config expects "Muster Werk GmbH"`) {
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

// columns.end_at: the value columns end at the group column wherever it is —
// an open range "C:" plus the end column needs no edit when companies are
// added; columns after it (the prior year) are not read.
func TestEndAt(t *testing.T) {
	s := buildSheet(t, tapeteSheet(t))
	base := Overrides{HeaderRow: 1, NameRow: 5, FirstRow: 6, LastRow: 8, CodeCol: 1, TextCol: 2, FromCol: 3}
	ov := base
	ov.EndAt = " gesamt-KONZERN "
	l, err := DetectWith(s, ov)
	if err != nil {
		t.Fatal(err)
	}
	last := l.ValueCols[len(l.ValueCols)-1]
	if last.Letter != "L" || last.Type != CorporateGroup || l.EndCol != 12 || len(l.ValueCols) != 8 {
		t.Errorf("last column %+v, end %d, %d columns", last, l.EndCol, len(l.ValueCols))
	}
	// without end_at, the open range reads the prior-year column M, too
	l, err = DetectWith(s, base)
	if err != nil || l.ValueCols[len(l.ValueCols)-1].Letter != "M" {
		t.Errorf("open range: %v, %v", l.ValueCols, err)
	}
	ov.EndAt = "Konzern gesamt"
	if _, err := DetectWith(s, ov); !errors.Is(err, ErrNoEndColumn) || !strings.Contains(err.Error(), `no column from C on has the header or name "Konzern gesamt"`) {
		t.Errorf("missing end column: err = %v", err)
	}
}
