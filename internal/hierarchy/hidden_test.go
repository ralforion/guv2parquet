package hierarchy

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// hiddenFixture: row 4 (1.2) and column D (C200) are hidden.
func hiddenFixture(t *testing.T) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	grid := [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta"},
		{"1", "Umsatz", fx{100, "C3+C4"}, fx{50, "D3+D4"}},
		{"1.1", "Inland", 60, 30},
		{"1.2", "Ausland", 40, 20},
		{"2", "Material", -10, -5},
	}
	for r, row := range grid {
		for c, v := range row {
			ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
			var err error
			switch v := v.(type) {
			case fx:
				if err = f.SetCellValue("Sheet1", ref, v.v); err == nil {
					err = f.SetCellFormula("Sheet1", ref, v.f)
				}
			default:
				err = f.SetCellValue("Sheet1", ref, v)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.SetRowVisible("Sheet1", 4, false); err != nil {
		t.Fatal(err)
	}
	if err := f.SetColVisible("Sheet1", "D", false); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "hidden.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSkipHidden(t *testing.T) {
	sh, err := excel.Load(hiddenFixture(t), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, skip := range []bool{false, true} {
		l, err := layout.DetectWith(sh, layout.Overrides{SkipHidden: skip})
		if err != nil {
			t.Fatal(err)
		}
		opts := DefaultOptions()
		opts.SkipHidden = skip
		tree, err := Build(sh, l, opts)
		if err != nil {
			t.Fatal(err)
		}
		var codes []string
		for _, n := range tree.Nodes {
			codes = append(codes, n.Code)
		}
		if !skip {
			// default: hidden rows and columns are included
			if got := strings.Join(codes, " "); got != "1 1.1 1.2 2" || len(l.ValueCols) != 2 || len(tree.SkippedRows) != 0 || len(tree.Warnings) != 0 {
				t.Errorf("default: nodes %s, value cols %d, skipped %v, warnings %v", got, len(l.ValueCols), tree.SkippedRows, tree.Warnings)
			}
			continue
		}
		if got := strings.Join(codes, " "); got != "1 1.1 2" || len(l.ValueCols) != 1 || l.ValueCols[0].Letter != "C" ||
			len(l.SkippedCols) != 1 || l.SkippedCols[0] != 4 || len(tree.SkippedRows) != 1 || tree.SkippedRows[0] != 4 {
			t.Errorf("skip: nodes %s, value cols %+v, skipped cols %v rows %v", got, l.ValueCols, l.SkippedCols, tree.SkippedRows)
		}
		// the aggregate's formula still references the hidden row
		if len(tree.Warnings) != 1 || !strings.Contains(tree.Warnings[0].String(),
			"A2: formula C2 (C3+C4) is not a plain sum of position rows: references hidden row 4, which skip_hidden leaves out") {
			t.Errorf("warnings = %v", tree.Warnings)
		}
	}
}
