package hierarchy

import (
	"errors"
	"fmt"
)

// SignOverride flips the sign of a position and everything below it (config
// hierarchy.signs, PLAN §6 "sign conventions"): for sheets that show expenses
// as positive numbers and subtract them in the totals.
type SignOverride struct {
	Ref  string // position code ("3", "2.1") or name / label
	Sign int    // -1 (flip) or +1 (exempt a part of a flipped section)
}

// ErrSign marks unusable sign overrides.
var ErrSign = errors.New("invalid sign override")

// findNode resolves a reference at any level: by code, else by name or label
// (case- and umlaut-insensitive); several nodes with that name are ambiguous.
func findNode(nodes []*Node, ref string) (*Node, error) {
	n, err := resolveCode(nodes, ref, func(n *Node) bool { return n.Type != Thereof })
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSign, err)
	}
	if n != nil {
		return n, nil
	}
	var found []*Node
	f := foldName(ref)
	for _, n := range nodes {
		if n.Type != Thereof && (foldName(n.Label) == f || foldName(n.Name) == f) {
			found = append(found, n)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%w: %q matches %d positions (%s, %s, …); use the code", ErrSign, ref, len(found), found[0].Ref, found[1].Ref)
}

// applySigns sets Node.Sign (closest override on the path wins, default +1)
// and turns the calc-total definitions — written in sheet terms, whether from
// formulas, value search or the config — into output terms:
// comp_sign = sign(calc total) × sign in the sheet × sign(component).
func (t *Tree) applySigns(overrides []SignOverride) error {
	own := map[*Node]int{}
	var errs []error
	for _, o := range overrides {
		if o.Sign != 1 && o.Sign != -1 {
			errs = append(errs, fmt.Errorf("%w: %q: sign %d (must be -1 or 1)", ErrSign, o.Ref, o.Sign))
			continue
		}
		n, err := findNode(t.Nodes, o.Ref)
		switch {
		case err != nil:
			errs = append(errs, err)
		case n == nil:
			t.Warnings = append(t.Warnings, Warning{Ref: "config", Message: fmt.Sprintf("signs: no position %q in the sheet; ignored", o.Ref)})
		default:
			own[n] = o.Sign
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for _, n := range t.Nodes {
		n.Sign = 1
		for x := n; x != nil; x = x.Parent { // thereof rows inherit from their owner via Parent
			if s, ok := own[x]; ok {
				n.Sign = s
				break
			}
		}
	}
	for _, n := range t.Nodes {
		if n.Calc == nil {
			continue
		}
		for i := range n.Calc.Components {
			c := &n.Calc.Components[i]
			c.SheetSign = c.Sign
			c.Sign *= n.Sign * c.Node.Sign
		}
	}
	return nil
}
