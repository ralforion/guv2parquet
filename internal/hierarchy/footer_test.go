package hierarchy

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ralforion/guv2parquet/internal/excel"
)

var footHead = []any{"Nr", "Text", "C100 Alpha", "C200 Beta", "Gesamt"}

// totals renders "code:total_position@footerRow" for every aggregate.
func totals(t *Tree) string {
	var parts []string
	for _, n := range t.Nodes {
		if n.Type == Aggregate {
			parts = append(parts, fmt.Sprintf("%s:%s@%d", n.Code, n.TotalPosition, n.FooterRow))
		}
	}
	return strings.Join(parts, " ")
}

func decisions(t *Tree) []string {
	var out []string
	for _, d := range t.Decisions {
		out = append(out, d.String())
	}
	return out
}

func checkWarnings(t *testing.T, tree *Tree, want []string) {
	t.Helper()
	if len(tree.Warnings) != len(want) {
		t.Fatalf("warnings = %v\nwant %v", tree.Warnings, want)
	}
	for i, w := range want {
		if !strings.Contains(tree.Warnings[i].String(), w) {
			t.Errorf("warning %d = %q\nwant containing %q", i, tree.Warnings[i], w)
		}
	}
}

func checkLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s:\n%s\nwant:\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The PLAN §4.3 example with formulas: captions without values, footers
// recognised by SUM range / + references, Rohergebnis referencing a footer.
func TestFooterWithFormulas(t *testing.T) {
	sh, l := loadGrid(t, [][]any{footHead,
		{"1", "Umsatz", 100, 50, fx{150, "SUM(C2:D2)"}},
		{"2", "Materialaufwand"},
		{"2.1", "Roh-, Hilfs- u. Betriebsstoffe"},
		{"2.1.1", "Rohstoffe", 10, 5, nil},
		{"2.1.2", "Hilfsstoffe", 20, 5, nil},
		{nil, "Summe 2.1", fx{30, "SUM(C5:C6)"}, fx{10, "SUM(D5:D6)"}, fx{40, "SUM(C7:D7)"}},
		{"2.2", "Bezogene Leistungen", 5, 5, nil},
		{nil, "Summe Materialaufwand", fx{35, "C7+C8"}, fx{15, "D7+D8"}, nil},
		{nil, "Rohergebnis", fx{65, "C2-C9"}, fx{35, "D2-D9"}, nil},
		{"3", "Personal", -1, -1, nil},
	})
	tree, err := Build(sh, l, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	checkWarnings(t, tree, nil)
	if got, want := totals(tree), "2:footer@9 2.1:footer@7"; got != want {
		t.Errorf("totals = %s, want %s", got, want)
	}
	checkLines(t, "decisions", decisions(tree), []string{
		`A7 "Summe 2.1" → footer of 2.1 [formula, text, position, value]`,
		`A9 "Summe Materialaufwand" → footer of 2 [formula, text, position, value]`,
		`A10 "Rohergebnis" → calc_total [config]`,
	})
	if len(tree.Nodes) != 8 {
		t.Errorf("nodes = %d, want 8 (footers create no nodes)", len(tree.Nodes))
	}
	n2 := tree.Find("2")
	if n2.ValueRow() != 9 || n2.FooterRef != "A9" || n2.Row != 3 || n2.FormulaClass != ClassAggregate {
		t.Errorf("node 2: value row %d, footer %s, row %d, class %q", n2.ValueRow(), n2.FooterRef, n2.Row, n2.FormulaClass)
	}
	if f := n2.Formulas[0]; f.Ref != "C9" || f.Text != "C7+C8" {
		t.Errorf("node 2 formula = %+v, want the footer cell", f)
	}
	var roh *Node
	for _, n := range tree.Nodes {
		if n.Label == "Rohergebnis" {
			roh = n
		}
	}
	if roh.Calc == nil || roh.Calc.Formula() != "[1] - [2]" {
		t.Errorf("Rohergebnis definition = %+v, want [1] - [2] (footer row resolves to section 2)", roh.Calc)
	}
}

// Formulas pasted as values: text, asterisks, position and value check.
func TestFooterWithoutFormulas(t *testing.T) {
	sh, l := loadGrid(t, [][]any{footHead,
		{"1", "Umsatz", 100, 50},
		{"1.1", "Inland", 60, 30},
		{"1.2", "Ausland", 40, 20},
		{nil, "Total Umsatz", 100, 50},
		{"2", "Material"},
		{"2.1", "A", 10, 10},
		{"2.2", "B", 5, 5},
		{nil, "** Material", 15, 15},
		{"3", "Personal"},
		{"3.1", "Löhne", 7, 7},
		{"3.2", "Sozial", 3, 3},
		{nil, "Zwischenergebnis Personal", 10, 10},
		{"4", "Sonstige"},
		{"4.1", "X", 1, 1},
		{"4.2", "Y", 2, 2},
		{nil, "Deckungsbeitrag", 99, 99},
		{"6", "Abschreibung"},
		{"6.1", "Sachanlagen"},
		{"6.1.1", "Gebäude", 1, 1},
		{"6.1.2", "Maschinen", 2, 2},
		{nil, "*", 3, 3},
		{nil, "**", 3, 3},
	})
	tree, err := Build(sh, l, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := totals(tree), "1:header@5 2:footer@9 3:footer@13 4:header@0 6:footer@23 6.1:footer@22"; got != want {
		t.Errorf("totals = %s\nwant     %s", got, want)
	}
	checkLines(t, "decisions", decisions(tree), []string{
		`A5 "Total Umsatz" → footer of 1 [text, position, value]`,
		`A9 "** Material" → footer of 2 [asterisk, position, value]`,
		`A13 "Zwischenergebnis Personal" → footer of 3 [position, value]`,
		`A17 "Deckungsbeitrag" → calc_total [policy]`,
		`A22 "*" → footer of 6.1 [asterisk, position, value]`,
		`A23 "**" → footer of 6 [asterisk, position, value]`,
	})
	checkWarnings(t, tree, []string{
		`A13: "Zwischenergebnis Personal" accepted as footer of 3 on position+value only`,
		`A17: unnumbered row "Deckungsbeitrag" not in the calc-total list`,
		`A14: aggregate 4 Sonstige has no values in its caption row and no footer was found`,
		`A17: calc total "Deckungsbeitrag": no definition derivable from formulas`,
	})
}

func TestFooterConflicts(t *testing.T) {
	keepFooter, fail, ignore, header := DefaultOptions(), DefaultOptions(), DefaultOptions(), DefaultOptions()
	keepFooter.Footer.HeaderWithValues = "keep_footer"
	fail.Footer.HeaderWithValues = "error"
	ignore.Footer.StyleOnly = "ignore"
	header.Footer.Position = "header"
	section1 := [][]any{footHead, {"1", "Umsatz", 100, 50}, {"1.1", "Inland", 60, 30}, {"1.2", "Ausland", 40, 20}}
	with := func(rows ...[]any) [][]any { return append(append([][]any{}, section1...), rows...) }
	tests := []struct {
		name      string
		grid      [][]any
		opts      Options
		totals    string
		decisions []string
		warnings  []string
	}{
		{
			name:      "caption and footer differ: keep header, warn",
			grid:      with([]any{nil, "Summe 1", 90, 50}),
			opts:      DefaultOptions(),
			totals:    "1:header@5",
			decisions: []string{`A5 "Summe 1" → footer of 1 [text, position]`},
			warnings: []string{
				`A5: footer "Summe 1" of 1: values differ from the sum of its children`,
				`A5: caption A2 and footer "Summe 1" of 1 differ (column C: 100 vs 90); using the header`,
			},
		},
		{
			name:      "keep_footer",
			grid:      with([]any{nil, "Summe 1", 100, 50}),
			opts:      keepFooter,
			totals:    "1:footer@5",
			decisions: []string{`A5 "Summe 1" → footer of 1 [text, position, value]`},
		},
		{
			name:      "footer text names a section that is not open",
			grid:      with([]any{nil, "Summe 9.9", 100, 50}),
			opts:      DefaultOptions(),
			totals:    "1:header@5",
			decisions: []string{`A5 "Summe 9.9" → footer of 1 [position, value]`},
			warnings:  []string{`refers to "9.9", which is no open section`, `on position+value only`},
		},
		{
			name: "formula wins over text",
			grid: [][]any{footHead,
				{"2", "Material"}, {"2.1", "A"}, {"2.1.1", "x", 1, 1}, {"2.1.2", "y", 2, 2},
				{nil, "Summe 2", fx{3, "SUM(C4:C5)"}, fx{3, "SUM(D4:D5)"}},
				{nil, "Summe Material", 3, 3},
			},
			opts:   DefaultOptions(),
			totals: "2:footer@7 2.1:footer@6",
			decisions: []string{
				`A6 "Summe 2" → footer of 2.1 [formula, position, value]`,
				`A7 "Summe Material" → footer of 2 [text, position, value]`,
			},
			warnings: []string{`A6: footer text "Summe 2" points to 2, but its formula sums section 2.1; using 2.1`},
		},
		{
			name: "unknown unnumbered row combining level-1 rows by formula is a calc total without warning",
			grid: [][]any{footHead,
				{"1", "Umsatz", 100, 50}, {"2", "Material", -10, -5}, {"2.1", "A", -10, -5},
				{nil, "Betriebsergebnis", fx{90, "C2+C3"}, fx{45, "D2+D3"}},
			},
			opts:      DefaultOptions(),
			totals:    "2:header@0",
			decisions: []string{`A5 "Betriebsergebnis" → calc_total [formula]`},
		},
		{
			name:      "unnumbered text in the middle of a section is no footer",
			grid:      [][]any{footHead, {"2", "Material", 3, 3}, {"2.1", "A", 1, 1}, {nil, "Zwischentext"}, {"2.2", "B", 2, 2}},
			opts:      DefaultOptions(),
			totals:    "2:header@0",
			decisions: []string{`A4 "Zwischentext" → calc_total [policy]`},
			warnings:  []string{`not in the calc-total list`, `position 2.2 appears after its parent 2 (A2) was closed`, `no definition derivable`},
		},
		{
			name:      "style_only ignore",
			grid:      with([]any{nil, "Zwischenergebnis", 100, 50}),
			opts:      ignore,
			totals:    "1:header@0",
			decisions: []string{`A5 "Zwischenergebnis" → calc_total [policy]`},
			warnings:  []string{`not in the calc-total list`}, // value search: = [1]
		},
		{
			name:      "position header disables footers",
			grid:      with([]any{nil, "Summe 1", 100, 50}),
			opts:      header,
			totals:    "1:header@0",
			decisions: []string{`A5 "Summe 1" → calc_total [policy]`},
			warnings:  []string{`not in the calc-total list`}, // value search: = [1]
		},
		{
			name:      "Gesamtleistung is no footer keyword",
			grid:      with([]any{nil, "Gesamtleistung", 7, 7}),
			opts:      DefaultOptions(),
			totals:    "1:header@0",
			decisions: []string{`A5 "Gesamtleistung" → calc_total [policy]`},
			warnings:  []string{`not in the calc-total list`, `no definition derivable`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh, l := loadGrid(t, tt.grid)
			tree, err := Build(sh, l, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			if got := totals(tree); got != tt.totals {
				t.Errorf("totals = %s, want %s", got, tt.totals)
			}
			checkLines(t, "decisions", decisions(tree), tt.decisions)
			checkWarnings(t, tree, tt.warnings)
		})
	}
	sh, l := loadGrid(t, with([]any{nil, "Summe 1", 100, 50}))
	if _, err := Build(sh, l, fail); !errors.Is(err, ErrFooterConflict) {
		t.Errorf("header_with_values=error: err = %v, want ErrFooterConflict", err)
	}
}

// Style is a supporting signal; without value information (BuildRows) a
// position+style footer is accepted with a warning.
func TestFooterStyleSignal(t *testing.T) {
	rs := rows("1;Umsatz", "1.1;Inland", "1.2;Ausland", ";Zwischenergebnis", "2;Material")
	rs[3].Style = excel.Style{Bold: true, Border: excel.Borders{Top: "thin"}}
	tree, err := BuildRows(rs, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	checkLines(t, "decisions", decisions(tree), []string{`A5 "Zwischenergebnis" → footer of 1 [position, style]`})
	checkWarnings(t, tree, []string{`"Zwischenergebnis" accepted as footer of 1 on position+style only`})
	if n := tree.Find("1"); n.TotalPosition != TotalFooter || n.FooterRow != 5 {
		t.Errorf("node 1 = %s@%d", n.TotalPosition, n.FooterRow)
	}
}

func TestFooterDecisionsForOtherUnnumberedRows(t *testing.T) {
	tree, err := BuildRows(rows("1;Umsatz", ";davon IC", "EBIT", "Jahresergebnis"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	checkLines(t, "decisions", decisions(tree), []string{
		`A3 "davon IC" → thereof of 1 Umsatz`,
		`A4 "EBIT" → calc_total [config]`,
		`A5 "Jahresergebnis" → grand_total [config]`,
	})
}

func TestFooterSortAndMissingValues(t *testing.T) {
	grid := [][]any{footHead,
		{"1", "Umsatz"},
		{"1.1", "Inland", 60, 30},
		{"1.2", "Ausland", 40, 20},
		{nil, "Summe 1", 100, 50},
		{"2", "Material"},         // no values, no footer
		{"2.1", "Roh", -10, nil},  // D empty
		{"2.2", "Fremd", -5, nil}, // D empty → Σ in D stays NULL
		{"3.1.1", "Lücke", 7, 1},  // virtual 3 and 3.1
	}
	sh, l := loadGrid(t, grid)

	tree, err := Build(sh, l, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if n := tree.Find("1"); n.SortRow != 2 || n.TotalPosition != TotalFooter {
		t.Errorf("default: 1 sort row %d total %s", n.SortRow, n.TotalPosition)
	}
	if n := tree.Find("2"); n.TotalPosition != TotalHeader || n.ValueRow() != 6 {
		t.Errorf("default: 2 = %s value row %d", n.TotalPosition, n.ValueRow())
	}
	checkWarnings(t, tree, []string{"parent gap", "parent gap", "aggregate 2 Material has no values in its caption row and no footer was found; values stay NULL"})

	opts := DefaultOptions()
	opts.Footer.SortOrder, opts.Footer.MissingValues = "footer", "sum_children"
	tree, err = Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	if n := tree.Find("1"); n.SortRow != 5 || n.Row != 2 {
		t.Errorf("sort_order footer: 1 sort row %d (row %d), want 5", n.SortRow, n.Row)
	}
	if n := tree.Find("1.1"); n.SortRow != 3 {
		t.Errorf("1.1 sort row %d", n.SortRow)
	}
	for _, code := range []string{"2", "3", "3.1"} {
		if n := tree.Find(code); n.TotalPosition != TotalComputed || n.ValueRow() != 0 {
			t.Errorf("%s = %s value row %d, want computed", code, n.TotalPosition, n.ValueRow())
		}
	}
	checkWarnings(t, tree, []string{"parent gap", "parent gap"}) // no "values stay NULL"
}
