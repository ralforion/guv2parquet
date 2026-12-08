package hierarchy

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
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
	Ratio      NodeType = "ratio"   // percentage row ("in %"), record_type = ratio: no amount, never summed
)

// DefaultThereofPattern matches informational "davon"/"nachrichtlich" rows
// (config key hierarchy.skip_rows_regex).
const DefaultThereofPattern = `(?i)^\s*(davon|nachrichtlich)`

// DefaultRatioPattern matches percentage rows below a position ("in %",
// "in % vom Umsatz"; config key hierarchy.ratio_rows_regex).
const DefaultRatioPattern = `(?i)^\s*in\s*%`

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
	CalcTotals  []string // names of unnumbered calculated totals
	GrandTotal  string   // name of the unnumbered grand total row ("" = none)
	Unnumbered  UnnumberedPolicy
	Thereof     *regexp.Regexp     // unnumbered rows whose text matches become thereof nodes; nil = off
	Ratio       *regexp.Regexp     // unnumbered rows whose text matches become ratio nodes; nil = off
	Codes       *CodePattern       // custom code parser (config code_regex); nil = built-in (PLAN §9.1)
	SkipHidden  bool               // hidden data rows are left out (config data.skip_hidden, PLAN §4.4)
	DepthFrom   string             // "" / "code" (default), "indent" or "spaces" (config data.label.depth_from)
	Signs       []SignOverride     // sign overrides (config hierarchy.signs)
	Footer      FooterOptions      // totals at the end of a section (PLAN §4.3)
	Amounts     Amounts            // how the value heuristics read amounts (values.locale, values.dash_as_zero)
	ValueSearch ValueSearchOptions // calc-total definitions from values (PLAN §4.5 step 3)
	// CalcDefinitions are configured calc-total definitions (config
	// hierarchy.calc_total_definitions); they win over formulas and value search.
	CalcDefinitions []ConfigDefinition
}

// ConfigDefinition defines a calc total from the config: Name is the row's
// name, label or code; components reference level-1 rows by code or name.
type ConfigDefinition struct {
	Name       string
	Components []ConfigComponent
}

// ConfigComponent is one signed reference of a ConfigDefinition.
type ConfigComponent struct {
	Sign int // +1 / -1
	Ref  string
}

// DefaultOptions returns the defaults of PLAN §4.1.
func DefaultOptions() Options {
	return Options{
		CalcTotals:  []string{"Rohergebnis", "EBITDA", "EBIT", "EBT", "Jahresüberschuss"},
		GrandTotal:  "Jahresergebnis",
		Unnumbered:  AttachCalcTotal,
		Thereof:     regexp.MustCompile(DefaultThereofPattern),
		Ratio:       regexp.MustCompile(DefaultRatioPattern),
		Footer:      DefaultFooterOptions(),
		ValueSearch: DefaultValueSearchOptions(),
		Amounts:     Amounts{Locale: "de"},
	}
}

// Node is one position. Rows are 1-based Excel rows.
type Node struct {
	Code    string // normalised code ("2.1"); "" for unnumbered nodes
	RawCode string // code as written ("2.1", "1."); "" for unnumbered/virtual
	Name    string // position text
	Label   string // full label for lvlN: raw code + " " + name, or the name alone
	Depth   int    // 1..4; 0 for the grand total
	Type    NodeType
	Row     int    // source row; for virtual nodes the row of their first child
	SortRow int    // row for sort_order: Row, or the footer row with section_totals.sort_order: footer
	Sign    int    // output sign of the values: -1 via hierarchy.signs, else +1 (0 = +1 before Build)
	Ref     string // label cell reference ("A5"); "" for virtual nodes
	Virtual bool   // created for a parent gap
	// Statement is the block of the sheet the node belongs to (config
	// statements, set by Tree.Append); "" without statements.
	Statement string
	Kind      SegKind // numbering scheme of the node's own (last) code segment, resolved; 0 if unnumbered
	Parent    *Node
	Children  []*Node // hierarchy children (never thereof nodes)
	Thereof   []*Node // "davon" and ratio rows of this position, in sheet order

	Formulas     []CellFormula // analysed formulas of the entity columns (Build only)
	FormulaClass FormulaClass  // consensus of Formulas
	Calc         *CalcDef      // definition of a calc total; nil if not derivable

	TotalPosition TotalPosition // aggregates: where the values come from; "" otherwise
	FooterRow     int           // footer row closing this section (§4.3); 0 if none
	FooterRef     string        // label cell of the footer row

	ownKind SegKind // context-free kind of the last segment (may be SegAmbiguous)
	// pending: a parent created for its children whose own numbered row
	// follows them (a total below its section); no parent gap.
	pending bool
}

