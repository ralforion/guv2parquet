package hierarchy

import (
	"errors"
	"strings"
	"testing"
)

// Totals below their children, as in a consolidation "Spaltenreport": the
// numbered total row follows its positions ("2.1, 2.2, then 2").
func TestNumberedTotalsBelow(t *testing.T) {
	tests := []struct {
		name     string
		rows     []Row
		want     []string
		warnings []string
	}{
		{
			name: "one level",
			rows: rows("1;Ingangsetzung", "2.1.;Konzessionen", "2.2.;Firmenwert", "2;Immaterielle", "3.1.;Grundstücke", "3;Sachanlagen"),
			want: []string{
				"1|1 Ingangsetzung|1|leaf|-",
				"2|2 Immaterielle|1|aggregate|-", "2.1|2.1. Konzessionen|2|leaf|2", "2.2|2.2. Firmenwert|2|leaf|2",
				"3|3 Sachanlagen|1|aggregate|-", "3.1|3.1. Grundstücke|2|leaf|3",
			},
		},
		{
			name: "two levels, trailing dots",
			rows: rows("6.1.1.;Dritte", "6.1.2.;Verbundene", "6.1.;RHB", "6.2.;Handelswaren", "6;Materialaufwand", "7;Personal"),
			want: []string{
				"6|6 Materialaufwand|1|aggregate|-", "6.1|6.1. RHB|2|aggregate|6",
				"6.1.1|6.1.1. Dritte|3|leaf|6.1", "6.1.2|6.1.2. Verbundene|3|leaf|6.1",
				"6.2|6.2. Handelswaren|2|leaf|6", "7|7 Personal|1|leaf|-",
			},
		},
		{
			name:     "a gap stays a gap without a total row",
			rows:     rows("2.1;Konzessionen", "3;Sachanlagen"),
			want:     []string{"2|2|1|aggregate|-|virtual", "2.1|2.1 Konzessionen|2|leaf|2", "3|3 Sachanlagen|1|leaf|-"},
			warnings: []string{"A2: parent gap: position 2.1 has no parent row 2"},
		},
		{
			name:     "a child after the total row",
			rows:     rows("2.1;Konzessionen", "2;Immaterielle", "2.2;Firmenwert"),
			want:     []string{"2|2 Immaterielle|1|aggregate|-", "2.1|2.1 Konzessionen|2|leaf|2", "2.2|2.2 Firmenwert|2|leaf|2"},
			warnings: []string{"A4: position 2.2 appears after its parent 2 (A3) was closed"},
		},
		{
			name:     "a total row after other sections",
			rows:     rows("2.1;Konzessionen", "3;Sachanlagen", "2;Immaterielle"),
			want:     []string{"2|2 Immaterielle|1|aggregate|-", "2.1|2.1 Konzessionen|2|leaf|2", "3|3 Sachanlagen|1|leaf|-"},
			warnings: []string{"A4: total row of 2 follows positions outside its section"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree, err := BuildRows(tt.rows, DefaultOptions())
			if err != nil {
				t.Fatal(err)
			}
			checkLines(t, "nodes", describe(tree), tt.want)
			checkWarnings(t, tree, tt.warnings)
		})
	}
}

