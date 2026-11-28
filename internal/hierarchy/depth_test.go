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

// textRows builds split-mode rows without codes; indent per row (for indent mode).
func textRows(texts []string, indents ...int) []Row {
	var rs []Row
	for i, t := range texts {
		r := Row{Row: i + 2, Ref: fmt.Sprintf("A%d", i+2), Text: t}
		if i < len(indents) {
			r.Style.Indent = indents[i]
		}
		rs = append(rs, r)
	}
	return rs
}

func TestLeadingSpaces(t *testing.T) {
	for in, want := range map[string]int{"x": 0, "  x": 2, "   x": 3, "\tx": 4, "    ": 4, "": 0} {
		if got := leadingSpaces(in); got != want {
			t.Errorf("leadingSpaces(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestDepthFrom(t *testing.T) {
	spaces, indent := DefaultOptions(), DefaultOptions()
	spaces.DepthFrom, indent.DepthFrom = DepthFromSpaces, DepthFromIndent
	tests := []struct {
		name     string
		rows     []Row
		opts     Options
		want     []string
		warnings []string
	}{
		{
			name: "leading spaces, 2-space steps, a level gap, calc total and davon row keep their rules",
			rows: textRows([]string{"Umsatz", "  Inland", "  Ausland", "  davon IC", "Material", "    Fremd", "Rohergebnis"}),
			opts: spaces,
			want: []string{
				"1|Umsatz|1|aggregate|-",
				"1.1|Inland|2|leaf|1",
				"1.2|Ausland|2|leaf|1",
				"|davon IC|3|thereof|1.2",
				"2|Material|1|aggregate|-",
				"2.0|2.0|2|aggregate|2|virtual",
				"2.0.1|Fremd|3|leaf|2.0",
				"|Rohergebnis|1|calc_total|-",
			},
			warnings: []string{"parent gap: position 2.0.1 has no parent row 2.0"},
		},
		{
			name: "Excel indent, any step; same name below different parents is fine",
			rows: textRows([]string{"Umsatz", "Sonstige", "Material", "Sonstige", "Steuern"}, 0, 2, 0, 2, 0),
			opts: indent,
			want: []string{"1|Umsatz|1|aggregate|-", "1.1|Sonstige|2|leaf|1", "2|Material|1|aggregate|-", "2.1|Sonstige|2|leaf|2", "3|Steuern|1|leaf|-"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree, err := BuildRows(tt.rows, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			checkLines(t, "nodes", describe(tree), tt.want)
			checkWarnings(t, tree, tt.warnings)
		})
	}
	if _, err := BuildRows(textRows([]string{"a", " b", "  c", "   d", "    e"}), spaces); !errors.Is(err, ErrDepth) || !strings.Contains(err.Error(), "5 distinct spaces values [0 1 2 3 4]") {
		t.Errorf("five levels: err = %v", err)
	}
	if _, err := BuildRows(textRows([]string{"Umsatz", "  Inland", "  inland"}), spaces); !errors.Is(err, ErrDuplicate) || !strings.Contains(err.Error(), `"inland" appears twice below the same parent (A3)`) {
		t.Errorf("duplicate siblings: err = %v", err)
	}
}

// TestDepthFromIndentWorkbook: indentation set as Excel styles, formulas
// classify an unnumbered level-1 row as calc total through the positional codes.
func TestDepthFromIndentWorkbook(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	grid := [][]any{
		{"Position", "C100 Alpha", "C200 Beta"},
		{"Umsatzerlöse", fx{100, "B3+B4"}, fx{50, "C3+C4"}},
		{"Inland", 60, 30},
		{"Ausland", 40, 20},
		{"Materialaufwand", fx{-30, "B6"}, fx{-20, "C6"}},
		{"Fremdleistungen", -30, -20},
		{"Betriebsergebnis", fx{70, "B2+B5"}, fx{30, "C2+C5"}},
	}
	for r, row := range grid {
		for c, v := range row {
			ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
			var err error
			if x, ok := v.(fx); ok {
				if err = f.SetCellValue("Sheet1", ref, x.v); err == nil {
					err = f.SetCellFormula("Sheet1", ref, x.f)
				}
			} else {
				err = f.SetCellValue("Sheet1", ref, v)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	ind, err := f.NewStyle(&excelize.Style{Alignment: &excelize.Alignment{Indent: 1}})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"A3", "A4", "A6"} {
		if err := f.SetCellStyle("Sheet1", ref, ref, ind); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "indent.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	sh, err := excel.Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.DetectWith(sh, layout.Overrides{HeaderRow: 1, CodeCol: 1, Codes: func(s string) (bool, bool) { return false, strings.TrimSpace(s) != "" }})
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultOptions()
	opts.DepthFrom = DepthFromIndent
	tree, err := Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	checkLines(t, "nodes", describe(tree), []string{
		"1|Umsatzerlöse|1|aggregate|-", "1.1|Inland|2|leaf|1", "1.2|Ausland|2|leaf|1",
		"2|Materialaufwand|1|aggregate|-", "2.1|Fremdleistungen|2|leaf|2", "3|Betriebsergebnis|1|calc_total|-",
	})
	checkLines(t, "definitions", defs(tree), []string{"Betriebsergebnis = [1] + [2] (formula)"})
	checkWarnings(t, tree, nil)
}