// Attached reports a row that belongs to the position above it without being
// part of the hierarchy: a thereof or ratio row. It is never a child, a
// section or a calc-total component.
func (n *Node) Attached() bool { return n.Type == Thereof || n.Type == Ratio }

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
	Nodes       []*Node // all nodes incl. thereof nodes in sheet order; virtual parents precede their first child
	Warnings    []Warning
	Decisions   []Decision // how each unnumbered row was handled (for inspect)
	SkippedRows []int      // hidden data rows left out because of Options.SkipHidden
}

// Append adds the tree of one statement (a block of the sheet with its own
// numbering) to t: its nodes, tagged with the statement name, its warnings,
// decisions and skipped rows. Codes and definitions were resolved within the
// statement.
func (t *Tree) Append(s *Tree, statement string) {
	for _, n := range s.Nodes {
		n.Statement = statement
	}
	t.Nodes = append(t.Nodes, s.Nodes...)
	t.Warnings = append(t.Warnings, s.Warnings...)
	t.Decisions = append(t.Decisions, s.Decisions...)
	t.SkippedRows = append(t.SkippedRows, s.SkippedRows...)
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

	Style  excel.Style // style of the label (text) cell: footer signal
	Values []ValueCell // the row's value-column cells; nil = no value information
}

// ValueCell is one value-column cell of a row.
type ValueCell struct {
	Col    int
	Entity bool // entity column: used for formula evidence and the value check
	Cell   excel.Cell
}

// Build reads the labelled data rows of sh as described by l, builds the tree,
// classifies the rows by their entity-column formulas and derives the
// calc-total definitions (from formulas, else by value search).
func Build(sh *excel.Sheet, l *layout.Layout, opts Options) (*Tree, error) {
	var rows []Row
	var skipped []int
	for r := l.FirstDataRow; r >= 1 && r <= l.LastDataRow; r++ {
		if opts.SkipHidden && sh.RowHidden(r) {
			skipped = append(skipped, r)
			continue
		}
		codeCell := sh.Cell(r, l.CodeCol)
		row := Row{Row: r, Ref: codeCell.Ref, Code: codeCell.Value, Style: codeCell.Style}
		if l.LabelMode == layout.Split && l.TextCol != l.CodeCol {
			textCell := sh.Cell(r, l.TextCol)
			row.Text, row.Style = textCell.Value, textCell.Style
		}
		if strings.TrimSpace(row.Code) == "" && strings.TrimSpace(row.Text) == "" {
			continue
		}
		row.Values = make([]ValueCell, 0, len(l.ValueCols))
		for _, vc := range l.ValueCols {
			row.Values = append(row.Values, ValueCell{Col: vc.Col, Entity: vc.Type == layout.Entity, Cell: sh.Cell(r, vc.Col)})
		}
		rows = append(rows, row)
	}
	t, err := buildRows(rows, opts, sh)
	if err != nil {
		return nil, err
	}
	t.SkippedRows = skipped
	t.analyzeFormulas(sh, l)
	if err := t.applyConfigDefinitions(opts.CalcDefinitions); err != nil {
		return nil, err
	}
	t.deriveCalcDefinitions()
	t.searchCalcDefinitions(sh, l, opts.ValueSearch, opts.Amounts)
	if err := t.applySigns(opts.Signs); err != nil {
		return nil, err
	}
	return t, nil
}