func TestNumberedTotalRowFields(t *testing.T) {
	tree, err := BuildRows(rows("2.1.;Konzessionen", "2.2.;Firmenwert", "2;Immaterielle", "3;Sachanlagen"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	n := tree.Find("2")
	if n.Virtual || n.Row != 4 || n.Ref != "A4" || n.RawCode != "2" || n.Name != "Immaterielle" ||
		n.TotalPosition != TotalFooter || n.FooterRow != 4 || n.ValueRow() != 4 || n.SortRow != 4 {
		t.Errorf("total node = %+v", *n)
	}
	// the total sorts at its own row, below its children, as in the sheet
	if c := tree.Find("2.1"); c.SortRow != 2 {
		t.Errorf("child sort row = %d", c.SortRow)
	}
}

func TestNumberedTotalDuplicate(t *testing.T) {
	_, err := BuildRows(rows("2.1;Konzessionen", "2;Immaterielle", "2;Nochmal"), DefaultOptions())
	if !errors.Is(err, ErrDuplicate) || !strings.Contains(err.Error(), "A4: duplicate position: code 2 already used in A3") {
		t.Errorf("err = %v", err)
	}
}

// Percentage rows ("in %") belong to the position above them, like "davon"
// rows, as record_type = ratio.
func TestRatioRows(t *testing.T) {
	tree, err := BuildRows(rows("6.1;RHB", "6;Materialaufwand", ";in %", "7;EBITDA", ";in % vom Umsatz", ";davon Inland"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	checkLines(t, "nodes", describe(tree), []string{
		"6|6 Materialaufwand|1|aggregate|-", "6.1|6.1 RHB|2|leaf|6", "|in %|2|ratio|6",
		"7|7 EBITDA|1|leaf|-", "|in % vom Umsatz|2|ratio|7", "|davon Inland|2|thereof|7",
	})
	checkLines(t, "decisions", decisions(tree), []string{
		`A4 "in %" → ratio of 6 Materialaufwand`, `A6 "in % vom Umsatz" → ratio of 7 EBITDA`, `A7 "davon Inland" → thereof of 7 EBITDA`,
	})
	if m := tree.Find("6"); len(m.Children) != 1 || len(m.Thereof) != 1 || !m.Thereof[0].Attached() {
		t.Errorf("ratio row is a child: %+v", m)
	}
	off := DefaultOptions()
	off.Ratio = nil
	tree, err = BuildRows(rows("7;EBITDA", ";in % vom Umsatz"), off)
	if err != nil {
		t.Fatal(err)
	}
	checkLines(t, "nodes without ratio rows", describe(tree), []string{"7|7 EBITDA|1|leaf|-", "|in % vom Umsatz|1|calc_total|-"})
}

// An empty configured definition declares a calc total without components:
// an input line others build on, no value search, no warning.
func TestInputCalcTotal(t *testing.T) {
	grid := [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta"},
		{"10", "EBIT", 100, 50},
		{"8", "Abschreibungen", -20, -10},
		{"27", "EBITDA", 120, 60},
		{nil, "Bereinigungen", 5, 0},
		{nil, "bereinigtes EBITDA", 125, 60},
	}
	sh, l := loadGrid(t, grid)
	opts := DefaultOptions()
	opts.CalcDefinitions = []ConfigDefinition{
		{Name: "27", Components: []ConfigComponent{{1, "10"}, {-1, "8"}}},
		{Name: "Bereinigungen"},
		{Name: "bereinigtes EBITDA", Components: []ConfigComponent{{1, "27"}, {1, "Bereinigungen"}}},
	}
	tree, err := Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	checkWarnings(t, tree, nil)
	var got []string
	for _, n := range tree.Nodes {
		if n.Type == CalcTotal {
			got = append(got, n.Label+" = "+n.Calc.Formula())
		}
	}
	checkLines(t, "calc totals", got, []string{
		"27 EBITDA = [10] - [8]", "Bereinigungen = ", "bereinigtes EBITDA = [27 EBITDA] + [Bereinigungen]",
	})
	if tree.ComponentCount() != 4 {
		t.Errorf("components = %d, want 4", tree.ComponentCount())
	}
}

func TestTreeAppendStatements(t *testing.T) {
	bilanz, err := BuildRows(rows("1.1;Kasse", "1;Liquide Mittel"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	guv, err := BuildRows(rows("1;Umsatz", ";in %"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	all := &Tree{}
	all.Append(bilanz, "Bilanz")
	all.Append(guv, "GuV")
	var got []string
	for _, n := range all.Nodes {
		got = append(got, n.Statement+":"+n.Label)
	}
	checkLines(t, "statements", got, []string{"Bilanz:1 Liquide Mittel", "Bilanz:1.1 Kasse", "GuV:1 Umsatz", "GuV:in %"})
	if len(all.Decisions) != 1 {
		t.Errorf("decisions = %v", all.Decisions)
	}
}
