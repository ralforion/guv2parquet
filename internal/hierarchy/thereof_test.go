package hierarchy

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// describeAll renders nodes as "label|depth|type|owner-label" (owner = parent).
func describeAll(t *Tree) []string {
	var out []string
	for _, n := range t.Nodes {
		owner := "-"
		if n.Parent != nil {
			owner = n.Parent.Label
		}
		out = append(out, fmt.Sprintf("%s|%d|%s|%s", n.Label, n.Depth, n.Type, owner))
	}
	return out
}

func TestThereofRows(t *testing.T) {
	off := DefaultOptions()
	off.Thereof = nil
	tests := []struct {
		name     string
		rows     []Row
		opts     Options
		want     []string
		warnings []string
	}{
		{
			name: "two davon rows below a level-2 leaf; parent stays leaf, next position continues",
			rows: rows("4.;Material", "4.1;Wareneinsatz", ";davon IC", ";Davon Dritte", "4.2;Leistungen"),
			opts: DefaultOptions(),
			want: []string{
				"4. Material|1|aggregate|-",
				"4.1 Wareneinsatz|2|leaf|4. Material",
				"davon IC|3|thereof|4.1 Wareneinsatz",
				"Davon Dritte|3|thereof|4.1 Wareneinsatz",
				"4.2 Leistungen|2|leaf|4. Material",
			},
		},
		{
			name: "below a level-1 aggregate, combined labels",
			rows: rows("1 Umsatz", "  davon: Inland", "1.1 Brutto"),
			opts: DefaultOptions(),
			want: []string{"1 Umsatz|1|aggregate|-", "davon: Inland|2|thereof|1 Umsatz", "1.1 Brutto|2|leaf|1 Umsatz"},
		},
		{
			name: "nachrichtlich below a calc total",
			rows: rows("1;Umsatz", "EBITDA", ";nachrichtlich: Mitarbeiter"),
			opts: DefaultOptions(),
			want: []string{"1 Umsatz|1|leaf|-", "EBITDA|1|calc_total|-", "nachrichtlich: Mitarbeiter|2|thereof|EBITDA"},
		},
		{
			name: "same label below different positions is fine",
			rows: rows("1;A", ";davon IC", "2;B", ";davon IC"),
			opts: DefaultOptions(),
			want: []string{"1 A|1|leaf|-", "davon IC|2|thereof|1 A", "2 B|1|leaf|-", "davon IC|2|thereof|2 B"},
		},
		{
			name:     "below a level-4 position: skipped",
			rows:     rows("1;A", "1.1;B", "1.1.1;C", "1.1.1.1;D", ";davon X"),
			opts:     DefaultOptions(),
			want:     []string{"1 A|1|aggregate|-", "1.1 B|2|aggregate|1 A", "1.1.1 C|3|aggregate|1.1 B", "1.1.1.1 D|4|leaf|1.1.1 C"},
			warnings: []string{`A6: thereof row "davon X" below level-4 position 1.1.1.1 cannot get its own level; skipped`},
		},
		{
			name:     "before any position: skipped",
			rows:     rows(";davon X", "1;A"),
			opts:     DefaultOptions(),
			want:     []string{"1 A|1|leaf|-"},
			warnings: []string{`A2: thereof row "davon X" has no position above it; skipped`},
		},
		{
			name:     "below the grand total: skipped",
			rows:     rows("1;A", "Jahresergebnis", ";davon X"),
			opts:     DefaultOptions(),
			want:     []string{"1 A|1|leaf|-", "Jahresergebnis|0|grand_total|-"},
			warnings: []string{"below the grand total"},
		},
		{
			name:     "detection off: davon row is an unnumbered calc total",
			rows:     rows("1;A", ";davon X"),
			opts:     off,
			want:     []string{"1 A|1|leaf|-", "davon X|1|calc_total|-"},
			warnings: []string{"not in the calc-total list"},
		},
		{
			name: "numbered row containing davon stays a position",
			rows: rows("1;A", "1.1;davon X"),
			opts: DefaultOptions(),
			want: []string{"1 A|1|aggregate|-", "1.1 davon X|2|leaf|1 A"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree, err := BuildRows(tt.rows, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(describeAll(tree), "\n"); got != strings.Join(tt.want, "\n") {
				t.Errorf("nodes:\n%s\nwant:\n%s", got, strings.Join(tt.want, "\n"))
			}
			if len(tree.Warnings) != len(tt.warnings) {
				t.Fatalf("warnings = %v, want %v", tree.Warnings, tt.warnings)
			}
			for i, w := range tt.warnings {
				if !strings.Contains(tree.Warnings[i].String(), w) {
					t.Errorf("warning %d = %q, want containing %q", i, tree.Warnings[i], w)
				}
			}
		})
	}
}

func TestThereofDuplicate(t *testing.T) {
	_, err := BuildRows(rows("1;A", ";davon IC", ";Davon  IC"), DefaultOptions())
	if !errors.Is(err, ErrDuplicate) || !strings.Contains(err.Error(), "A4") || !strings.Contains(err.Error(), "already used in A3") {
		t.Fatalf("err = %v, want duplicate thereof with both refs", err)
	}
}

func TestThereofLinks(t *testing.T) {
	tree, err := BuildRows(rows("4.;Material", "4.1;Wareneinsatz", ";davon IC", "4.2;Leistungen"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	owner := tree.Find("4.1")
	if len(owner.Thereof) != 1 || len(owner.Children) != 0 || owner.Type != Leaf {
		t.Fatalf("4.1: thereof %d, children %d, type %s", len(owner.Thereof), len(owner.Children), owner.Type)
	}
	var path []string
	for _, n := range owner.Thereof[0].Path() {
		path = append(path, n.Label)
	}
	if got := strings.Join(path, " > "); got != "4. Material > 4.1 Wareneinsatz > davon IC" {
		t.Errorf("path = %s", got)
	}
	if got := len(tree.Find("4").Children); got != 2 {
		t.Errorf("4 has %d children, want 2 (thereof not counted)", got)
	}
}

// TestThereofSyntheticWorkbook runs excel → layout → hierarchy on a generated sheet.
func TestThereofSyntheticWorkbook(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	data := [][]any{
		{"Pos", "Text", "C100 Alpha", "C200 Beta"},
		{"1.", "Umsatzerlöse", 300, 200},
		{"1.1", "Inland", 200, 150},
		{nil, "davon IC", 20, 10},
		{"1.2", "Ausland", 100, 50},
		{"2.", "Materialaufwand", -50, -40},
		{nil, "nachrichtlich: Mengen (t)", 12, 9},
	}
	for r, row := range data {
		for c, v := range row {
			if v == nil {
				continue
			}
			ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
			if err := f.SetCellValue("Sheet1", ref, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	p := filepath.Join(t.TempDir(), "davon.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	sh, err := excel.Load(p, "")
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
	want := []string{
		"1. Umsatzerlöse|1|aggregate|-",
		"1.1 Inland|2|leaf|1. Umsatzerlöse",
		"davon IC|3|thereof|1.1 Inland",
		"1.2 Ausland|2|leaf|1. Umsatzerlöse",
		"2. Materialaufwand|1|leaf|-",
		"nachrichtlich: Mengen (t)|2|thereof|2. Materialaufwand",
	}
	if got := strings.Join(describeAll(tree), "\n"); got != strings.Join(want, "\n") {
		t.Errorf("nodes:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
	if len(tree.Warnings) != 0 {
		t.Errorf("warnings = %v", tree.Warnings)
	}
	if n := tree.Nodes[2]; n.Row != 4 || n.Ref != "A4" {
		t.Errorf("davon IC row/ref = %d %s, want 4 A4", n.Row, n.Ref)
	}
}
