package hierarchy

import (
	"regexp"
	"strings"
)

// Code is a parsed position code such as "2.1.3".
type Code struct {
	Raw      string   // as written in the sheet, trimmed: "1.", "2.1"
	Segments []string // "2", "1", "3"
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

var (
	codeRe      = regexp.MustCompile(`^\d+(?:\.\d+)*\.?$`)
	codeLabelRe = regexp.MustCompile(`^\s*(\d+(?:\.\d+)*\.?)\s+(.*?)\s*$`)
)

// ParseCode parses a numeric position code: "1." → 1, "2.1" → 2.1. Any number
// of segments is accepted here; the tree builder enforces the level limit.
func ParseCode(s string) (Code, bool) {
	s = strings.TrimSpace(s)
	if !codeRe.MatchString(s) {
		return Code{}, false
	}
	return Code{Raw: s, Segments: strings.Split(strings.TrimSuffix(s, "."), ".")}, true
}

// SplitLabel splits a combined label "2.1.3 Fremdbezug" into its code and text.
// A label without a leading code returns ok = false and the trimmed text.
func SplitLabel(s string) (code Code, text string, ok bool) {
	if m := codeLabelRe.FindStringSubmatch(s); m != nil {
		if c, ok := ParseCode(m[1]); ok {
			return c, collapseSpace(m[2]), true
		}
	}
	if c, ok := ParseCode(s); ok { // code without text
		return c, "", true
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
