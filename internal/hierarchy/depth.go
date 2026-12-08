package hierarchy

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Depth sources (config data.label.depth_from, PLAN §4.2 fallback).
const (
	DepthFromCode   = "code"   // position codes (default)
	DepthFromIndent = "indent" // Excel alignment indent of the label cell
	DepthFromSpaces = "spaces" // leading spaces of the label text
)

// ErrDepth marks sheets whose indentation cannot be mapped to 4 levels.
var ErrDepth = errors.New("label depth")

// labelText is the raw label of a row: the text cell (split mode) or the
// label cell (combined mode).
func labelText(r Row) string {
	if r.Text != "" {
		return r.Text
	}
	return r.Code
}

// leadingSpaces counts leading blanks (space, no-break space; a tab counts 4).
func leadingSpaces(s string) int {
	n := 0
	for _, r := range s {
		switch r {
		case ' ', ' ', ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

// special reports rows that keep their unnumbered handling in depth mode:
// grand total, configured calc totals, "davon" rows and footer texts.
func (b *builder) special(name string) bool {
	f := foldName(name)
	switch {
	case b.opts.GrandTotal != "" && f == foldName(b.opts.GrandTotal), b.calcTotals[f]:
		return true
	case b.opts.Thereof != nil && b.opts.Thereof.MatchString(name), b.opts.Ratio != nil && b.opts.Ratio.MatchString(name):
		return true
	case b.opts.Footer.Position != "header" && (strings.HasPrefix(name, "*") || b.opts.Footer.Regex != nil && b.opts.Footer.Regex.MatchString(name)):
		return true
	}
	return false
}

// prepareDepths assigns levels and positional codes when the depth comes from
// the indentation: the distinct indent (or leading-space) values of all
// position rows, sorted, are the levels 1..4; codes count positions per level
// ("1", "1.1", "1.2", "2", …), so parents, calc-total components and
// lvlN_code work as with numbered sheets. Labels stay plain text.
func (b *builder) prepareDepths(rows []Row) error {
	keys := make([]int, len(rows))
	var distinct []int
	for i, r := range rows {
		name := collapseSpace(labelText(r))
		keys[i] = -1
		if name == "" || b.special(name) {
			continue
		}
		if b.opts.DepthFrom == DepthFromIndent {
			keys[i] = r.Style.Indent
		} else {
			keys[i] = leadingSpaces(labelText(r))
		}
		if !slices.Contains(distinct, keys[i]) {
			distinct = append(distinct, keys[i])
		}
	}
	slices.Sort(distinct)
	if len(distinct) > MaxLevels {
		return fmt.Errorf("%w: %d distinct %s values %v, at most %d levels", ErrDepth, len(distinct), b.opts.DepthFrom, distinct, MaxLevels)
	}
	b.synth = map[int]Code{}
	var counters [MaxLevels + 1]int
	for i, r := range rows {
		if keys[i] < 0 {
			continue
		}
		d := slices.Index(distinct, keys[i]) + 1
		counters[d]++
		for k := d + 1; k <= MaxLevels; k++ {
			counters[k] = 0
		}
		c := Code{} // Raw stays "": the label is the text alone
		for k := 1; k <= d; k++ {
			c.Segments = append(c.Segments, strconv.Itoa(counters[k]))
			c.Kinds = append(c.Kinds, SegNumber)
		}
		b.synth[r.Row] = c
	}
	return nil
}
