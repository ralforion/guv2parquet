package flatten

import (
	"strings"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// ManualOptions control manual-correction detection (PLAN §5, config
// manual_detection).
type ManualOptions struct {
	FillColors             []string // RRGGBB fill colours that mark manual cells
	HardcodedInFormulaRows bool     // constant entity cell among formula siblings
	Comments               bool     // a cell comment/note marks the cell
}

// DefaultManualOptions: yellow / orange fills, hardcoded overrides, comments.
func DefaultManualOptions() ManualOptions {
	return ManualOptions{FillColors: []string{"FFFF00", "FFC000"}, HardcodedInFormulaRows: true, Comments: true}
}

// Manual reasons.
const (
	ReasonHardcoded = "hardcoded"  // constant while most sibling entity cells are formulas
	ReasonFill      = "fill_color" // highlighted with a configured fill colour
	ReasonComment   = "comment"    // has a comment/note
)

// ManualCell is a value cell detected as a manual correction.
type ManualCell struct {
	Ref     string
	Reasons []string
	Comment string
	Node    *hierarchy.Node
	Column  layout.ValueColumn
}

// manualReasons applies the rules of PLAN §5 to the cell of column vc in the
// row cells (all value cells of the node's value row, in value-column order).
func manualReasons(o ManualOptions, cols []layout.ValueColumn, cells []excel.Cell, i int) []string {
	c, vc := cells[i], cols[i]
	var reasons []string
	if o.HardcodedInFormulaRows && vc.Type == layout.Entity && !c.IsFormula() && c.Kind != excel.KindEmpty {
		formulas, constants := 0, 0
		for j, s := range cells {
			if j == i || cols[j].Type != layout.Entity {
				continue
			}
			switch {
			case s.IsFormula():
				formulas++
			case s.Kind != excel.KindEmpty:
				constants++
			}
		}
		if formulas > constants {
			reasons = append(reasons, ReasonHardcoded)
		}
	}
	if c.Style.FillColor != "" {
		for _, f := range o.FillColors {
			if strings.EqualFold(strings.TrimPrefix(f, "#"), c.Style.FillColor) {
				reasons = append(reasons, ReasonFill)
				break
			}
		}
	}
	if o.Comments && strings.TrimSpace(c.Comment) != "" {
		reasons = append(reasons, ReasonComment)
	}
	return reasons
}
