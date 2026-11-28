package layout

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
)

// ColumnType classifies a value column (PLAN §2.2 column_type).
type ColumnType string

const (
	Entity       ColumnType = "entity"
	Elimination  ColumnType = "elimination"
	Consolidated ColumnType = "consolidated"
	Sum          ColumnType = "sum"
)

// LabelMode says whether code and text share one cell or sit in two columns.
type LabelMode string

const (
	Combined LabelMode = "combined" // "2.1.3 Text" in one cell
	Split    LabelMode = "split"    // code column + text column
)

// ValueColumn is one column holding values per entity (or a total column).
type ValueColumn struct {
	Col        int    // 1-based column index
	Letter     string // column letter, e.g. "C"
	Header     string // header text (merged header cells resolved)
	EntityCode string // code in parentheses, leading code token, or the whole header
	EntityName string // header without the code; "" if none
	Type       ColumnType
}

// Layout is the detected structure of a GuV sheet. Rows and columns are 1-based.
type Layout struct {
	Sheet        string
	HeaderRow    int
	FirstDataRow int
	LastDataRow  int
	LabelMode    LabelMode
	CodeCol      int
	TextCol      int // == CodeCol in combined mode
	ValueCols    []ValueColumn
}

// Detection errors.
var (
	ErrNoCodeColumn   = errors.New("no column with position codes found")
	ErrNoHeaderRow    = errors.New("no header row found above the first position code")
	ErrNoValueColumns = errors.New("no value columns found")
)

// codeSeg is one code segment: up to 3 digits, a Roman numeral (upper or
// lower case) or a single letter. hierarchy.ParseCode does the exact parsing.
const codeSeg = `(?:\d{1,3}|[IVXLCDM]{1,6}|[ivxlcdm]{1,6}|[A-Za-z])`

var (
	codeOnlyRe  = regexp.MustCompile(`^\s*(` + codeSeg + `(?:\.` + codeSeg + `){0,3}\.?)\s*$`)
	codeTextRe  = regexp.MustCompile(`^\s*(` + codeSeg + `(?:\.` + codeSeg + `){0,3}\.?)\s+\S`)
	hasDigitRe  = regexp.MustCompile(`\d`)
	parenCodeRe = regexp.MustCompile(`^\s*(.*?)\s*[(\[]\s*([^()\[\]]+?)\s*[)\]]\s*$`)
	leadCodeRe  = regexp.MustCompile(`^\s*([A-Za-z]{0,4}\d[\w.\-/]*)(?:\s*[-–:]\s*|\s+)(.+?)\s*$`)

	// Word starts only ("Preliminary" is no elimination); German compounds
	// ("Gesamtsumme", "Konzernwert") still match as prefixes.
	eliminationRe  = regexp.MustCompile(`(?i)(^|[^\pL])(elim|konsolidierung|consolidation adj)`)
	consolidatedRe = regexp.MustCompile(`(?i)(^|[^\pL])(gesamt|konzern|total|consolidated|group)`)
	sumRe          = regexp.MustCompile(`(?i)(^|[^\pL])((zwischen)?summe|sum($|[^\pL]))`)
)

// looksLikeCode reports whether s is a position code alone ("1.", "2.1", "IV.")
// and whether it is a code followed by text ("2.1 Umsatz"). A code without any
// digit must end with a dot so plain words like "EBIT" or "CD" don't count.
func looksLikeCode(s string) (codeOnly, codeText bool) {
	if m := codeOnlyRe.FindStringSubmatch(s); m != nil {
		return validCode(m[1]), false
	}
	if m := codeTextRe.FindStringSubmatch(s); m != nil {
		return false, validCode(m[1])
	}
	return false, false
}

func validCode(code string) bool {
	return hasDigitRe.MatchString(code) || strings.HasSuffix(code, ".")
}

// ParseHeader splits a column header into entity code and name:
// "BU 1 Industrie (PC 1000)" → ("PC 1000", "BU 1 Industrie"),
// "1000 Musterfirma GmbH" → ("1000", "Musterfirma GmbH"), "Gesamt" → ("Gesamt", "").
func ParseHeader(h string) (code, name string) {
	h = strings.Join(strings.Fields(h), " ")
	if m := parenCodeRe.FindStringSubmatch(h); m != nil {
		return m[2], m[1]
	}
	if m := leadCodeRe.FindStringSubmatch(h); m != nil {
		return m[1], m[2]
	}
	return h, ""
}

// ClassifyColumn derives the column type from the header text. Elimination
// wins over consolidated ("Konzern-Eliminierung"), consolidated over sum.
func ClassifyColumn(header string) ColumnType {
	switch {
	case eliminationRe.MatchString(header):
		return Elimination
	case consolidatedRe.MatchString(header):
		return Consolidated
	case sumRe.MatchString(header):
		return Sum
	default:
		return Entity
	}
}

// maxEmptyRun is the number of consecutive empty rows that ends the data area.
const maxEmptyRun = 3

// Detect finds the header row, label columns, value columns and data rows.
func Detect(s *excel.Sheet) (*Layout, error) {
	l := &Layout{Sheet: s.Name}
	if err := l.detectLabels(s); err != nil {
		return nil, fmt.Errorf("sheet %q: %w", s.Name, err)
	}
	if err := l.detectHeader(s); err != nil {
		return nil, fmt.Errorf("sheet %q: %w", s.Name, err)
	}
	l.detectDataRows(s)
	if err := l.detectValueCols(s); err != nil {
		return nil, fmt.Errorf("sheet %q: %w", s.Name, err)
	}
	return l, nil
}

