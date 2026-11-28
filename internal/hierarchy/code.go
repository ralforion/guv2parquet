package hierarchy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// SegKind is the numbering scheme of one code segment (PLAN §9.1).
type SegKind int

const (
	SegNumber    SegKind = iota + 1 // "2"
	SegRoman                        // "IV", "ii"
	SegLetter                       // "A", "b"
	SegAmbiguous                    // single letter that is also a Roman numeral: I V X L C D M
)

var segKindNames = map[SegKind]string{SegNumber: "number", SegRoman: "roman", SegLetter: "letter", SegAmbiguous: "ambiguous"}

func (k SegKind) String() string {
	if s, ok := segKindNames[k]; ok {
		return s
	}
	return "SegKind(" + strconv.Itoa(int(k)) + ")"
}

// Code is a parsed position code such as "2.1.3", "II." or "2.1.a".
type Code struct {
	Raw      string    // as written in the sheet, trimmed: "1.", "2.1", "IV."
	Segments []string  // "2", "1", "3"
	Kinds    []SegKind // per segment, context-free (may be SegAmbiguous)
}

// String returns the normalised code: segments joined by dots, no trailing dot.
func (c Code) String() string { return strings.Join(c.Segments, ".") }

// Depth is the hierarchy level implied by the code (number of segments).
func (c Code) Depth() int { return len(c.Segments) }

// ParentCode returns the normalised code of the parent ("2.1" for "2.1.3"),
// or "" for a level-1 code.
func (c Code) ParentCode() string {
	if len(c.Segments) <= 1 {
		return ""
	}
	return strings.Join(c.Segments[:len(c.Segments)-1], ".")
}

// Parent returns the parent code (segments and kinds without the last one);
// the zero Code for a level-1 code.
func (c Code) Parent() Code {
	if len(c.Segments) <= 1 {
		return Code{}
	}
	p := Code{Segments: c.Segments[:len(c.Segments)-1], Kinds: c.Kinds[:len(c.Kinds)-1]}
	p.Raw = p.String()
	return p
}

var (
	codeShapeRe = regexp.MustCompile(`^[0-9A-Za-z]+(?:\.[0-9A-Za-z]+)*\.?$`)
	digitsRe    = regexp.MustCompile(`^\d+$`)
	romanRe     = regexp.MustCompile(`^M{0,3}(CM|CD|D?C{0,3})(XC|XL|L?X{0,3})(IX|IV|V?I{0,3})$`)
)

