package hierarchy

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

const refWorkbook = "../../testdata/GuV_Beispiel.xlsx"

func TestParseCode(t *testing.T) {
	tests := []struct {
		in, norm, parent string
		depth            int
		ok               bool
	}{
		{"1.", "1", "", 1, true},
		{" 10. ", "10", "", 1, true},
		{"1.1", "1.1", "1", 2, true},
		{"2.1.3.4", "2.1.3.4", "2.1.3", 4, true},
		{"2.1.3.4.5", "2.1.3.4.5", "2.1.3.4", 5, true},
		{"2.1.", "2.1", "2", 2, true},
		{"", "", "", 0, false},
		{"1..2", "", "", 0, false},
		{".1", "", "", 0, false},
		{"EBIT", "", "", 0, false},
		{"1 Umsatz", "", "", 0, false},
	}
	for _, tt := range tests {
		c, ok := ParseCode(tt.in)
		if ok != tt.ok || c.String() != tt.norm || c.Depth() != tt.depth || c.ParentCode() != tt.parent {
			t.Errorf("ParseCode(%q) = %q depth %d parent %q ok %v, want %q %d %q %v",
				tt.in, c, c.Depth(), c.ParentCode(), ok, tt.norm, tt.depth, tt.parent, tt.ok)
		}
	}
}

func TestSplitLabel(t *testing.T) {
	tests := []struct {
		in, code, text string
		ok             bool
	}{
		{"2.1.3 Fremdbezug", "2.1.3", "Fremdbezug", true},
		{"  1.  Umsatzerlöse  brutto ", "1", "Umsatzerlöse brutto", true},
		{"2.1", "2.1", "", true},
		{"EBITDA", "", "EBITDA", false},
		{"  Summe   2.1 ", "", "Summe 2.1", false},
		{"", "", "", false},
	}
	for _, tt := range tests {
		c, text, ok := SplitLabel(tt.in)
		if c.String() != tt.code || text != tt.text || ok != tt.ok {
			t.Errorf("SplitLabel(%q) = (%q, %q, %v), want (%q, %q, %v)", tt.in, c, text, ok, tt.code, tt.text, tt.ok)
		}
	}
}

func TestFoldName(t *testing.T) {
	for _, tt := range []struct{ a, b string }{
		{"Jahresüberschuss", "jahresueberschuss"},
		{"  EBIT  nach  Umlagen", "ebit nach umlagen"},
		{"Größe", "groesse"},
	} {
		if foldName(tt.a) != foldName(tt.b) {
			t.Errorf("foldName(%q) = %q != foldName(%q) = %q", tt.a, foldName(tt.a), tt.b, foldName(tt.b))
		}
	}
}

// describe renders nodes as "code|label|depth|type|parent[|virtual]".
func describe(t *Tree) []string {
	var out []string
	for _, n := range t.Nodes {
		parent := "-"
		if n.Parent != nil {
			parent = n.Parent.Code
		}
		s := fmt.Sprintf("%s|%s|%d|%s|%s", n.Code, n.Label, n.Depth, n.Type, parent)
		if n.Virtual {
			s += "|virtual"
		}
		out = append(out, s)
	}
	return out
}

func rows(specs ...string) []Row {
	// spec "code;text" (split) or "label" (combined); row numbers from 2
	var rs []Row
	for i, s := range specs {
		code, text, _ := strings.Cut(s, ";")
		rs = append(rs, Row{Row: i + 2, Ref: fmt.Sprintf("A%d", i+2), Code: code, Text: text})
	}
	return rs
}

