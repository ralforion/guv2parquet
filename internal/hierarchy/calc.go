package hierarchy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// CompType is the kind of a calc-total component (PLAN §2.2 comp_type).
type CompType string

const (
	CompSection   CompType = "section"    // a numbered level-1 position (leaf or aggregate)
	CompCalcTotal CompType = "calc_total" // another calculated total
)

// CalcSource says where a calc-total definition came from (calc_source).
type CalcSource string

const (
	SourceConfig      CalcSource = "config"
	SourceFormula     CalcSource = "formula"
	SourceValueSearch CalcSource = "value_search"
)

// Component is one signed part of a calc-total definition.
type Component struct {
	Seq  int      // 1-based order
	Type CompType // section / calc_total
	// Code is the section code ("4") or, for a calc total, its lvl1 label
	// ("Rohergebnis", "3. Gesamtleistung"), so the Dremio recompute query of
	// PLAN §8 can join on lvl1_code / lvl1.
	Code string
	Sign int // +1 / -1 in output terms: comp_sign, after hierarchy.signs (applySigns)
	// SheetSign is the sign as in the sheet's formula or the config, before
	// hierarchy.signs — what a written config must contain, since applying
	// the signs again to output terms would flip them twice.
	SheetSign int
	Node      *Node
}

// CalcDef is the definition of a calc total.
type CalcDef struct {
	Components []Component
	Source     CalcSource
}

// Formula renders the definition readably: "[EBITDA] - [6]", "-[4] + [5]".
func (d *CalcDef) Formula() string {
	var b strings.Builder
	for i, c := range d.Components {
		switch {
		case i == 0 && c.Sign < 0:
			b.WriteString("-")
		case i > 0 && c.Sign < 0:
			b.WriteString(" - ")
		case i > 0:
			b.WriteString(" + ")
		}
		b.WriteString("[" + c.Code + "]")
	}
	return b.String()
}

// ComponentCount is the number of calc_component rows of the tree.
func (t *Tree) ComponentCount() int {
	n := 0
	for _, x := range t.Nodes {
		if x.Calc != nil {
			n += len(x.Calc.Components)
		}
	}
	return n
}

// deriveCalcDefinitions builds the definition of every calc total from its
// entity-column formulas (PLAN §4.5 step 2). Every calc_total-class column
// yields a candidate; the most frequent candidate wins (ties: column order;
// component order does not matter, the first column's order is kept),
// differing columns give a warning. Calc totals without a usable formula are
// left to the value search.
func (t *Tree) deriveCalcDefinitions() {
	for _, n := range t.Nodes {
		if n.Type != CalcTotal || n.Calc != nil { // configured definitions win
			continue
		}
		var (
			candidates []*CalcDef
			keys       []string
			count      = map[string]int{}
			byCol      []string
		)
		for _, f := range n.Formulas {
			if f.Class != ClassCalcTotal {
				continue
			}
			def, err := definitionFrom(f)
			if err != nil {
				t.warnNode(n, "formula %s (%s) gives no calc-total definition: %v", f.Ref, f.Text, err)
				continue
			}
			key := def.key()
			if count[key] == 0 {
				candidates, keys = append(candidates, def), append(keys, key)
			}
			count[key]++
			byCol = append(byCol, f.Ref+": "+def.Formula())
		}
		if len(candidates) == 0 {
			continue // value search (searchCalcDefinitions) may still find one
		}
		best := 0
		for i, k := range keys {
			if count[k] > count[keys[best]] {
				best = i
			}
		}
		if len(keys) > 1 {
			t.warnNode(n, "calc total %q is defined differently per entity column (%s); using %s",
				n.Label, strings.Join(byCol, "; "), candidates[best].Formula())
		}
		n.Calc = candidates[best]
	}
}

