package config

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ralforion/guv2parquet/internal/layout"
)

func TestStatementSpecs(t *testing.T) {
	c, err := Parse([]byte(`
hierarchy:
  grand_total: Jahresergebnis
  unnumbered: skip
  section_totals: {position: header, sort_order: footer}
  calc_total_definitions: {EBIT: ["+1"]}
statements:
  - name: Bilanz
    first_row: 10
  - name: " GuV "
    first_row: 20
    last_row: 30
    hierarchy:
      unnumbered: error
      section_totals: {position: auto}
      calc_total_definitions: {}
  - name: Anhang
    first_row: 40
`))
	if err != nil {
		t.Fatal(err)
	}
	specs, err := c.StatementSpecs()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range specs {
		o := s.Options
		got = append(got, strings.Join([]string{s.Name, itoa(s.FirstRow), itoa(s.LastRow), string(o.Unnumbered), o.GrandTotal,
			o.Footer.Position, o.Footer.SortOrder, itoa(len(o.CalcDefinitions))}, "|"))
	}
	want := []string{
		"Bilanz|10|19|skip|Jahresergebnis|header|footer|1", // up to the next statement; top-level keys
		"GuV|20|30|error|Jahresergebnis|auto|footer|0",     // own keys win, key by key; {} = no definitions
		"Anhang|40|0|skip|Jahresergebnis|header|footer|1",  // the last one ends with the data
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("specs:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	ov, err := c.LayoutOverrides()
	if err != nil || ov.FirstRow != 10 || ov.LastRow != 0 || ov.EndScanFrom != 40 {
		t.Errorf("overrides: first %d, last %d, scan from %d, %v", ov.FirstRow, ov.LastRow, ov.EndScanFrom, err)
	}
	// clone keeps "none" ({}) apart from "unset"
	d := c.clone()
	if d.Statements[1].Hierarchy.CalcTotalDefinitions == nil || d.Statements[0].Hierarchy.CalcTotalDefinitions != nil {
		t.Errorf("clone: %#v / %#v", d.Statements[1].Hierarchy.CalcTotalDefinitions, d.Statements[0].Hierarchy.CalcTotalDefinitions)
	}
	out, err := d.Marshal("x")
	if err != nil || !strings.Contains(string(out), "calc_total_definitions: {}") {
		t.Errorf("marshal:\n%s %v", out, err)
	}
	if _, err := Parse(out); err != nil {
		t.Errorf("round trip: %v", err)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

// The column types' names before v0.6.0 still work: elimination =
// consolidation, consolidated = corporate_group.
func TestLegacyColumnTypes(t *testing.T) {
	c, err := Parse([]byte("columns:\n  types:\n    '^KapKo': elimination\n    '^Konzern': consolidated\n  expect:\n    - {col: H, header: Gesamt, type: consolidated}\n"))
	if err != nil {
		t.Fatal(err)
	}
	ov, err := c.LayoutOverrides()
	if err != nil {
		t.Fatal(err)
	}
	if ov.Types[0].Type != layout.Consolidation || ov.Types[1].Type != layout.CorporateGroup || ov.Expect[0].Type != layout.CorporateGroup {
		t.Errorf("types %+v, expect %+v", ov.Types, ov.Expect)
	}
	if _, err := Parse([]byte("columns:\n  types:\n    '^X': konsolidiert\n")); err == nil || !strings.Contains(err.Error(), "consolidation, corporate_group") {
		t.Errorf("unknown type: err = %v", err)
	}
}
