package hierarchy

import (
	"fmt"
	"math"
	"strings"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// ValueSearchOptions control the value search for calc totals without a
// formula definition (PLAN §4.5 step 3).
type ValueSearchOptions struct {
	Enabled     bool
	MaxSections int     // from-scratch search over at most this many level-1 sections (3^n candidates)
	Tolerance   float64 // absolute, displayed unit
}

// DefaultValueSearchOptions: on, ≤ 10 sections, tolerance 0.5.
func DefaultValueSearchOptions() ValueSearchOptions {
	return ValueSearchOptions{Enabled: true, MaxSections: 10, Tolerance: 0.5}
}

// maxListedCandidates caps the ambiguous candidates named in a warning.
const maxListedCandidates = 3

// searchCalcDefinitions derives definitions for calc totals that have none
// from formulas, by testing candidates against the cached values of all
// entity columns, in sheet order:
//   - running total: previous calc total ± each level-1 section since then;
//   - from scratch: a ±1/0 combination of the level-1 sections so far.
//
// A unique running-total fit wins; otherwise a unique from-scratch fit.
// Several fits are ambiguous (warning, no definition), as are none.
func (t *Tree) searchCalcDefinitions(sh *excel.Sheet, l *layout.Layout, opts ValueSearchOptions, amounts Amounts) {
	var cols []int
	for _, vc := range l.ValueCols {
		if vc.Type == layout.Entity {
			cols = append(cols, vc.Col)
		}
	}
	var (
		sections []*Node // level-1 sections so far
		since    []*Node // level-1 sections since the previous calc total
		prev     *Node   // previous calc total
	)
	for _, n := range t.Nodes {
		switch {
		case n.Depth != 1 || n.Type == Thereof:
			continue
		case n.Type != CalcTotal:
			sections, since = append(sections, n), append(since, n)
			continue
		}
		if n.Calc == nil {
			t.searchOne(sh, n, cols, prev, since, sections, opts, amounts)
		}
		prev, since = n, nil
	}
}

func (t *Tree) searchOne(sh *excel.Sheet, n *Node, cols []int, prev *Node, since, sections []*Node, opts ValueSearchOptions, amounts Amounts) {
	fail := func(reason string) {
		t.warnNode(n, "calc total %q: no definition derivable from formulas or values (%s); add it to calc_total_definitions", n.Label, reason)
	}
	if !opts.Enabled {
		fail("value search off")
		return
	}
	// target values per usable column
	var target []float64
	var usable []int
	for _, c := range cols {
		if v, ok := amounts.of(sh.Cell(n.ValueRow(), c)); ok {
			target, usable = append(target, v), append(usable, c)
		}
	}
	if len(usable) == 0 {
		fail("no values")
		return
	}
	values := map[*Node][]float64{} // precomputed: the search tries up to 3^MaxSections combinations
	value := func(x *Node) []float64 {
		if v, ok := values[x]; ok {
			return v
		}
		out := make([]float64, len(usable))
		for i, c := range usable {
			out[i] = nodeValueAt(sh, x, c, amounts)
		}
		values[x] = out
		return out
	}
	valuesOf := func(comps []*Node) [][]float64 {
		vals := make([][]float64, len(comps))
		for j, x := range comps {
			vals[j] = value(x)
		}
		return vals
	}
	fits := func(vals [][]float64, signs []int, base []float64) bool {
		for i := range target {
			sum := 0.0
			if base != nil {
				sum = base[i]
			}
			for j := range vals {
				sum += float64(signs[j]) * vals[j][i]
			}
			if math.Abs(sum-target[i]) > opts.Tolerance {
				return false
			}
		}
		return true
	}

	// Both searches share one budget of candidates (3^MaxSections, the
	// from-scratch size), so neither can grow beyond it; candidates are
	// generated one by one, never materialised.
	budget := math.Pow(3, float64(opts.MaxSections))
	var found []*CalcDef
	var skipped []string
	if prev != nil { // running total: prev ± each section since then
		if math.Pow(2, float64(len(since))) > budget {
			skipped = append(skipped, fmt.Sprintf("running total over %d sections exceeds the search limit", len(since)))
		} else {
			base, vals := value(prev), valuesOf(since)
			eachCombo(len(since), []int{1, -1}, func(signs []int) {
				if fits(vals, signs, base) {
					found = append(found, searchDef(append([]*Node{prev}, since...), append([]int{1}, signs...)))
				}
			})
		}
	}
	if len(found) == 0 {
		if len(sections) > opts.MaxSections {
			reason := fmt.Sprintf("%d level-1 sections exceed the search limit of %d", len(sections), opts.MaxSections)
			if prev != nil && len(skipped) == 0 {
				reason = "running total does not fit, and " + reason
			}
			fail(strings.Join(append(skipped, reason), "; "))
			return
		}
		vals := valuesOf(sections)
		eachCombo(len(sections), []int{1, -1, 0}, func(signs []int) {
			if fits(vals, signs, nil) {
				if d := searchDef(sections, signs); len(d.Components) > 0 {
					found = append(found, d)
				}
			}
		})
	}
	switch len(found) {
	case 0:
		fail("no combination of the sections fits all entity columns")
	case 1:
		n.Calc = found[0]
	default:
		var names []string
		for i, d := range found {
			if i == maxListedCandidates {
				names = append(names, fmt.Sprintf("… %d more", len(found)-maxListedCandidates))
				break
			}
			names = append(names, d.Formula())
		}
		t.warnNode(n, "calc total %q: value search is ambiguous (%s); add it to calc_total_definitions", n.Label, strings.Join(names, "; "))
	}
}

// searchDef builds a value_search definition from nodes and signs (0 = left out).
func searchDef(nodes []*Node, signs []int) *CalcDef {
	d := &CalcDef{Source: SourceValueSearch}
	for i, x := range nodes {
		if signs[i] == 0 {
			continue
		}
		c := Component{Seq: len(d.Components) + 1, Type: CompSection, Code: x.Code, Sign: signs[i], Node: x}
		if x.Type == CalcTotal {
			c.Type, c.Code = CompCalcTotal, x.Label
		}
		d.Components = append(d.Components, c)
	}
	return d
}

// eachCombo calls fn with every assignment of the given signs to n
// positions, like an odometer: the first position varies slowest, so "all
// signs[0]" comes first. The slice is reused between calls — fn must copy
// what it keeps. Memory stays O(n) for any number of candidates.
func eachCombo(n int, signs []int, fn func([]int)) {
	combo, idx := make([]int, n), make([]int, n)
	for i := range combo {
		combo[i] = signs[0]
	}
	for {
		fn(combo)
		i := n - 1
		for ; i >= 0; i-- {
			if idx[i]++; idx[i] < len(signs) {
				combo[i] = signs[idx[i]]
				break
			}
			idx[i], combo[i] = 0, signs[0]
		}
		if i < 0 {
			return
		}
	}
}

// nodeValueAt is the amount of node x in column col. Empty cells count as 0,
// except for aggregates without values (and virtual nodes), which sum their
// children.
func nodeValueAt(sh *excel.Sheet, x *Node, col int, amounts Amounts) float64 {
	if row := x.ValueRow(); row != 0 {
		c := sh.Cell(row, col)
		if v, ok := amounts.of(c); ok {
			return v
		}
		if x.Type != Aggregate {
			return 0
		}
	}
	sum := 0.0
	for _, ch := range x.Children {
		sum += nodeValueAt(sh, ch, col, amounts)
	}
	return sum
}