// key identifies a definition independent of component order, so "D3-D2"
// and "-D2+D3" count as the same definition.
func (d *CalcDef) key() string {
	parts := make([]string, len(d.Components))
	for i, c := range d.Components {
		parts[i] = fmt.Sprintf("%d:%+d", c.Node.Row, c.Sign)
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

// definitionFrom turns one calc_total-class formula into components: terms
// on the same row are merged (C5+C5-C5 → +C5), cancelling terms dropped.
func definitionFrom(f CellFormula) (*CalcDef, error) {
	signs := map[*Node]int{}
	var order []*Node
	for i, term := range f.Terms {
		ref := f.Nodes[i]
		if ref == nil {
			continue // empty row inside a SUM range (classify refuses non-empty ones)
		}
		if _, seen := signs[ref]; !seen {
			order = append(order, ref)
		}
		signs[ref] += term.Sign
	}
	def := &CalcDef{Source: SourceFormula}
	for _, ref := range order {
		sign := signs[ref]
		switch {
		case sign == 0:
			continue
		case sign > 1 || sign < -1:
			return nil, fmt.Errorf("row %d (%s) counted %d times", ref.Row, ref.Label, sign)
		}
		c := Component{Seq: len(def.Components) + 1, Type: CompSection, Code: ref.Code, Sign: sign, Node: ref}
		if ref.Type == CalcTotal {
			c.Type, c.Code = CompCalcTotal, ref.Label
		}
		def.Components = append(def.Components, c)
	}
	if len(def.Components) == 0 {
		return nil, fmt.Errorf("all references cancel out")
	}
	return def, nil
}

// ErrConfigDefinition marks unusable configured calc-total definitions.
var ErrConfigDefinition = errors.New("invalid calc_total_definitions")

// level1 finds a level-1 node (not thereof) by code ("3", "3.", "K10" of a
// code_regex; see resolveCode) or by name or label, case- and
// umlaut-insensitive. An error means the code reference is ambiguous.
func level1(nodes []*Node, ref string) (*Node, error) {
	isLevel1 := func(n *Node) bool { return n.Depth == 1 && !n.Attached() }
	if n, err := resolveCode(nodes, ref, isLevel1); n != nil || err != nil {
		return n, err
	}
	f := foldName(ref)
	for _, n := range nodes {
		if isLevel1(n) && (foldName(n.Label) == f || foldName(n.Name) == f) {
			return n, nil
		}
	}
	return nil, nil
}

// ErrAmbiguousCode marks a code reference that matches several positions
// when case is ignored, and none exactly.
var ErrAmbiguousCode = errors.New("ambiguous code reference")

// resolveCode finds the node (among those keep accepts; nil = all) that ref
// names by code: the normalised code ("2.1", "K10.2"), the code as written in
// the sheet ("2.1.", "K10-2"), or — for the built-in numbering — any spelling
// the parser normalises the same ("IV." = "IV"); a trailing "." never
// matters. Codes from a code_regex are compared directly, as the built-in
// parser may not accept them. An exact match wins; ignoring case counts
// only when exactly one position matches, since a sheet may hold both "A."
// and "a." — then the reference is ambiguous (error). No match: nil, nil.
func resolveCode(nodes []*Node, ref string, keep func(*Node) bool) (*Node, error) {
	norm := func(s string) string { return strings.TrimSuffix(strings.TrimSpace(s), ".") }
	r := norm(ref)
	if r == "" {
		return nil, nil
	}
	parsed, parsedOK := ParseCode(ref)
	var folded []*Node
	for _, n := range nodes {
		if n.Code == "" || (keep != nil && !keep(n)) {
			continue
		}
		code, raw := norm(n.Code), norm(n.RawCode)
		if r == code || (raw != "" && r == raw) || (parsedOK && n.Code == parsed.String()) {
			return n, nil
		}
		if strings.EqualFold(r, code) || (raw != "" && strings.EqualFold(r, raw)) {
			folded = append(folded, n)
		}
	}
	switch len(folded) {
	case 0:
		return nil, nil
	case 1:
		return folded[0], nil
	}
	codes := make([]string, len(folded))
	for i, n := range folded {
		codes[i] = n.Code + " (" + n.Ref + ")"
	}
	return nil, fmt.Errorf("%w: %q matches %s when case is ignored; write the code exactly", ErrAmbiguousCode, ref, strings.Join(codes, ", "))
}

// applyConfigDefinitions sets the configured definitions (calc_source =
// config) after formula analysis, so references to calc totals found by
// formula are typed correctly. A numbered level-1 leaf named in the config
// becomes a calc total; a section with children cannot be one. An empty
// component list declares a calc total without definition (an input line
// such as "Bereinigungen" that others build on): no value search, no
// calc_component rows. All problems are returned joined.
func (t *Tree) applyConfigDefinitions(defs []ConfigDefinition) error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s", ErrConfigDefinition, fmt.Sprintf(format, args...)))
	}
	for _, d := range defs {
		n, err := level1(t.Nodes, d.Name)
		if err != nil {
			fail("%v", err)
			continue
		}
		if n == nil {
			for _, g := range t.Nodes {
				if g.Type == GrandTotal && foldName(g.Name) == foldName(d.Name) {
					n = g
				}
			}
		}
		switch {
		case n == nil:
			t.Warnings = append(t.Warnings, Warning{Ref: "config", Message: fmt.Sprintf("calc_total_definitions: no level-1 row %q in the sheet; definition ignored", d.Name)})
			continue
		case n.Type == Aggregate:
			fail("%q (%s) has children and cannot be a calc total", d.Name, n.Ref)
			continue
		case n.Type == GrandTotal:
			fail("%q is the grand total", d.Name)
			continue
		}
		def := &CalcDef{Source: SourceConfig}
		ok := true
		for _, c := range d.Components {
			ref, err := level1(t.Nodes, c.Ref)
			switch {
			case err != nil:
				fail("%q: component %v", d.Name, err)
				ok = false
				continue
			case ref == nil:
				fail("%q: component %q is no level-1 row", d.Name, c.Ref)
				ok = false
				continue
			case ref == n:
				fail("%q references itself", d.Name)
				ok = false
				continue
			case c.Sign != 1 && c.Sign != -1:
				fail("%q: component %q has sign %d", d.Name, c.Ref, c.Sign)
				ok = false
				continue
			}
			comp := Component{Seq: len(def.Components) + 1, Type: CompSection, Code: ref.Code, Sign: c.Sign, Node: ref}
			if ref.Type == CalcTotal || refIsConfigured(defs, ref, t.Nodes) {
				comp.Type, comp.Code = CompCalcTotal, ref.Label
			}
			def.Components = append(def.Components, comp)
		}
		if ok { // no components: a calc total that is an input (e.g. "Bereinigungen"), nothing to derive
			n.Type, n.Calc = CalcTotal, def
		}
	}
	return errors.Join(errs...)
}

// refIsConfigured: the node becomes a calc total through a definition. The
// definition's name resolves against the whole tree, as applyConfigDefinitions
// does — against n alone, "a." would fall back to n = "A." ignoring case.
func refIsConfigured(defs []ConfigDefinition, n *Node, nodes []*Node) bool {
	for _, d := range defs {
		if x, err := level1(nodes, d.Name); err == nil && x == n {
			return true
		}
	}
	return false
}
