package hierarchy

import (
	"strconv"
	"strings"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/model"
)

// Amounts says how the value heuristics read amounts — as values.locale and
// values.dash_as_zero make the output read them.
type Amounts struct {
	Locale     string // "de" (default) / "en": separators of amounts stored as text
	DashAsZero bool   // "-" / "–" are 0 (else no amount, like an empty cell)
}

// of is a cell's number for the hierarchy's value heuristics (footer value
// check, value search): a cached number, or an amount stored as text in the
// value parser's formats ("1.234,56", "(500)"; locale decides "1.234"), or 0
// for a dash with DashAsZero. Other dashes, text and empty cells are no
// amount. Reading exactly as the output does keeps the way amounts are
// stored (number, text, dash) from changing what the tree looks like.
func (a Amounts) of(c excel.Cell) (float64, bool) {
	if v, ok := c.Number(); ok {
		return v, true
	}
	if c.Kind != excel.KindString {
		return 0, false
	}
	if model.IsDash(c.Value) {
		return 0, a.DashAsZero
	}
	s, ok := model.NormalizeNumber(strings.TrimSpace(c.Value), a.Locale)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}
