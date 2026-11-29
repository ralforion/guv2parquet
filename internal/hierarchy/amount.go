package hierarchy

import (
	"strconv"
	"strings"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/model"
)

// amount is a cell's number for the hierarchy's value heuristics (footer
// value check, value search): a cached number, or an amount stored as text in
// the value parser's formats ("1.234,56", "(500)"; locale decides "1.234").
// Dashes, other text and empty cells are no amount. Using the same reading
// as the output keeps text amounts from changing what the tree looks like.
func amount(c excel.Cell, locale string) (float64, bool) {
	if v, ok := c.Number(); ok {
		return v, true
	}
	if c.Kind != excel.KindString {
		return 0, false
	}
	s, ok := model.NormalizeNumber(strings.TrimSpace(c.Value), locale)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}
