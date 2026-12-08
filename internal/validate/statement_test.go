package validate

import (
	"testing"
	"time"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/flatten"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// Two statements with the same positions (two breakdowns listing the same
// items) and the same calc-total name: keys, rollups and recomputes stay
// within each statement.
func TestStatementsKeepKeysApart(t *testing.T) {
	path := workbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "Gesamt"},
		{"1.1", "Lizenzen", 30, 30}, {"1.2", "Gebühren", 20, 20}, {"1", "Konzernaufwand", 50, 50}, {"2", "Summe Aufriss", 50, 50},
		{nil},
		{"1.1", "Lizenzen", 7, 7}, {"1.2", "Gebühren", 3, 3}, {"1", "Konzernaufwand", 10, 10}, {"2", "Summe Aufriss", 11, 11},
	})
	sh, err := excel.Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.DetectWith(sh, layout.Overrides{HeaderRow: 1, FirstRow: 2, LastRow: 10, CodeCol: 1, TextCol: 2})
	if err != nil {
		t.Fatal(err)
	}
	opts := hierarchy.DefaultOptions()
	opts.CalcDefinitions = []hierarchy.ConfigDefinition{{Name: "2", Components: []hierarchy.ConfigComponent{{Sign: 1, Ref: "1"}}}}
	tree := &hierarchy.Tree{}
	for _, st := range []struct {
		name        string
		first, last int
	}{{"A", 2, 5}, {"B", 7, 10}} {
		part := *l
		part.FirstDataRow, part.LastDataRow = st.first, st.last
		t2, err := hierarchy.Build(sh, &part, opts)
		if err != nil {
			t.Fatal(err)
		}
		tree.Append(t2, st.name)
	}
	res := flatten.Flatten(sh, l, tree, flatten.Meta{SourceFile: "x.xlsx", SourceSheet: sh.Name, Scenario: "ACT",
		LoadTS: time.Unix(0, 0), Values: flatten.DefaultValueOptions()})
	rep := Validate(Input{Layout: l, Tree: tree, Records: res.Records, Issues: res.Issues}, DefaultOptions())
	var got []string
	for _, f := range rep.Findings {
		got = append(got, f.String())
	}
	// only B's calc total is off (11 ≠ 10), once per column, named with its statement
	want := []string{
		"warning [calc_total] C10 B / 2 Summe Aufriss C100: calc total 11.0000 ≠ recomputed 10.0000 from its definition (difference 1.0000)",
		"warning [calc_total] D10 B / 2 Summe Aufriss Gesamt: calc total 11.0000 ≠ recomputed 10.0000 from its definition (difference 1.0000)",
	}
	if len(got) != len(want) {
		t.Fatalf("findings:\n%v\nwant:\n%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("finding %d = %s\nwant %s", i, got[i], want[i])
		}
	}
}
