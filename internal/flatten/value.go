package flatten

import (
	"errors"
	"regexp"
	"strings"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/model"
)

// ValueStatus says how a cell turned into value / value_raw.
type ValueStatus string

const (
	StatusNumber       ValueStatus = "number"        // cached number
	StatusNumberText   ValueStatus = "number_text"   // number stored as (formatted) text
	StatusEmpty        ValueStatus = "empty"         // empty cell → NULL
	StatusDash         ValueStatus = "dash"          // "-" / "–" → NULL (or 0)
	StatusText         ValueStatus = "text"          // non-numeric text ("n/a") → NULL + value_raw
	StatusError        ValueStatus = "error"         // Excel error value → NULL + value_raw; validation error
	StatusMissingCache ValueStatus = "missing_cache" // formula without cached value → NULL; validation warning
	StatusOverflow     ValueStatus = "overflow"      // beyond DECIMAL(38,4) → NULL + value_raw; validation error
)

// ValueOptions control number parsing (PLAN §4.4).
type ValueOptions struct {
	DashAsZero bool   // "-" / "–" become 0 instead of NULL
	Locale     string // separators of numbers stored as text: "de" (1.234,56, default) or "en" (1,234.56)
}

// DefaultValueOptions: dashes are NULL, German separators.
func DefaultValueOptions() ValueOptions { return ValueOptions{Locale: "de"} }

// CellValue is the value / value_raw pair of one output record.
type CellValue struct {
	Value  *model.Decimal // nil = NULL
	Raw    *string        // original text when the cell is not cleanly numeric
	Status ValueStatus
}

var dashes = map[string]bool{"-": true, "–": true, "—": true, "−": true}

// ParseCell turns a cell into value and value_raw: cached numbers exactly,
// numbers stored as text in their usual formats, dashes, empty cells, Excel
// errors and other text (PLAN §4.4).
func ParseCell(c excel.Cell, o ValueOptions) CellValue {
	switch c.Kind {
	case excel.KindEmpty:
		if c.MissingCache() {
			return CellValue{Status: StatusMissingCache}
		}
		return CellValue{Status: StatusEmpty}
	case excel.KindNumber:
		d, err := model.ParseDecimal(c.Value)
		if err != nil {
			return CellValue{Raw: model.Str(c.Value), Status: statusFor(err)}
		}
		return CellValue{Value: &d, Status: StatusNumber}
	case excel.KindError:
		return CellValue{Raw: model.Str(c.Value), Status: StatusError}
	case excel.KindString:
		return parseText(c.Value, o)
	default: // bool, date: no amount
		return CellValue{Raw: model.Str(c.Value), Status: StatusText}
	}
}

func statusFor(err error) ValueStatus {
	if errors.Is(err, model.ErrOverflow) {
		return StatusOverflow
	}
	return StatusText
}

func parseText(s string, o ValueOptions) CellValue {
	t := strings.TrimSpace(s)
	switch {
	case t == "":
		return CellValue{Status: StatusEmpty}
	case dashes[t]:
		cv := CellValue{Raw: model.Str(s), Status: StatusDash}
		if o.DashAsZero {
			zero := model.DecimalFromInt(0)
			cv.Value = &zero
		}
		return cv
	}
	canonical, ok := normalizeNumber(t, o.Locale)
	if !ok {
		return CellValue{Raw: model.Str(s), Status: StatusText}
	}
	d, err := model.ParseDecimal(canonical)
	if err != nil {
		return CellValue{Raw: model.Str(s), Status: statusFor(err)}
	}
	cv := CellValue{Value: &d, Status: StatusNumberText}
	if canonical != t {
		cv.Raw = model.Str(s) // keep the formatted original ("(1.234)", "1.234,56")
	}
	return cv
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

// normalizeNumber turns a number stored as text into canonical form for
// model.ParseDecimal: "1.234,56" → "1234.56", "(1.234)" → "-1234",
// "1.234-" (SAP trailing minus) → "-1234", "−5" → "-5", "1 234,5" → "1234.5".
// Separators: with both "." and "," the last one is the decimal separator;
// a separator used more than once groups thousands; a single separator
// followed by other than 3 digits is decimal; "1.234" / "1,234" follow locale.
func normalizeNumber(s, locale string) (string, bool) {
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