func TestBuildRows(t *testing.T) {
	opts := DefaultOptions()
	skip := DefaultOptions()
	skip.Unnumbered = WarnSkip
	tests := []struct {
		name     string
		rows     []Row
		opts     Options
		want     []string
		warnings []string // substrings, in order
	}{
		{
			name: "four levels, ragged leaf, trailing dots normalised",
			rows: rows("2.;Materialaufwand", "2.1;Roh-, Hilfs-", "2.1.3;Fremdbezug", "2.1.3.4;Fremdleistungen", "2.2;Bezogene Leistungen", "3.;Personal"),
			opts: opts,
			want: []string{
				"2|2. Materialaufwand|1|aggregate|-",
				"2.1|2.1 Roh-, Hilfs-|2|aggregate|2",
				"2.1.3|2.1.3 Fremdbezug|3|aggregate|2.1",
				"2.1.3.4|2.1.3.4 Fremdleistungen|4|leaf|2.1.3",
				"2.2|2.2 Bezogene Leistungen|2|leaf|2",
				"3|3. Personal|1|leaf|-",
			},
		},
		{
			name: "combined labels",
			rows: rows("1 Umsatz", "1.1  Inland ", "1.2 Ausland"),
			opts: opts,
			want: []string{"1|1 Umsatz|1|aggregate|-", "1.1|1.1 Inland|2|leaf|1", "1.2|1.2 Ausland|2|leaf|1"},
		},
		{
			name:     "parent gap of one level",
			rows:     rows("2;Material", "2.1.3;Fremdbezug"),
			opts:     opts,
			want:     []string{"2|2 Material|1|aggregate|-", "2.1|2.1|2|aggregate|2|virtual", "2.1.3|2.1.3 Fremdbezug|3|leaf|2.1"},
			warnings: []string{"A3: parent gap: position 2.1.3 has no parent row 2.1"},
		},
		{
			name:     "parent gap of two levels",
			rows:     rows("3.1.1;Tief", "3.1.2;Tief 2"),
			opts:     opts,
			want:     []string{"3|3|1|aggregate|-|virtual", "3.1|3.1|2|aggregate|3|virtual", "3.1.1|3.1.1 Tief|3|leaf|3.1", "3.1.2|3.1.2 Tief 2|3|leaf|3.1"},
			warnings: []string{"position 3.1 has no parent row 3;", "position 3.1.1 has no parent row 3.1;"},
		},
		{
			name:     "section re-opened after a calc total",
			rows:     rows("1;Umsatz", "1.1;Inland", "EBIT", "1.2;Ausland"),
			opts:     opts,
			want:     []string{"1|1 Umsatz|1|aggregate|-", "1.1|1.1 Inland|2|leaf|1", "|EBIT|1|calc_total|-", "1.2|1.2 Ausland|2|leaf|1"},
			warnings: []string{"A5: position 1.2 appears after its parent 1 (A2) was closed"},
		},
		{
			name: "unnumbered calc totals, umlaut folding, grand total",
			rows: rows("1;Umsatz", ";Rohergebnis", "2;Steuern", "jahresueberschuss", ";Jahresergebnis"),
			opts: opts,
			want: []string{"1|1 Umsatz|1|leaf|-", "|Rohergebnis|1|calc_total|-", "2|2 Steuern|1|leaf|-", "|jahresueberschuss|1|calc_total|-", "|Jahresergebnis|0|grand_total|-"},
		},
		{
			name:     "unknown unnumbered row attached as calc total",
			rows:     rows("1;Umsatz", "Deckungsbeitrag"),
			opts:     opts,
			want:     []string{"1|1 Umsatz|1|leaf|-", "|Deckungsbeitrag|1|calc_total|-"},
			warnings: []string{`A3: unnumbered row "Deckungsbeitrag" not in the calc-total list`},
		},
		{
			name:     "unknown unnumbered row skipped",
			rows:     rows("1;Umsatz", "Deckungsbeitrag", "2;Material"),
			opts:     skip,
			want:     []string{"1|1 Umsatz|1|leaf|-", "2|2 Material|1|leaf|-"},
			warnings: []string{`unnumbered row "Deckungsbeitrag" skipped`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree, err := BuildRows(tt.rows, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			got := describe(tree)
			if strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("nodes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
			if len(tree.Warnings) != len(tt.warnings) {
				t.Fatalf("warnings = %v, want %d", tree.Warnings, len(tt.warnings))
			}
			for i, w := range tt.warnings {
				if !strings.Contains(tree.Warnings[i].String(), w) {
					t.Errorf("warning %d = %q, want containing %q", i, tree.Warnings[i], w)
				}
			}
		})
	}
}

func TestBuildRowsErrors(t *testing.T) {
	strict := DefaultOptions()
	strict.Unnumbered = Fail
	tests := []struct {
		name    string
		rows    []Row
		opts    Options
		want    error
		wantMsg []string
	}{
		{"duplicate code", rows("1;Umsatz", "1.1;A", "1.1.;B"), DefaultOptions(), ErrDuplicate, []string{"A4", "code 1.1 already used in A3"}},
		{"duplicate unnumbered", rows("1;Umsatz", "EBIT", "ebit"), DefaultOptions(), ErrDuplicate, []string{"A4", `"ebit" already used in A3`}},
		{"too deep", rows("1;A", "1.1;B", "1.1.1;C", "1.1.1.1;D", "1.1.1.1.1;E"), DefaultOptions(), ErrTooDeep, []string{"A6", "5 levels, max 4"}},
		{"two grand totals", rows("1;A", "Jahresergebnis", "Jahresergebnis"), DefaultOptions(), ErrTwoGrandTotal, []string{"A4"}},
		{"unnumbered strict", rows("1;A", "Deckungsbeitrag"), strict, ErrUnnumbered, []string{"A3"}},
		{"no rows", nil, DefaultOptions(), ErrNoRows, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := BuildRows(tt.rows, tt.opts)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			for _, m := range tt.wantMsg {
				if !strings.Contains(err.Error(), m) {
					t.Errorf("err %q lacks %q", err, m)
				}
			}
		})
	}
}

func TestBuildRowsCollectsAllErrors(t *testing.T) {
	_, err := BuildRows(rows("1;A", "1;B", "2;C", "2;D"), DefaultOptions())
	if err == nil || !strings.Contains(err.Error(), "A3") || !strings.Contains(err.Error(), "A5") {
		t.Fatalf("err = %v, want both duplicates", err)
	}
}

func TestNodePath(t *testing.T) {
	tree, err := BuildRows(rows("2;M", "2.1;R", "2.1.3;F", "Jahresergebnis"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range tree.Find("2.1.3").Path() {
		got = append(got, n.Code)
	}
	if strings.Join(got, ">") != "2>2.1>2.1.3" {
		t.Errorf("path = %v", got)
	}
	if p := tree.Nodes[3].Path(); len(p) != 0 {
		t.Errorf("grand total path = %v, want empty", p)
	}
	if tree.Find("") != nil || tree.Find("9") != nil {
		t.Error("Find of empty/unknown code must be nil")
	}
}

func TestBuildReferenceWorkbook(t *testing.T) {
	sh, err := excel.Load(refWorkbook, "GuV")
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
	if len(tree.Nodes) != 27 || len(tree.Warnings) != 0 {
		t.Fatalf("nodes = %d, warnings = %v; want 27, none", len(tree.Nodes), tree.Warnings)
	}
	byType := map[NodeType][]string{}
	level2Leaves := 0
	for _, n := range tree.Nodes {
		if n.Depth == 1 {
			byType[n.Type] = append(byType[n.Type], n.Code)
		} else if n.Depth == 2 && n.Type == Leaf {
			level2Leaves++
		}
		if n.Type == Aggregate && len(n.Children) != 2 {
			t.Errorf("aggregate %s has %d children, want 2", n.Code, len(n.Children))
		}
	}
	// Golden facts PLAN §2.3: aggregates 1,2,4,5,6,8; 12 level-2 leaves. Calc totals
	// (3,7,9,11,13,15) are still plain level-1 leaves here; formula analysis
	// reclassifies them.
	if got := strings.Join(byType[Aggregate], ","); got != "1,2,4,5,6,8" {
		t.Errorf("aggregates = %s", got)
	}
	if got := strings.Join(byType[Leaf], ","); got != "3,7,9,10,11,12,13,14,15" {
		t.Errorf("level-1 leaves = %s", got)
	}
	if level2Leaves != 12 {
		t.Errorf("level-2 leaves = %d, want 12", level2Leaves)
	}
	if n := tree.Find("7"); n == nil || n.Label != "7. EBITDA" || n.RawCode != "7." || n.Row != 18 || n.Ref != "A18" {
		t.Errorf("node 7 = %+v", n)
	}
}