// detectLabels picks the column with the most code cells; ties go left.
func (l *Layout) detectLabels(s *excel.Sheet) error {
	best, bestOnly, bestText := 0, 0, 0
	for col := 1; col <= s.MaxCol; col++ {
		only, text := 0, 0
		for row := 1; row <= s.MaxRow; row++ {
			c := s.Cell(row, col)
			if c.Kind != excel.KindString {
				continue
			}
			o, t := looksLikeCode(c.Value)
			if o {
				only++
			}
			if t {
				text++
			}
		}
		if only+text > bestOnly+bestText {
			best, bestOnly, bestText = col, only, text
		}
	}
	if best == 0 || bestOnly+bestText < 2 {
		return ErrNoCodeColumn
	}
	l.CodeCol, l.TextCol, l.LabelMode = best, best, Combined
	if bestOnly < bestText {
		return nil
	}
	l.LabelMode = Split
	// text column: the column right of the code column with text in most code rows
	bestCount := 0
	for col := best + 1; col <= s.MaxCol; col++ {
		n := 0
		for row := 1; row <= s.MaxRow; row++ {
			if o, _ := looksLikeCode(s.Cell(row, best).Value); o && s.Cell(row, col).Kind == excel.KindString {
				n++
			}
		}
		if n > bestCount {
			l.TextCol, bestCount = col, n
		}
	}
	if bestCount == 0 {
		l.TextCol = best // codes without text; the code doubles as label
	}
	return nil
}

func (l *Layout) labelCols() int { return max(l.CodeCol, l.TextCol) }

func (l *Layout) isCodeRow(s *excel.Sheet, row int) bool {
	c := s.Cell(row, l.CodeCol)
	if c.Kind != excel.KindString {
		return false
	}
	o, t := looksLikeCode(c.Value)
	return o || t
}

// detectHeader picks, above the first code row, the row with the most text
// cells right of the label columns; ties go to the row closest to the data.
func (l *Layout) detectHeader(s *excel.Sheet) error {
	firstCode := 0
	for row := 1; row <= s.MaxRow && firstCode == 0; row++ {
		if l.isCodeRow(s, row) {
			firstCode = row
		}
	}
	bestScore := 0
	for row := 1; row < firstCode; row++ {
		score := 0
		for col := l.labelCols() + 1; col <= s.MaxCol; col++ {
			if c := s.Resolved(row, col); c.Kind == excel.KindString && strings.TrimSpace(c.Value) != "" {
				score++
			}
		}
		if score > 0 && score >= bestScore {
			l.HeaderRow, bestScore = row, score
		}
	}
	if l.HeaderRow == 0 {
		return ErrNoHeaderRow
	}
	return nil
}

// rowHasValues reports whether the row holds a number, formula or error value
// right of the label columns.
func (l *Layout) rowHasValues(s *excel.Sheet, row int) bool {
	for col := l.labelCols() + 1; col <= s.MaxCol; col++ {
		if isValueCell(s.Cell(row, col)) {
			return true
		}
	}
	return false
}

func isValueCell(c excel.Cell) bool {
	return c.Kind == excel.KindNumber || c.Kind == excel.KindError || c.IsFormula()
}

func (l *Layout) rowHasLabel(s *excel.Sheet, row int) bool {
	return strings.TrimSpace(s.Cell(row, l.CodeCol).Value) != "" || strings.TrimSpace(s.Cell(row, l.TextCol).Value) != ""
}

// detectDataRows: data starts at the first row below the header with a code
// or with label + values, and ends at the last such row before a run of
// maxEmptyRun empty rows (or the end of the sheet).
func (l *Layout) detectDataRows(s *excel.Sheet) {
	isData := func(row int) bool {
		return l.isCodeRow(s, row) || (l.rowHasLabel(s, row) && l.rowHasValues(s, row))
	}
	empty := 0
	for row := l.HeaderRow + 1; row <= s.MaxRow; row++ {
		switch {
		case isData(row):
			if l.FirstDataRow == 0 {
				l.FirstDataRow = row
			}
			l.LastDataRow, empty = row, 0
		case l.FirstDataRow != 0 && !l.rowHasLabel(s, row) && !l.rowHasValues(s, row):
			empty++
		case l.FirstDataRow != 0:
			empty = 0 // label without values (e.g. calc total caption): keep scanning
		}
		if empty >= maxEmptyRun {
			return
		}
	}
}

// detectValueCols keeps every column right of the labels whose data rows hold
// more value cells (numbers, formulas, errors) than text cells.
func (l *Layout) detectValueCols(s *excel.Sheet) error {
	for col := l.labelCols() + 1; col <= s.MaxCol; col++ {
		values, texts := 0, 0
		for row := l.FirstDataRow; row >= 1 && row <= l.LastDataRow; row++ {
			c := s.Cell(row, col)
			switch {
			case isValueCell(c):
				values++
			case c.Kind == excel.KindString:
				texts++
			}
		}
		if values == 0 || values < texts {
			continue
		}
		header := strings.Join(strings.Fields(s.Resolved(l.HeaderRow, col).Value), " ")
		code, name := ParseHeader(header)
		letter, err := excelize.ColumnNumberToName(col)
		if err != nil {
			return fmt.Errorf("column %d: %w", col, err)
		}
		l.ValueCols = append(l.ValueCols, ValueColumn{
			Col: col, Letter: letter, Header: header, EntityCode: code, EntityName: name, Type: ClassifyColumn(header),
		})
	}
	if len(l.ValueCols) == 0 {
		return ErrNoValueColumns
	}
	return nil
}