// segKind classifies a segment; ok is false for anything that is not digits,
// a Roman numeral (all upper or all lower case) or a single letter.
func segKind(s string) (SegKind, bool) {
	switch {
	case digitsRe.MatchString(s):
		return SegNumber, true
	case len(s) == 1 && strings.ContainsAny(s, "IVXLCDMivxlcdm"):
		return SegAmbiguous, true
	case len(s) == 1 && (s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z'):
		return SegLetter, true
	case (s == strings.ToUpper(s) || s == strings.ToLower(s)) && romanRe.MatchString(strings.ToUpper(s)):
		return SegRoman, true
	}
	return 0, false
}

// romanValue returns the value of a valid Roman numeral (any case).
func romanValue(s string) int {
	vals := map[byte]int{'I': 1, 'V': 5, 'X': 10, 'L': 50, 'C': 100, 'D': 500, 'M': 1000}
	s = strings.ToUpper(s)
	total := 0
	for i := 0; i < len(s); i++ {
		v := vals[s[i]]
		if i+1 < len(s) && v < vals[s[i+1]] {
			total -= v
		} else {
			total += v
		}
	}
	return total
}

// letterValue returns the alphabet position of a single letter (A/a = 1).
func letterValue(s string) int { return int(strings.ToUpper(s)[0]-'A') + 1 }

// ParseCode parses a position code: dot-separated segments of digits, Roman
// numerals or single letters, optional trailing dot ("1." → 1, "2.1.a", "IV.").
// A code without any digit must contain a dot, so words like "EBIT" or "CD"
// are not codes. Any number of segments is accepted; the builder enforces the
// level limit.
func ParseCode(s string) (Code, bool) {
	s = strings.TrimSpace(s)
	if !codeShapeRe.MatchString(s) {
		return Code{}, false
	}
	if !strings.ContainsAny(s, "0123456789.") {
		return Code{}, false
	}
	c := Code{Raw: s, Segments: strings.Split(strings.TrimSuffix(s, "."), ".")}
	for _, seg := range c.Segments {
		k, ok := segKind(seg)
		if !ok {
			return Code{}, false
		}
		c.Kinds = append(c.Kinds, k)
	}
	return c, true
}

// SplitLabel splits a combined label "2.1.3 Fremdbezug" into its code and text.
// A label without a leading code returns ok = false and the trimmed text.
func SplitLabel(s string) (code Code, text string, ok bool) {
	first, rest, _ := strings.Cut(strings.TrimSpace(s), " ")
	if c, ok := ParseCode(first); ok {
		return c, collapseSpace(rest), true
	}
	return Code{}, collapseSpace(s), false
}

func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// foldName normalises a position name for matching against configured names:
// case-insensitive, whitespace-collapsed, German umlauts folded ("ü" = "ue").
func foldName(s string) string {
	s = strings.ToLower(collapseSpace(s))
	return strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss").Replace(s)
}

// resolveKinds sets Kind on every node of one sibling group (children of one
// parent, or all numbered level-1 nodes, in sheet order) and resolves
// ambiguous single letters by the group's sequence (PLAN §9.1):
//   - the group uses only one of roman/letter unambiguously → that one;
//   - it uses both → the nearest unambiguous sibling before (else after);
//   - neither → the reading under which the ambiguous segments count up by
//     one, preferring a sequence starting at 1 ("I." → roman, "C.", "D." →
//     letter). Unresolved ones are read as letters and returned for a warning.
func resolveKinds(group []*Node) (unresolved []*Node) {
	alpha := map[SegKind]bool{}
	var ambiguous []*Node
	for _, n := range group {
		n.Kind = n.ownKind
		switch n.ownKind {
		case SegRoman, SegLetter:
			alpha[n.ownKind] = true
		case SegAmbiguous:
			ambiguous = append(ambiguous, n)
		}
	}
	if len(ambiguous) == 0 {
		return nil
	}
	switch len(alpha) {
	case 1:
		for k := range alpha {
			for _, n := range ambiguous {
				n.Kind = k
			}
		}
	case 2:
		for i, n := range group {
			if n.ownKind == SegAmbiguous {
				n.Kind = nearestAlpha(group, i)
			}
		}
	default:
		segs := make([]string, len(ambiguous))
		for i, n := range ambiguous {
			segs[i] = lastSegment(n.Code)
		}
		roman, letter := counts(segs, romanValue), counts(segs, letterValue)
		if roman && letter { // e.g. a single "I." or "V.": prefer a sequence starting at 1
			roman, letter = romanValue(segs[0]) == 1, letterValue(segs[0]) == 1
		}
		kind := SegLetter
		switch {
		case roman && !letter:
			kind = SegRoman
		case !letter:
			unresolved = ambiguous
		}
		for _, n := range ambiguous {
			n.Kind = kind
		}
	}
	return unresolved
}

func nearestAlpha(group []*Node, i int) SegKind {
	for j := i - 1; j >= 0; j-- {
		if k := group[j].ownKind; k == SegRoman || k == SegLetter {
			return k
		}
	}
	for j := i + 1; j < len(group); j++ {
		if k := group[j].ownKind; k == SegRoman || k == SegLetter {
			return k
		}
	}
	return SegLetter
}

// counts reports whether the values of segs increase by exactly one each step.
func counts(segs []string, value func(string) int) bool {
	for i := 1; i < len(segs); i++ {
		if value(segs[i]) != value(segs[i-1])+1 {
			return false
		}
	}
	return true
}

func lastSegment(code string) string {
	return code[strings.LastIndex(code, ".")+1:]
}

// CodePattern is a custom code regex (config hierarchy.code_regex) that
// replaces the built-in code parser. It is matched against the whole label
// ("code text"; in split mode code cell + " " + text cell): the capture
// groups are the code segments, the group named "text" (else the last group)
// is the text. Empty segment groups are dropped.
type CodePattern struct {
	re   *regexp.Regexp
	text int // index of the text group
}

// NewCodePattern compiles expr; it needs a text group and at least one
// segment group.
func NewCodePattern(expr string) (*CodePattern, error) {
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, err
	}
	text := re.SubexpIndex("text")
	if text < 0 {
		text = re.NumSubexp()
	}
	if re.NumSubexp() < 2 || text == 0 {
		return nil, fmt.Errorf("code_regex %q needs at least one code segment group and a text group (the last one, or named text)", expr)
	}
	return &CodePattern{re: re, text: text}, nil
}

// String returns the expression.
func (p *CodePattern) String() string { return p.re.String() }

// Parse splits a label into code and text; ok is false when the label does
// not match (an unnumbered row with the whole label as text).
func (p *CodePattern) Parse(label string) (Code, string, bool) {
	label = collapseSpace(label)
	idx := p.re.FindStringSubmatchIndex(label)
	if idx == nil {
		return Code{}, label, false
	}
	var c Code
	for g := 1; g <= p.re.NumSubexp(); g++ {
		if g == p.text || idx[2*g] < 0 || idx[2*g] == idx[2*g+1] {
			continue
		}
		seg := label[idx[2*g]:idx[2*g+1]]
		k, ok := segKind(seg)
		if !ok {
			k = SegNumber // custom segment ("A1"): neutral, never ambiguous
		}
		c.Segments, c.Kinds = append(c.Segments, seg), append(c.Kinds, k)
	}
	if len(c.Segments) == 0 {
		return Code{}, label, false
	}
	text := ""
	if ts := idx[2*p.text]; ts >= 0 {
		text = collapseSpace(label[ts:idx[2*p.text+1]])
		c.Raw = strings.TrimSpace(label[idx[0]:ts]) // keeps a trailing dot: "1." → label "1. Text"
	}
	if c.Raw == "" {
		c.Raw = c.String()
	}
	return c, text, true
}
