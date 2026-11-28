package hierarchy

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// planRegex is the code_regex example of PLAN §4.1.
const planRegex = `^\s*(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:\.(\d+))?\.?\s+(.+?)\s*$`

func TestNewCodePatternErrors(t *testing.T) {
	for _, expr := range []string{`(`, `^\d+ .+$`, `^(.+)$`, `^(?P<text>.+)$`} {
		if _, err := NewCodePattern(expr); err == nil {
			t.Errorf("NewCodePattern(%q): want error", expr)
		}
	}
}

func TestCodePatternParse(t *testing.T) {
	plan, _ := NewCodePattern(planRegex)
	custom, _ := NewCodePattern(`^(K\d+)(?:-(\d+))?\s+(.+)$`)
	trailing, _ := NewCodePattern(`^(?P<text>.+?)\s+\[(\d+)(?:\.(\d+))?\]$`)
	tests := []struct {
		p               *CodePattern
		in              string
		raw, code, text string
		depth           int
		ok              bool
	}{
		{plan, "1. Umsatzerloese", "1.", "1", "Umsatzerloese", 1, true},
		{plan, "  2.1.3   Fremdbezug ", "2.1.3", "2.1.3", "Fremdbezug", 3, true},
		{plan, "2.1.3.4 Fremdleistungen", "2.1.3.4", "2.1.3.4", "Fremdleistungen", 4, true},
		{plan, "EBITDA", "", "", "EBITDA", 0, false},
		{plan, "2.1", "", "", "2.1", 0, false}, // the example regex needs a text
		{custom, "K10 Umsatz", "K10", "K10", "Umsatz", 1, true},
		{custom, "K10-2 Ausland", "K10-2", "K10.2", "Ausland", 2, true},
		{trailing, "Umsatz Inland [1.2]", "1.2", "1.2", "Umsatz Inland", 2, true},
	}
	for _, tt := range tests {
		c, text, ok := tt.p.Parse(tt.in)
		if c.Raw != tt.raw || c.String() != tt.code || text != tt.text || c.Depth() != tt.depth || ok != tt.ok {
			t.Errorf("%s.Parse(%q) = raw %q code %q text %q depth %d ok %v", tt.p, tt.in, c.Raw, c, text, c.Depth(), ok)
		}
	}
}

// TestCodePatternReproducesBuiltIn: the PLAN regex builds exactly the tree
// the built-in parser builds for the reference workbook.
func TestCodePatternReproducesBuiltIn(t *testing.T) {
	sh, err := excel.Load(refWorkbook, "GuV")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.Detect(sh)
	if err != nil {
		t.Fatal(err)
	}
	builtIn, err := Build(sh, l, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultOptions()
	opts.Codes, _ = NewCodePattern(planRegex)
	custom, err := Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := strings.Join(describe(builtIn), "\n"), strings.Join(describe(custom), "\n"); a != b {
		t.Errorf("trees differ:\nbuilt-in:\n%s\ncode_regex:\n%s", a, b)
	}
	if a, b := strings.Join(defs(builtIn), "\n"), strings.Join(defs(custom), "\n"); a != b {
		t.Errorf("definitions differ:\n%s\n---\n%s", a, b)
	}
}

func TestCodePatternCustomScheme(t *testing.T) {
	opts := DefaultOptions()
	opts.Codes, _ = NewCodePattern(`^(K\d+)(?:-(\d+))?\s+(.+)$`)
	tree, err := BuildRows(rows("K10 Umsatz", "K10-1 Inland", "K10-2 Ausland", "K20 Material", "Rohergebnis", "K30-1 Lücke"), opts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"K10|K10 Umsatz|1|aggregate|-",
		"K10.1|K10-1 Inland|2|leaf|K10",
		"K10.2|K10-2 Ausland|2|leaf|K10",
		"K20|K20 Material|1|leaf|-",
		"|Rohergebnis|1|calc_total|-",
		"K30|K30|1|aggregate|-|virtual",
		"K30.1|K30-1 Lücke|2|leaf|K30",
	}
	if got := describe(tree); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("nodes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(tree.Warnings) != 1 || !strings.Contains(fmt.Sprint(tree.Warnings[0]), "no parent row K30") {
		t.Errorf("warnings = %v", tree.Warnings)
	}
}