// Build errors.
var (
	ErrDuplicate      = errors.New("duplicate position")
	ErrTooDeep        = errors.New("too many hierarchy levels")
	ErrUnnumbered     = errors.New("unnumbered row")
	ErrNoRows         = errors.New("no labelled data rows")
	ErrTwoGrandTotal  = errors.New("more than one grand total")
	ErrFooterConflict = errors.New("caption and footer both have values")
)

// BuildRows builds the tree from labelled rows in sheet order (PLAN §4.2).
// All errors are collected and returned joined.
func BuildRows(rows []Row, opts Options) (*Tree, error) { return buildRows(rows, opts, nil) }

// buildRows is BuildRows with the sheet (nil without one): formula ranges
// of footer candidates are checked for amounts in rows that are no input row.
func buildRows(rows []Row, opts Options, sh *excel.Sheet) (*Tree, error) {
	b := builder{
		t:          &Tree{},
		opts:       opts,
		sheet:      sh,
		byCode:     map[string]*Node{},
		byLabel:    map[string]*Node{},
		calcTotals: map[string]bool{},
		thereofs:   map[*Node]map[string]*Node{},
		byRow:      map[int]*Node{},
		rowByNum:   map[int]Row{},
		codeIdx:    map[string][]int{},
	}
	for _, name := range opts.CalcTotals {
		b.calcTotals[foldName(name)] = true
	}
	for _, d := range opts.CalcDefinitions { // a configured definition names a calc total, too
		b.calcTotals[foldName(d.Name)] = true
	}
	if len(rows) == 0 {
		return nil, ErrNoRows
	}
	if opts.DepthFrom == DepthFromIndent || opts.DepthFrom == DepthFromSpaces {
		if err := b.prepareDepths(rows); err != nil {
			return nil, err
		}
	}
	b.depths = make([]int, len(rows))
	for i, r := range rows {
		b.rowByNum[r.Row] = r
		if c, _, ok := b.parse(r); ok {
			b.depths[i] = c.Depth()
			b.codeIdx[c.String()] = append(b.codeIdx[c.String()], i)
		}
	}
	for i, r := range rows {
		b.add(i, r)
	}
	for _, n := range b.t.Nodes {
		if n.Type == "" {
			n.Type = Leaf
			if len(n.Children) > 0 {
				n.Type = Aggregate
			}
		}
	}
	b.finishTotals()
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
	byRow      map[int]*Node              // node row or footer row → node
	rowByNum   map[int]Row                // input rows by row number
	depths     []int                      // code depth per input row; 0 = unnumbered
	synth      map[int]Code               // depth mode: positional code per row; nil = codes from the sheet
	codeIdx    map[string][]int           // normalised code → indexes of the input rows with it
	sheet      *excel.Sheet               // nil = rows only (BuildRows)
	errs       []error
}

func (b *builder) warn(r Row, format string, args ...any) {
	b.t.Warnings = append(b.t.Warnings, Warning{Row: r.Row, Ref: r.Ref, Message: fmt.Sprintf(format, args...)})
}

func (b *builder) fail(err error, r Row, format string, args ...any) {
	b.errs = append(b.errs, fmt.Errorf("%s: %w: %s", r.Ref, err, fmt.Sprintf(format, args...)))
}

