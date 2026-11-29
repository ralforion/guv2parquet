package hierarchy

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/ralforion/guv2parquet/internal/excel"
)

// TotalPosition says where an aggregate's values come from (total_position).
type TotalPosition string

const (
	TotalHeader   TotalPosition = "header"   // caption row
	TotalFooter   TotalPosition = "footer"   // footer row at the end of the section (§4.3)
	TotalComputed TotalPosition = "computed" // no values in the sheet: Σ children (missing_values: sum_children)
)

// DefaultFooterPattern recognises footer texts (config section_totals.footer_regex).
// The keyword must stand alone ("Gesamtleistung" is no footer); the named
// group ref carries the section code or name ("Summe 2.1", "Total Material").
const DefaultFooterPattern = `(?i)^\s*(?:\*+\s*)?(?:Summe|Zwischensumme|Total|Gesamt|Σ)(?:\s+(?P<ref>.*?))?\s*$`

// FooterOptions control footer-total recognition (config hierarchy.section_totals).
type FooterOptions struct {
	Position         string         // "auto" / "footer": recognise footers; "header": never
	Regex            *regexp.Regexp // footer text pattern; nil = no text signal
	UseFormulas      bool           // formula-range signal (2/3)
	UseStyle         bool           // style as supporting signal (7)
	StyleOnly        string         // footer on position/style only: "accept" | "warn" | "ignore"
	HeaderWithValues string         // caption and footer both have values: "keep_header" | "keep_footer" | "error"
	SortOrder        string         // "caption" (default) | "footer": sort_order of a section with footer row
	MissingValues    string         // caption without values and footer: "null" (default, + warning) | "sum_children"
	Tolerance        float64        // value check tolerance (absolute, displayed unit)
}

// DefaultFooterOptions returns the defaults of PLAN §4.1.
func DefaultFooterOptions() FooterOptions {
	return FooterOptions{
		Position:         "auto",
		Regex:            regexp.MustCompile(DefaultFooterPattern),
		UseFormulas:      true,
		UseStyle:         true,
		StyleOnly:        "warn",
		HeaderWithValues: "keep_header",
		Tolerance:        0.5,
	}
}

// Decision records how an unnumbered row was handled (PLAN §4.3 step 7).
type Decision struct {
	Row     int
	Ref     string
	Label   string
	Outcome string   // "footer", "calc_total", "grand_total", "thereof", "skipped"
	Target  string   // footer: code of the section it closes
	Signals []string // "config", "formula", "text", "asterisk", "position", "style", "value", "policy"
}

func (d Decision) String() string {
	s := fmt.Sprintf("%s %q → %s", d.Ref, d.Label, d.Outcome)
	if d.Target != "" {
		s += " of " + d.Target
	}
	if len(d.Signals) > 0 {
		s += " [" + strings.Join(d.Signals, ", ") + "]"
	}
	return s
}

func (b *builder) decide(r Row, label, outcome, target string, signals ...string) {
	b.t.Decisions = append(b.t.Decisions, Decision{Row: r.Row, Ref: r.Ref, Label: label, Outcome: outcome, Target: target, Signals: signals})
}

// ValueRow is the row whose cells hold the node's values: the footer row for
// total_position = footer, else the node's own row (0 for a virtual node
// without footer).
func (n *Node) ValueRow() int {
	switch {
	case n.TotalPosition == TotalFooter:
		return n.FooterRow
	case n.Virtual, n.TotalPosition == TotalComputed:
		return 0
	}
	return n.Row
}

// footerResult is the outcome of the footer analysis of one unnumbered row.
type footerResult int

const (
	notFooter    footerResult = iota
	isFooter                  // attached to an open section
	isCalcByForm              // formula combines level-1 rows → calc_total
)

// openSections returns the open numbered nodes with children, innermost first.
func (b *builder) openSections() []*Node {
	var out []*Node
	for d := MaxLevels; d >= 1; d-- {
		if n := b.stack[d]; n != nil && n.Code != "" && n.Type != CalcTotal && len(n.Children) > 0 {
			out = append(out, n)
		}
	}
	return out
}

