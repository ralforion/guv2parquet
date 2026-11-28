package hierarchy

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// MaxLevels is the deepest hierarchy level (lvl1..lvl4).
const MaxLevels = 4

// NodeType is the role of a node (PLAN §2.2 node_type).
type NodeType string

const (
	Leaf       NodeType = "leaf"
	Aggregate  NodeType = "aggregate"
	CalcTotal  NodeType = "calc_total"
	GrandTotal NodeType = "grand_total"
	Thereof    NodeType = "thereof" // "davon" row, record_type = thereof (PLAN §9.9)
)

// DefaultThereofPattern matches informational "davon"/"nachrichtlich" rows
// (config key hierarchy.skip_rows_regex).
const DefaultThereofPattern = `(?i)^\s*(davon|nachrichtlich)`

// UnnumberedPolicy says what happens to an unnumbered row that matches neither
// the calc-total list nor the grand-total name (PLAN §4.2 step 5).
type UnnumberedPolicy string

const (
	AttachCalcTotal UnnumberedPolicy = "calc_total" // calc_total node at depth 1 + warning
	WarnSkip        UnnumberedPolicy = "skip"       // drop the row + warning
	Fail            UnnumberedPolicy = "error"      // build error
)

// Options control tree building. The zero value is not useful; start from
// DefaultOptions.
type Options struct {
	CalcTotals []string // names of unnumbered calculated totals
	GrandTotal string   // name of the unnumbered grand total row ("" = none)
	Unnumbered UnnumberedPolicy
	Thereof    *regexp.Regexp // unnumbered rows whose text matches become thereof nodes; nil = off
}

// DefaultOptions returns the defaults of PLAN §4.1.
func DefaultOptions() Options {
	return Options{
		CalcTotals: []string{"Rohergebnis", "EBITDA", "EBIT", "EBT", "Jahresüberschuss"},
		GrandTotal: "Jahresergebnis",
		Unnumbered: AttachCalcTotal,
		Thereof:    regexp.MustCompile(DefaultThereofPattern),
	}
}

// Node is one position. Rows are 1-based Excel rows.
type Node struct {
	Code     string // normalised code ("2.1"); "" for unnumbered nodes
	RawCode  string // code as written ("2.1", "1."); "" for unnumbered/virtual
	Name     string // position text
	Label    string // full label for lvlN: raw code + " " + name, or the name alone
	Depth    int    // 1..4; 0 for the grand total
	Type     NodeType
	Row      int     // source row; for virtual nodes the row of their first child
	Ref      string  // label cell reference ("A5"); "" for virtual nodes
	Virtual  bool    // created for a parent gap
	Kind     SegKind // numbering scheme of the node's own (last) code segment, resolved; 0 if unnumbered
	Parent   *Node
	Children []*Node // hierarchy children (never thereof nodes)
	Thereof  []*Node // "davon" rows of this position, in sheet order

	Formulas     []CellFormula // analysed formulas of the entity columns (Build only)
	FormulaClass FormulaClass  // consensus of Formulas
	Calc         *CalcDef      // definition of a calc total; nil if not derivable

	ownKind SegKind // context-free kind of the last segment (may be SegAmbiguous)
}

// Path returns the nodes from level 1 down to n. The grand total has an empty path.
func (n *Node) Path() []*Node {
	var p []*Node
	for x := n; x != nil && x.Depth > 0; x = x.Parent {
		p = append([]*Node{x}, p...)
	}
	return p
}

// Warning is a non-fatal finding, reported by validation later.
type Warning struct {
	Row     int
	Ref     string
	Message string
}

func (w Warning) String() string {
	if w.Ref == "" {
		return fmt.Sprintf("row %d: %s", w.Row, w.Message)
	}
	return fmt.Sprintf("%s: %s", w.Ref, w.Message)
}

// Tree is the parsed hierarchy.
type Tree struct {
	Nodes    []*Node // all nodes incl. thereof nodes in sheet order; virtual parents precede their first child
	Warnings []Warning
}

// Find returns the node with the normalised code, or nil.
func (t *Tree) Find(code string) *Node {
	for _, n := range t.Nodes {
		if n.Code == code && code != "" {
			return n
		}
	}
	return nil
}

// Row is one labelled data row handed to the builder.
type Row struct {
	Row  int
	Ref  string // reference of the label (code) cell
	Code string // code cell (split mode) or the whole label (combined mode)
	Text string // text cell (split mode); "" in combined mode
}

