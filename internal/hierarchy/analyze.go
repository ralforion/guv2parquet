package hierarchy

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// FormulaClass is what a row's formula says about the row (PLAN §2.3, §4.5).
type FormulaClass string

const (
	ClassNone      FormulaClass = ""           // no formula (constant or empty)
	ClassAggregate FormulaClass = "aggregate"  // sums the node's own descendants
	ClassCalcTotal FormulaClass = "calc_total" // combines other level-1 rows
	ClassOther     FormulaClass = "other"      // anything else
)

// CellFormula is the analysed formula of one entity-column cell of a node.
type CellFormula struct {
	Ref     string // "C18"
	Col     int
	Text    string // formula without "="
	Class   FormulaClass
	Terms   []Term  // parsed references with signs; nil if unsupported
	Nodes   []*Node // the node of each term (nil for rows without a node, e.g. empty range rows)
	Problem string  // why the formula is ClassOther
}

// analyzeFormulas classifies every node by the formulas in its entity
// columns (never consolidation, sum or corporate_group columns — the "Gesamt"
// column's horizontal SUM says nothing about the row) and turns numbered
// level-1 leaves whose formulas combine other level-1 rows into calc totals.
func (t *Tree) analyzeFormulas(sh *excel.Sheet, l *layout.Layout) {
	byRow := map[int]*Node{}
	for _, n := range t.Nodes {
		if !n.Virtual {
			byRow[n.Row] = n
		}
		if n.FooterRow != 0 {
			byRow[n.FooterRow] = n // formulas referencing a footer mean its section
		}
	}
	hidden := map[int]bool{}
	for _, r := range t.SkippedRows {
		hidden[r] = true
	}
	for _, n := range t.Nodes {
		row := n.ValueRow()
		if row == 0 || n.Type == Ratio {
			continue // a ratio row divides ("IF(x=0,0,y/x)"): never a sum, nothing to classify
		}
		for _, vc := range l.ValueCols {
			if vc.Type != layout.Entity {
				continue
			}
			c := sh.Cell(row, vc.Col)
			if !c.IsFormula() {
				continue
			}
			n.Formulas = append(n.Formulas, classify(sh, n, c, byRow, hidden))
		}
		t.applyFormulaClass(n)
	}
}

// classify analyses one formula cell of node n.
func classify(sh *excel.Sheet, n *Node, c excel.Cell, byRow map[int]*Node, hidden map[int]bool) CellFormula {
	cf := CellFormula{Ref: c.Ref, Col: c.Col, Text: c.Formula, Class: ClassOther}
	terms, err := ParseFormula(c.Formula)
	if err != nil {
		cf.Problem = err.Error()
		return cf
	}
	cf.Terms = terms
	allDescendants, allLevel1 := true, true
	for _, term := range terms {
		ref := byRow[term.Row]
		cf.Nodes = append(cf.Nodes, ref)
		switch {
		case term.Col != c.Col:
			cf.Problem = fmt.Sprintf("references another column (%s)", cellName(term.Row, term.Col))
			return cf
		case ref == n:
			cf.Problem = "references its own row"
			return cf
		case ref == nil && hidden[term.Row]:
			cf.Problem = fmt.Sprintf("references hidden row %d, which skip_hidden leaves out", term.Row)
			return cf
		case ref == nil && term.FromRange && isBlank(sh.Cell(term.Row, term.Col)):
			continue // empty row inside a SUM range
		case ref == nil && term.FromRange: // an amount the definition would silently leave out
			rc := sh.Cell(term.Row, term.Col)
			cf.Problem = fmt.Sprintf("its range includes %s = %s in row %d, which is no position row", rc.Ref, cellText(rc), term.Row)
			return cf
		case ref == nil:
			cf.Problem = fmt.Sprintf("references row %d, which is no position", term.Row)
			return cf
		case ref.Attached():
			cf.Problem = fmt.Sprintf("references %s row %d (%q)", ref.Type, ref.Row, ref.Label)
			return cf
		}
		if !isDescendant(ref, n) {
			allDescendants = false
		}
		if ref.Depth != 1 {
			allLevel1 = false
		}
	}
	switch {
	case len(slices.DeleteFunc(slices.Clone(cf.Nodes), func(x *Node) bool { return x == nil })) == 0:
		cf.Problem = "references no position rows"
	case allDescendants:
		cf.Class = ClassAggregate
	case allLevel1 && n.Depth == 1:
		cf.Class = ClassCalcTotal
	case allLevel1:
		cf.Problem = fmt.Sprintf("combines level-1 rows but sits at level %d", n.Depth)
	default:
		cf.Problem = "mixes rows inside and outside its own section"
	}
	return cf
}