// tryFooter decides whether the unnumbered row idx closes an open section
// (PLAN §4.3). Formula evidence wins over text/asterisks, which win over
// position; style only supports, the value check confirms (and may reject a
// position-only footer).
func (b *builder) tryFooter(idx int, r Row, name string) footerResult {
	fo := b.opts.Footer
	if fo.Position == "header" {
		return notFooter
	}
	cands := b.openSections()
	var (
		target  *Node
		signals []string
	)
	if fo.UseFormulas {
		switch kind, x := b.formulaEvidence(r, cands); kind {
		case isCalcByForm:
			return isCalcByForm
		case isFooter:
			target, signals = x, append(signals, "formula")
		}
	}
	if len(cands) == 0 {
		return notFooter
	}
	textTarget, textSignals, ref := b.textEvidence(idx, name, cands)
	switch {
	case textTarget != nil && target == nil:
		target = textTarget
		signals = append(signals, textSignals...)
	case textTarget != nil && textTarget == target:
		signals = append(signals, textSignals...)
	case textTarget != nil:
		b.warn(r, "footer text %q points to %s, but its formula sums section %s; using %s", name, textTarget.Code, target.Code, target.Code)
	case ref != "":
		b.warn(r, "footer text %q refers to %q, which is no open section", name, ref)
	}
	positionOnly := false
	if pos := b.positionCandidate(idx, cands); pos != nil {
		if target == nil {
			target, positionOnly = pos, true
		}
		if pos == target {
			signals = append(signals, "position")
		}
	}
	if target == nil {
		return notFooter
	}
	if fo.UseStyle && isTotalStyle(r.Style) {
		signals = append(signals, "style")
	}
	switch b.valueCheck(r, target) {
	case valueMatch:
		signals = append(signals, "value")
	case valueMismatch:
		if positionOnly {
			return notFooter // position alone, and the values say otherwise
		}
		b.warn(r, "footer %q of %s: values differ from the sum of its children", name, target.Code)
	}
	if positionOnly {
		switch fo.StyleOnly {
		case "ignore":
			return notFooter
		case "accept":
		default:
			b.warn(r, "%q accepted as footer of %s on %s only (no text or formula evidence)", name, target.Code, strings.Join(signals, "+"))
		}
	}
	b.acceptFooter(r, name, target, signals)
	return isFooter
}

// formulaEvidence classifies the row's entity formulas: footer of the
// innermost open section whose children they all cover (and nothing else),
// or a calc total if they only reference level-1 rows. Most frequent wins.
func (b *builder) formulaEvidence(r Row, cands []*Node) (footerResult, *Node) {
	type vote struct {
		kind footerResult
		x    *Node
	}
	var votes []vote
	for _, vc := range r.Values {
		if !vc.Entity || !vc.Cell.IsFormula() {
			continue
		}
		terms, err := ParseFormula(vc.Cell.Formula)
		if err != nil {
			continue
		}
		var refs []*Node
		ok := true
		for _, t := range terms {
			n := b.byRow[t.Row]
			switch {
			case t.Col != vc.Col:
				ok = false
			case n == nil && t.FromRange && (b.sheet == nil || isBlank(b.sheet.Cell(t.Row, t.Col))):
				continue // empty row inside the range
			case n == nil || n.Type == Thereof: // also an unlabelled amount inside a range: no exact section sum
				ok = false
			default:
				refs = append(refs, n)
			}
		}
		if !ok || len(refs) == 0 {
			continue
		}
		v := vote{}
		for _, x := range cands {
			if coversSection(refs, x) {
				v = vote{isFooter, x}
				break
			}
		}
		if v.kind == notFooter && allLevel1(refs) {
			v.kind = isCalcByForm
		}
		if v.kind != notFooter {
			votes = append(votes, v)
		}
	}
	if len(votes) == 0 {
		return notFooter, nil
	}
	best, bestN := votes[0], 0
	for _, v := range votes {
		n := 0
		for _, w := range votes {
			if w == v {
				n++
			}
		}
		if n > bestN {
			best, bestN = v, n
		}
	}
	return best.kind, best.x
}