// Build reads the labelled data rows of sh as described by l, builds the tree,
// classifies the rows by their entity-column formulas and derives the
// calc-total definitions.
func Build(sh *excel.Sheet, l *layout.Layout, opts Options) (*Tree, error) {
	var rows []Row
	for r := l.FirstDataRow; r >= 1 && r <= l.LastDataRow; r++ {
		codeCell := sh.Cell(r, l.CodeCol)
		row := Row{Row: r, Ref: codeCell.Ref, Code: codeCell.Value}
		if l.LabelMode == layout.Split && l.TextCol != l.CodeCol {
			row.Text = sh.Cell(r, l.TextCol).Value
		}
		if strings.TrimSpace(row.Code) == "" && strings.TrimSpace(row.Text) == "" {
			continue
		}
		rows = append(rows, row)
	}
	t, err := BuildRows(rows, opts)
	if err != nil {
		return nil, err
	}
	t.analyzeFormulas(sh, l)
	t.deriveCalcDefinitions()
	return t, nil
}

// Build errors.
var (
	ErrDuplicate     = errors.New("duplicate position")
	ErrTooDeep       = errors.New("too many hierarchy levels")
	ErrUnnumbered    = errors.New("unnumbered row")
	ErrNoRows        = errors.New("no labelled data rows")
	ErrTwoGrandTotal = errors.New("more than one grand total")
)

// BuildRows builds the tree from labelled rows in sheet order (PLAN §4.2).
// All errors are collected and returned joined.
func BuildRows(rows []Row, opts Options) (*Tree, error) {
	b := builder{
		t:          &Tree{},
		opts:       opts,
		byCode:     map[string]*Node{},
		byLabel:    map[string]*Node{},
		calcTotals: map[string]bool{},
		thereofs:   map[*Node]map[string]*Node{},
	}
	for _, name := range opts.CalcTotals {
		b.calcTotals[foldName(name)] = true
	}
	if len(rows) == 0 {
		return nil, ErrNoRows
	}
	for _, r := range rows {
		b.add(r)
	}
	for _, n := range b.t.Nodes {
		if n.Type == "" {
			n.Type = Leaf
			if len(n.Children) > 0 {
				n.Type = Aggregate
			}
		}
	}
	b.resolveKinds()
	if err := errors.Join(b.errs...); err != nil {
		return nil, err
	}
	return b.t, nil
}

type builder struct {
	t          *Tree
	opts       Options
	stack      [MaxLevels + 1]*Node // stack[d] = last node seen at depth d
	byCode     map[string]*Node
	byLabel    map[string]*Node // unnumbered nodes by folded label
	calcTotals map[string]bool
	grand      *Node
	last       *Node                      // last position row (not thereof): owner of following "davon" rows
	thereofs   map[*Node]map[string]*Node // owner → folded label → thereof node
	errs       []error
}

func (b *builder) warn(r Row, format string, args ...any) {
	b.t.Warnings = append(b.t.Warnings, Warning{Row: r.Row, Ref: r.Ref, Message: fmt.Sprintf(format, args...)})
}

func (b *builder) fail(err error, r Row, format string, args ...any) {
	b.errs = append(b.errs, fmt.Errorf("%s: %w: %s", r.Ref, err, fmt.Sprintf(format, args...)))
}

func (b *builder) add(r Row) {
	code, text, numbered := b.parse(r)
	if !numbered && b.opts.Thereof != nil && b.opts.Thereof.MatchString(text) {
		b.addThereof(r, text)
		return
	}
	if !numbered {
		b.addUnnumbered(r, text)
		return
	}
	if code.Depth() > MaxLevels {
		b.fail(ErrTooDeep, r, "code %s has %d levels, max %d", code.Raw, code.Depth(), MaxLevels)
		return
	}
	key := code.String()
	if prev, ok := b.byCode[key]; ok {
		b.fail(ErrDuplicate, r, "code %s already used in %s", key, prev.Ref)
		return
	}
	n := &Node{
		Code: key, RawCode: code.Raw, Name: text, Label: label(code.Raw, text),
		Depth: code.Depth(), Row: r.Row, Ref: r.Ref, ownKind: code.Kinds[len(code.Kinds)-1],
	}
	if n.Depth > 1 {
		parent := b.parentFor(r, code)
		n.Parent = parent
		parent.Children = append(parent.Children, n)
	}
	b.push(n)
	b.last = n
}

// addThereof attaches a "davon" row to the position row above it, one level
// deeper. It does not open a section: the next position continues normally.
func (b *builder) addThereof(r Row, name string) {
	owner := b.last
	switch {
	case owner == nil:
		b.warn(r, "thereof row %q has no position above it; skipped", name)
		return
	case owner.Type == GrandTotal:
		b.warn(r, "thereof row %q below the grand total cannot get its own level; skipped", name)
		return
	case owner.Depth >= MaxLevels:
		b.warn(r, "thereof row %q below level-%d position %s cannot get its own level; skipped", name, MaxLevels, owner.Code)
		return
	}
	folded := foldName(name)
	if prev, ok := b.thereofs[owner][folded]; ok {
		b.fail(ErrDuplicate, r, "thereof row %q of %s already used in %s", name, owner.Label, prev.Ref)
		return
	}
	n := &Node{Name: name, Label: name, Depth: owner.Depth + 1, Type: Thereof, Row: r.Row, Ref: r.Ref, Parent: owner}
	owner.Thereof = append(owner.Thereof, n)
	if b.thereofs[owner] == nil {
		b.thereofs[owner] = map[string]*Node{}
	}
	b.thereofs[owner][folded] = n
	b.t.Nodes = append(b.t.Nodes, n)
}