func (b *builder) add(idx int, r Row) {
	code, text, numbered := b.parse(r)
	if !numbered {
		switch {
		case b.opts.Ratio != nil && b.opts.Ratio.MatchString(text):
			b.addAttached(r, text, Ratio)
		case b.opts.Thereof != nil && b.opts.Thereof.MatchString(text):
			b.addAttached(r, text, Thereof)
		default:
			b.addUnnumbered(idx, r, text)
		}
		return
	}
	if code.Depth() > MaxLevels {
		b.fail(ErrTooDeep, r, "code %s has %d levels, max %d", code.Raw, code.Depth(), MaxLevels)
		return
	}
	key := code.String()
	if prev, ok := b.byCode[key]; ok {
		switch {
		case prev.pending:
			b.closeTotal(r, prev, code, text)
		case prev.Virtual:
			b.fail(ErrDuplicate, r, "code %s already used by the parent created for row %d", key, prev.Row)
		default:
			b.fail(ErrDuplicate, r, "code %s already used in %s", key, prev.Ref)
		}
		return
	}
	n := &Node{
		Code: key, RawCode: code.Raw, Name: text, Label: label(code.Raw, text),
		Depth: code.Depth(), Row: r.Row, Ref: r.Ref, ownKind: code.Kinds[len(code.Kinds)-1],
	}
	if n.Depth > 1 {
		parent := b.parentFor(idx, r, code)
		n.Parent = parent
		parent.Children = append(parent.Children, n)
	}
	if b.synth != nil && b.siblingNamed(n) != nil {
		// without codes, the label is the key: two siblings with one text would collide
		b.fail(ErrDuplicate, r, "%q appears twice below the same parent (%s)", n.Name, b.siblingNamed(n).Ref)
		return
	}
	b.push(n)
	b.last = n
}

// siblingNamed returns an earlier sibling (same parent / level 1) of n with
// the same name.
func (b *builder) siblingNamed(n *Node) *Node {
	var sibs []*Node
	if n.Parent != nil {
		sibs = n.Parent.Children[:len(n.Parent.Children)-1]
	} else {
		for _, x := range b.t.Nodes {
			if x.Depth == 1 && x.Code != "" {
				sibs = append(sibs, x)
			}
		}
	}
	for _, s := range sibs {
		if foldName(s.Name) == foldName(n.Name) {
			return s
		}
	}
	return nil
}

// closeTotal makes the numbered row r the total of section x, which was
// created when its children came first (a total below its section, as in a
// consolidation "Spaltenreport"): x takes the row's label and its values
// (total_position = footer, sort_order at the row), and the section is closed.
func (b *builder) closeTotal(r Row, x *Node, code Code, text string) {
	if b.stack[x.Depth] != x {
		b.warn(r, "total row of %s follows positions outside its section; attached to it", x.Code)
	}
	x.pending, x.Virtual = false, false
	x.RawCode, x.Name, x.Label, x.Ref, x.Row = code.Raw, text, label(code.Raw, text), r.Ref, r.Row
	x.FooterRow, x.FooterRef, x.TotalPosition = r.Row, r.Ref, TotalFooter
	b.byRow[r.Row] = x
	for d := x.Depth + 1; d <= MaxLevels; d++ {
		b.stack[d] = nil
	}
	if b.stack[x.Depth] == x {
		b.stack[x.Depth] = nil // a later child of x is reported (appears after its parent was closed)
	}
	b.last = x
}

// addAttached attaches a "davon" (thereof) or percentage (ratio) row to the
// position row above it, one level deeper. It does not open a section: the
// next position continues normally.
func (b *builder) addAttached(r Row, name string, typ NodeType) {
	owner := b.last
	switch {
	case owner == nil:
		b.warn(r, "%s row %q has no position above it; skipped", typ, name)
		b.decide(r, name, "skipped", "")
		return
	case owner.Type == GrandTotal:
		b.warn(r, "%s row %q below the grand total cannot get its own level; skipped", typ, name)
		b.decide(r, name, "skipped", "")
		return
	case owner.Depth >= MaxLevels:
		b.warn(r, "%s row %q below level-%d position %s cannot get its own level; skipped", typ, name, MaxLevels, owner.Code)
		b.decide(r, name, "skipped", "")
		return
	}
	folded := foldName(name)
	if prev, ok := b.thereofs[owner][folded]; ok {
		b.fail(ErrDuplicate, r, "%s row %q of %s already used in %s", typ, name, owner.Label, prev.Ref)
		return
	}
	n := &Node{Name: name, Label: name, Depth: owner.Depth + 1, Type: typ, Row: r.Row, Ref: r.Ref, Parent: owner}
	owner.Thereof = append(owner.Thereof, n)
	if b.thereofs[owner] == nil {
		b.thereofs[owner] = map[string]*Node{}
	}
	b.thereofs[owner][folded] = n
	b.t.Nodes = append(b.t.Nodes, n)
	b.byRow[r.Row] = n
	b.decide(r, name, string(typ), owner.Label)
}