// coversSection: refs are x itself (a copy of the caption), or descendants of
// x that together cover every direct child of x.
func coversSection(refs []*Node, x *Node) bool {
	if len(refs) == 1 && refs[0] == x {
		return true
	}
	for _, r := range refs {
		if !isDescendant(r, x) {
			return false
		}
	}
	for _, ch := range x.Children {
		covered := false
		for _, r := range refs {
			if r == ch || isDescendant(r, ch) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

func allLevel1(refs []*Node) bool {
	for _, r := range refs {
		if r.Depth != 1 {
			return false
		}
	}
	return true
}

// textEvidence matches the footer pattern ("Summe 2.1", "Total Material") and
// SAP asterisks ("** Material"): counted from the bottom of the current
// level-1 block, "*" closes the deepest level that has sub-positions, "**" the
// one above, and so on. A referenced code or name wins over the count.
func (b *builder) textEvidence(idx int, name string, cands []*Node) (target *Node, signals []string, ref string) {
	s := strings.TrimSpace(name)
	stars := len(s) - len(strings.TrimLeft(s, "*"))
	matched := false
	if re := b.opts.Footer.Regex; re != nil {
		if m := re.FindStringSubmatch(s); m != nil {
			matched = true
			signals = append(signals, "text")
			if i := re.SubexpIndex("ref"); i > 0 {
				ref = strings.TrimSpace(m[i])
			}
		}
	}
	if stars > 0 {
		signals = append(signals, "asterisk")
		if !matched {
			ref = strings.TrimSpace(s[stars:])
		}
	}
	if !matched && stars == 0 {
		return nil, nil, ""
	}
	if ref != "" {
		if x := findSection(ref, cands, b.t.Nodes); x != nil {
			return x, signals, ""
		}
	}
	if stars > 0 {
		depth := b.blockDepth(idx) - stars
		for _, x := range cands {
			if x.Depth == depth {
				return x, signals, ""
			}
		}
		return nil, nil, ref
	}
	if ref == "" {
		return cands[0], signals, "" // bare "Summe": innermost open section
	}
	return nil, nil, ref
}

// blockDepth is the deepest code level among the numbered rows of the level-1
// block that row idx belongs to (from the last level-1 row before it to the next).
func (b *builder) blockDepth(idx int) int {
	deepest := 0
	for i := idx; i >= 0; i-- {
		deepest = max(deepest, b.depths[i])
		if b.depths[i] == 1 {
			break
		}
	}
	for i := idx + 1; i < len(b.depths) && b.depths[i] != 1; i++ {
		deepest = max(deepest, b.depths[i])
	}
	return deepest
}

// findSection resolves a footer reference by code ("2.1", "2.", "K10") or by
// name / label (case- and umlaut-insensitive) to one of the open sections
// cands. Codes resolve against all nodes so far, so "Summe a" never falls
// back to an open "A." while "a." exists (but is closed).
func findSection(ref string, cands, all []*Node) *Node {
	if x, err := resolveCode(all, ref, nil); x != nil || err != nil {
		if slices.Contains(cands, x) {
			return x
		}
		return nil // ambiguous, or no open section: the text signal is not used
	}
	f := foldName(ref)
	for _, x := range cands {
		if foldName(x.Name) == f || foldName(x.Label) == f {
			return x
		}
	}
	return nil
}

// positionCandidate: the innermost open section that the row can close, i.e.
// the next numbered row is at the section's level or higher (or there is none).
func (b *builder) positionCandidate(idx int, cands []*Node) *Node {
	next := 0
	for _, d := range b.depths[idx+1:] {
		if d > 0 {
			next = d
			break
		}
	}
	for _, x := range cands {
		if next == 0 || next <= x.Depth {
			return x
		}
	}
	return nil
}

func isTotalStyle(s excel.Style) bool {
	return s.Bold || s.Border.Top != "" || s.Border.Bottom == "double" ||
		s.Underline == "double" || s.Underline == "doubleAccounting"
}

type valueResult int

const (
	valueUnknown valueResult = iota
	valueMatch
	valueMismatch
)

// valueCheck compares the row's entity values with Σ children of x
// (signal 8). Columns where the row has no number are not compared.
func (b *builder) valueCheck(r Row, x *Node) valueResult {
	if len(x.Children) == 0 {
		return valueUnknown
	}
	res := valueUnknown
	for _, vc := range r.Values {
		v, ok := b.opts.Amounts.of(vc.Cell)
		if !vc.Entity || !ok {
			continue
		}
		sum := 0.0
		for _, ch := range x.Children {
			sum += b.nodeValue(ch, vc.Col)
		}
		if math.Abs(v-sum) > b.opts.Footer.Tolerance {
			return valueMismatch
		}
		res = valueMatch
	}
	return res
}

// nodeValue is the number of node n in column col (empty = 0); virtual nodes
// without footer sum their children.
func (b *builder) nodeValue(n *Node, col int) float64 {
	row := n.ValueRow()
	if row == 0 {
		sum := 0.0
		for _, ch := range n.Children {
			sum += b.nodeValue(ch, col)
		}
		return sum
	}
	v, _ := b.opts.Amounts.of(b.cellAt(row, col))
	return v
}

func (b *builder) cellAt(row, col int) excel.Cell {
	for _, vc := range b.rowByNum[row].Values {
		if vc.Col == col {
			return vc.Cell
		}
	}
	return excel.Cell{}
}

// hasValues reports whether the input row has any number, formula or error
// in a value column; known is false without value information (BuildRows
// called without cells).
func (b *builder) hasValues(row int) (has, known bool) {
	r, ok := b.rowByNum[row]
	if !ok || r.Values == nil {
		return false, false
	}
	for _, vc := range r.Values {
		if vc.Cell.Kind != excel.KindEmpty || vc.Cell.IsFormula() {
			return true, true
		}
	}
	return false, true
}

// acceptFooter attaches the footer row to x, applies header_with_values and
// closes x and everything deeper.
func (b *builder) acceptFooter(r Row, name string, x *Node, signals []string) {
	x.FooterRow, x.FooterRef = r.Row, r.Ref
	b.byRow[r.Row] = x
	x.TotalPosition = TotalFooter
	if caption, _ := b.hasValues(x.Row); !x.Virtual && caption { // virtual: Row is its first child's
		switch b.opts.Footer.HeaderWithValues {
		case "keep_footer":
		case "error":
			b.fail(ErrFooterConflict, r, "caption %s of %s and footer %q both have values", x.Ref, x.Code, name)
		default:
			x.TotalPosition = TotalHeader
		}
		if diff := b.firstDifference(x.Row, r.Row); diff != "" {
			b.warn(r, "caption %s and footer %q of %s differ (%s); using the %s", x.Ref, name, x.Code, diff, x.TotalPosition)
		}
	}
	for d := x.Depth; d <= MaxLevels; d++ {
		b.stack[d] = nil
	}
	b.last = x
	b.decide(r, name, "footer", x.Code, signals...)
}

// firstDifference describes the first value column where rows a and b differ.
func (b *builder) firstDifference(a, c int) string {
	for _, vc := range b.rowByNum[a].Values {
		va, okA := b.opts.Amounts.of(vc.Cell)
		vb, okB := b.opts.Amounts.of(b.cellAt(c, vc.Col))
		if okA != okB || math.Abs(va-vb) > b.opts.Footer.Tolerance {
			return fmt.Sprintf("column %s: %s vs %s", excel.ColumnName(vc.Col), vc.Cell.Value, b.cellAt(c, vc.Col).Value)
		}
	}
	return ""
}

// finishTotals sets total_position of aggregates without footer to header
// and warns about aggregates that have neither caption values nor a footer
// (virtual parents are already reported as parent gaps).
// With missing_values: sum_children such aggregates (and virtual parents)
// get total_position = computed instead. sort_order follows the footer row
// with sort_order: footer.
func (b *builder) finishTotals() {
	sum := b.opts.Footer.MissingValues == "sum_children"
	for _, n := range b.t.Nodes {
		n.SortRow = n.Row
		if b.opts.Footer.SortOrder == "footer" && n.FooterRow != 0 {
			n.SortRow = n.FooterRow
		}
		if n.Type != Aggregate || n.FooterRow != 0 {
			continue
		}
		n.TotalPosition = TotalHeader
		if n.Virtual {
			if sum {
				n.TotalPosition = TotalComputed
			}
			continue
		}
		if has, known := b.hasValues(n.Row); known && !has {
			if sum {
				n.TotalPosition = TotalComputed
				continue
			}
			b.t.Warnings = append(b.t.Warnings, Warning{Row: n.Row, Ref: n.Ref, Message: fmt.Sprintf(
				"aggregate %s has no values in its caption row and no footer was found; values stay NULL (section_totals.missing_values: sum_children computes them)", n.Label)})
		}
	}
}