// parse extracts code and text: split mode has them in two cells, combined
// mode in one ("2.1 Text"). A split-mode code cell holding text is treated as
// an unnumbered label.
func (b *builder) parse(r Row) (Code, string, bool) {
	text := collapseSpace(r.Text)
	if c, ok := ParseCode(r.Code); ok {
		return c, text, true
	}
	c, label, ok := SplitLabel(r.Code)
	if text == "" {
		text = label
	} else if label != "" && !ok {
		text = label + " " + text
	}
	return c, text, ok
}

// parentFor returns the parent of a depth ≥ 2 code: the open node on the stack,
// an earlier node with that code (section re-opened → warning), or a virtual
// parent created for the gap (warning).
func (b *builder) parentFor(r Row, code Code) *Node {
	pc := code.ParentCode()
	if open := b.stack[code.Depth()-1]; open != nil && open.Code == pc {
		return open
	}
	if p, ok := b.byCode[pc]; ok {
		b.warn(r, "position %s appears after its parent %s (%s) was closed; attached to it", code, pc, p.Ref)
		return p
	}
	pcode := code.Parent() // not re-parsed: "B" of "B.ii.1" alone is no valid code
	v := &Node{Code: pc, Label: pc, Depth: pcode.Depth(), Row: r.Row, Virtual: true, ownKind: pcode.Kinds[len(pcode.Kinds)-1]}
	if v.Depth > 1 { // resolve the grandparent first: nodes and warnings top-down
		gp := b.parentFor(r, pcode)
		v.Parent = gp
		gp.Children = append(gp.Children, v)
	}
	b.warn(r, "parent gap: position %s has no parent row %s; virtual parent created", code, pc)
	b.push(v)
	return v
}

// push records n, makes it the open node at its depth and closes deeper levels.
func (b *builder) push(n *Node) {
	b.t.Nodes = append(b.t.Nodes, n)
	if n.Code != "" {
		b.byCode[n.Code] = n
	}
	b.stack[n.Depth] = n
	for d := n.Depth + 1; d <= MaxLevels; d++ {
		b.stack[d] = nil
	}
}

func (b *builder) addUnnumbered(r Row, name string) {
	folded := foldName(name)
	switch {
	case b.opts.GrandTotal != "" && folded == foldName(b.opts.GrandTotal):
		if b.grand != nil {
			b.fail(ErrTwoGrandTotal, r, "%q already in %s", name, b.grand.Ref)
			return
		}
		b.grand = &Node{Name: name, Label: name, Depth: 0, Type: GrandTotal, Row: r.Row, Ref: r.Ref}
		b.t.Nodes = append(b.t.Nodes, b.grand)
		b.stack = [MaxLevels + 1]*Node{}
		b.last = b.grand
		return
	case b.calcTotals[folded]:
	default:
		switch b.opts.Unnumbered {
		case WarnSkip:
			b.warn(r, "unnumbered row %q skipped", name)
			return
		case Fail:
			b.fail(ErrUnnumbered, r, "%q is neither numbered nor a configured calc total", name)
			return
		default:
			b.warn(r, "unnumbered row %q not in the calc-total list; treated as calc_total", name)
		}
	}
	if prev, ok := b.byLabel[folded]; ok {
		b.fail(ErrDuplicate, r, "%q already used in %s", name, prev.Ref)
		return
	}
	n := &Node{Name: name, Label: name, Depth: 1, Type: CalcTotal, Row: r.Row, Ref: r.Ref}
	b.byLabel[folded] = n
	b.push(n)
	b.last = n
}

// resolveKinds resolves the segment kinds per sibling group: all numbered
// level-1 nodes, and the children of each node.
func (b *builder) resolveKinds() {
	groups := [][]*Node{nil}
	for _, n := range b.t.Nodes {
		if n.Depth == 1 && n.Code != "" {
			groups[0] = append(groups[0], n)
		}
		if len(n.Children) > 0 {
			groups = append(groups, n.Children)
		}
	}
	for _, g := range groups {
		for _, n := range resolveKinds(g) {
			b.t.Warnings = append(b.t.Warnings, Warning{Row: n.Row, Ref: n.Ref, Message: fmt.Sprintf(
				"code %s: %q may be a letter or a Roman numeral; read as letter (set code_regex in the config if wrong)",
				n.Code, lastSegment(n.Code))})
		}
	}
}

func label(rawCode, text string) string {
	if text == "" {
		return rawCode
	}
	return rawCode + " " + text
}