// parse extracts code and text: split mode has them in two cells, combined
// mode in one ("2.1 Text"). A split-mode code cell holding text is treated as
// an unnumbered label.
func (b *builder) parse(r Row) (Code, string, bool) {
	if b.synth != nil { // depth from indent / spaces
		name := collapseSpace(labelText(r))
		c, ok := b.synth[r.Row]
		return c, name, ok
	}
	if b.opts.Codes != nil {
		return b.opts.Codes.Parse(strings.TrimSpace(r.Code + " " + r.Text))
	}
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
// parent created for the gap (warning) — unless a later row of the input
// (after idx) has the parent's code: then the parent's total row follows its
// children (closeTotal) and there is no gap.
func (b *builder) parentFor(idx int, r Row, code Code) *Node {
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
		gp := b.parentFor(idx, r, pcode)
		v.Parent = gp
		gp.Children = append(gp.Children, v)
	}
	v.pending = slices.ContainsFunc(b.codeIdx[pc], func(i int) bool { return i > idx })
	if !v.pending {
		b.warn(r, "parent gap: position %s has no parent row %s; virtual parent created", code, pc)
	}
	b.push(v)
	return v
}

// push records n, makes it the open node at its depth and closes deeper levels.
func (b *builder) push(n *Node) {
	b.t.Nodes = append(b.t.Nodes, n)
	if n.Code != "" {
		b.byCode[n.Code] = n
	}
	if !n.Virtual {
		b.byRow[n.Row] = n
	}
	b.stack[n.Depth] = n
	for d := n.Depth + 1; d <= MaxLevels; d++ {
		b.stack[d] = nil
	}
}

// addUnnumbered handles an unnumbered row: grand total, configured calc
// total, footer of an open section (§4.3), calc total by formula, or the
// Unnumbered policy.
func (b *builder) addUnnumbered(idx int, r Row, name string) {
	folded := foldName(name)
	signal := "config"
	switch {
	case b.opts.GrandTotal != "" && folded == foldName(b.opts.GrandTotal):
		if b.grand != nil {
			b.fail(ErrTwoGrandTotal, r, "%q already in %s", name, b.grand.Ref)
			return
		}
		b.grand = &Node{Name: name, Label: name, Depth: 0, Type: GrandTotal, Row: r.Row, Ref: r.Ref}
		b.t.Nodes = append(b.t.Nodes, b.grand)
		b.byRow[r.Row] = b.grand
		b.stack = [MaxLevels + 1]*Node{}
		b.last = b.grand
		b.decide(r, name, "grand_total", "", "config")
		return
	case b.calcTotals[folded]:
	default:
		switch b.tryFooter(idx, r, name) {
		case isFooter:
			return
		case isCalcByForm:
			signal = "formula"
		default:
			signal = "policy"
			switch b.opts.Unnumbered {
			case WarnSkip:
				b.warn(r, "unnumbered row %q skipped", name)
				b.decide(r, name, "skipped", "", signal)
				return
			case Fail:
				b.fail(ErrUnnumbered, r, "%q is neither numbered nor a configured calc total", name)
				return
			default:
				b.warn(r, "unnumbered row %q not in the calc-total list; treated as calc_total", name)
			}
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
	b.decide(r, name, "calc_total", "", signal)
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
	switch {
	case text == "":
		return rawCode
	case rawCode == "": // positional code (depth from indent): the text alone
		return text
	}
	return rawCode + " " + text
}
