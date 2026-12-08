package flatten

import (
	"errors"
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
	StatusOverflow     ValueStatus = "overflow"      // beyond DECIMAL(38,2) → NULL + value_raw; validation error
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
		shift := 0
		if c.Style.Percent { // as Excel shows it: 0.4524 formatted 0.00% → 45.24
			shift = 2
		}
		d, err := model.ParseDecimalShifted(c.Value, shift)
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
	case model.IsDash(t):
		cv := CellValue{Raw: model.Str(s), Status: StatusDash}
		if o.DashAsZero {
			zero := model.DecimalFromInt(0)
			cv.Value = &zero
		}
		return cv
	}
	canonical, ok := model.NormalizeNumber(t, o.Locale)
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