// isBlank: a cell that adds nothing to a SUM — no value and no formula.
func isBlank(c excel.Cell) bool {
	return !c.IsFormula() && strings.TrimSpace(c.Value) == ""
}

func cellText(c excel.Cell) string {
	if c.IsFormula() && c.Value == "" {
		return "=" + c.Formula
	}
	return c.Value
}

func isDescendant(x, ancestor *Node) bool {
	for p := x.Parent; p != nil; p = p.Parent {
		if p == ancestor {
			return true
		}
	}
	return false
}

// applyFormulaClass sets n.FormulaClass from the per-column classes (most
// frequent wins, ties in column order) and adjusts the node type.
func (t *Tree) applyFormulaClass(n *Node) {
	if len(n.Formulas) == 0 {
		return
	}
	count := map[FormulaClass]int{}
	var order []FormulaClass
	for _, f := range n.Formulas {
		if count[f.Class] == 0 {
			order = append(order, f.Class)
		}
		count[f.Class]++
	}
	sort.SliceStable(order, func(i, j int) bool { return count[order[i]] > count[order[j]] })
	n.FormulaClass = order[0]
	if len(order) > 1 {
		var parts []string
		for _, f := range n.Formulas {
			parts = append(parts, fmt.Sprintf("%s: %s", f.Ref, classLabel(f.Class)))
		}
		t.warnNode(n, "entity columns disagree on the row's formula (%s); using %s", strings.Join(parts, ", "), classLabel(n.FormulaClass))
	}
	rep := n.representative()
	switch n.FormulaClass {
	case ClassAggregate:
		if missing := missingChildren(n, rep); len(missing) > 0 {
			t.warnNode(n, "formula %s (%s) leaves out child rows %s", rep.Ref, rep.Text, strings.Join(missing, ", "))
		}
	case ClassCalcTotal:
		if n.Type == Leaf || n.Type == CalcTotal {
			n.Type = CalcTotal
		} else {
			t.warnNode(n, "formula %s (%s) combines level-1 rows, but the row has children; kept as %s", rep.Ref, rep.Text, n.Type)
		}
	case ClassOther:
		t.warnNode(n, "formula %s (%s) is not a plain sum of position rows: %s", rep.Ref, rep.Text, rep.Problem)
	}
}

// representative is the first formula with the row's winning class.
func (n *Node) representative() CellFormula {
	for _, f := range n.Formulas {
		if f.Class == n.FormulaClass {
			return f
		}
	}
	return CellFormula{}
}

// missingChildren lists the codes of direct children whose subtree the
// formula does not reference at all.
func missingChildren(n *Node, f CellFormula) []string {
	var missing []string
	for _, ch := range n.Children {
		covered := false
		for _, ref := range f.Nodes {
			if ref == ch || (ref != nil && isDescendant(ref, ch)) {
				covered = true
				break
			}
		}
		if !covered {
			missing = append(missing, ch.Code)
		}
	}
	return missing
}

func (t *Tree) warnNode(n *Node, format string, args ...any) {
	t.Warnings = append(t.Warnings, Warning{Row: n.Row, Ref: n.Ref, Message: fmt.Sprintf(format, args...)})
}

func classLabel(c FormulaClass) string {
	if c == ClassNone {
		return "none"
	}
	return string(c)
}

func cellName(row, col int) string { return excel.ColumnName(col) + fmt.Sprint(row) }
