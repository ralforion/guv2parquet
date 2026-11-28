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
func (t *Tree) searchCalcDefinitions(sh *excel.Sheet, l *layout.Layout, opts ValueSearchOptions) {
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
			t.searchOne(sh, n, cols, prev, since, sections, opts)
		}
		prev, since = n, nil
	}
}

func (t *Tree) searchOne(sh *excel.Sheet, n *Node, cols []int, prev *Node, since, sections []*Node, opts ValueSearchOptions) {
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
		if v, ok := sh.Cell(n.ValueRow(), c).Number(); ok {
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
			out[i] = nodeValueAt(sh, x, c)
		}
		values[x] = out
		return out
	}
	fits := func(comps []*Node, signs []int, base []float64) bool {
		vals := make([][]float64, len(comps))
		for j, x := range comps {
			vals[j] = value(x)
		}
		for i := range target {
			sum := 0.0
			if base != nil {
				sum = base[i]
			}
			for j := range comps {
				sum += float64(signs[j]) * vals[j][i]
			}
			if math.Abs(sum-target[i]) > opts.Tolerance {
				return false
			}
		}
		return true
	}

	var found []*CalcDef
	if prev != nil { // running total: prev ± each section since then
		base := value(prev)
		for _, signs := range signCombos(len(since), []int{1, -1}) {
			if fits(since, signs, base) {
				found = append(found, searchDef(append([]*Node{prev}, since...), append([]int{1}, signs...)))
			}
		}
	}
	if len(found) == 0 {
		if len(sections) > opts.MaxSections {
			fail(fmt.Sprintf("running total does not fit, and %d level-1 sections exceed the search limit of %d", len(sections), opts.MaxSections))
			return
		}
		for _, signs := range signCombos(len(sections), []int{1, -1, 0}) {
			if fits(sections, signs, nil) {
				if d := searchDef(sections, signs); len(d.Components) > 0 {
					found = append(found, d)
				}
			}
		}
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

// signCombos lists all assignments of the given signs to n positions; the
// first sign varies slowest, so "all +1" comes first.
func signCombos(n int, signs []int) [][]int {
	combos := [][]int{{}}
	for range n {
		var next [][]int
		for _, c := range combos {
			for _, s := range signs {
				next = append(next, append(append([]int{}, c...), s))
			}
		}
		combos = next
	}
	return combos
}

// nodeValueAt is the cached number of node x in column col. Empty cells count
// as 0, except for aggregates without values (and virtual nodes), which sum
// their children.
func nodeValueAt(sh *excel.Sheet, x *Node, col int) float64 {
	if row := x.ValueRow(); row != 0 {
		c := sh.Cell(row, col)
		if v, ok := c.Number(); ok {
			return v
		}
		if x.Type != Aggregate {
			return 0
		}
	}
	sum := 0.0
	for _, ch := range x.Children {
		sum += nodeValueAt(sh, ch, col)
	}
	return sum
}
