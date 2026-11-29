package model

import (
	"regexp"
	"strings"
)

// dashes stand for "no amount" in number columns (PLAN §4.4).
var dashes = map[string]bool{"-": true, "–": true, "—": true, "−": true}

// IsDash reports whether s (trimmed) is a dash placeholder: "-", "–", "—", "−".
func IsDash(s string) bool { return dashes[strings.TrimSpace(s)] }

// LooksNumeric reports whether text is a number in one of the formats
// NormalizeNumber accepts ("1.234,56", "(1.234)", "1.234-", "1e3", …), in
// either locale — the test layout detection uses, so a column of amounts
// stored as text counts as a value column just as the value parser reads it.
func LooksNumeric(s string) bool {
	_, ok := NormalizeNumber(strings.TrimSpace(s), "de")
	return ok
}

var (
	plainRe = regexp.MustCompile(`^(\d+[.,]?\d*|[.,]\d+)$`)
	sciRe   = regexp.MustCompile(`^\d+(\.\d+)?[eE][+-]?\d+$`)
	// grouped[sep]: digits grouped in thousands by sep, at least one group ("1.234.567")
	grouped = map[string]*regexp.Regexp{
		".": regexp.MustCompile(`^\d{1,3}(?:\.\d{3})+$`),
		",": regexp.MustCompile(`^\d{1,3}(?:,\d{3})+$`),
	}
)

// NormalizeNumber turns a number stored as text into canonical form for
// model.ParseDecimal: "1.234,56" → "1234.56", "(1.234)" → "-1234",
// "1.234-" (SAP trailing minus) → "-1234", "−5" → "-5", "1 234,5" → "1234.5".
// Separators: with both "." and "," the last one is the decimal separator;
// a separator used more than once groups thousands; a single separator
// followed by other than 3 digits is decimal; "1.234" / "1,234" follow locale.
func NormalizeNumber(s, locale string) (string, bool) {
	neg := false
	switch {
	case strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")"):
		neg, s = true, strings.TrimSpace(s[1:len(s)-1])
	case strings.HasSuffix(s, "-"):
		neg, s = true, strings.TrimSpace(strings.TrimSuffix(s, "-"))
	}
	for _, m := range []string{"-", "−", "–"} {
		if strings.HasPrefix(s, m) {
			if neg {
				return "", false // "(-5)", "-5-"
			}
			neg, s = true, strings.TrimSpace(strings.TrimPrefix(s, m))
			break
		}
	}
	if strings.HasPrefix(s, "+") && !neg {
		s = strings.TrimSpace(s[1:])
	}
	s = strings.NewReplacer(" ", "", " ", "", " ", "", "'", "", "’", "").Replace(s)
	if s == "" {
		return "", false
	}
	var num string
	switch {
	case sciRe.MatchString(s):
		num = s
	case strings.Contains(s, ".") && strings.Contains(s, ","):
		dec := "."
		if strings.LastIndex(s, ",") > strings.LastIndex(s, ".") {
			dec = ","
		}
		thou := map[string]string{".": ",", ",": "."}[dec]
		intPart, frac, _ := strings.Cut(s, dec)
		if frac == "" || strings.ContainsAny(frac, ".,") || !grouped[thou].MatchString(intPart) {
			return "", false
		}
		num = strings.ReplaceAll(intPart, thou, "") + "." + frac
	default:
		sep := ""
		switch {
		case strings.Contains(s, "."):
			sep = "."
		case strings.Contains(s, ","):
			sep = ","
		}
		switch {
		case sep == "":
			if !plainRe.MatchString(s) {
				return "", false
			}
			num = s
		case strings.Count(s, sep) > 1: // thousands only: 1.234.567
			if !grouped[sep].MatchString(s) {
				return "", false
			}
			num = strings.ReplaceAll(s, sep, "")
		default:
			if !plainRe.MatchString(s) {
				return "", false
			}
			before, after, _ := strings.Cut(s, sep)
			thousands := len(after) == 3 && len(before) >= 1 && len(before) <= 3 &&
				(sep == "." && locale != "en" || sep == "," && locale == "en")
			if thousands {
				num = strings.ReplaceAll(s, sep, "")
			} else {
				num = strings.Replace(s, sep, ".", 1)
			}
		}
	}
	if neg {
		num = "-" + num
	}
	return num, true
}
