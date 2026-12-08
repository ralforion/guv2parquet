package layout

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/model"
)

// ColumnType classifies a value column (PLAN §2.2 column_type).
type ColumnType string

const (
	Entity         ColumnType = "entity"
	Consolidation  ColumnType = "consolidation"   // consolidation entries (KapKo, SchuKo, A und E, IC elimination)
	CorporateGroup ColumnType = "corporate_group" // the group: entities + consolidation (Gesamt, Konzern)
	Sum            ColumnType = "sum"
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
	Groups     []string // groups the entity belongs to (Overrides.GroupRows), in row order
}

// Warning is a layout finding that does not stop the conversion (reported by
// validation): e.g. an entity code that differs from the check row.
type Warning struct {
	Cell     string
	Entity   string
	Expected string
	Actual   string
	Message  string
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
	SkippedCols  []int // hidden columns left out because of SkipHidden
	EmptyCols    []int // spacer columns of a configured range: no header, no name, no value
	EndCol       int   // last value column found by Overrides.EndAt; 0 = not used
	Warnings     []Warning
	EndedBy      string // what ended the data area: "marker row N", "N empty rows", "end of sheet", "config"

	codes func(string) (bool, bool) // code test; nil = looksLikeCode
}

func (l *Layout) looksLikeCode(s string) (codeOnly, codeText bool) {
	if l.codes != nil {
		return l.codes(s)
	}
	return looksLikeCode(s)
}

// Detection errors.
var (
	ErrContract       = errors.New("sheet does not match the config")
	ErrNoCodeColumn   = errors.New("no column with position codes found")
	ErrNoHeaderRow    = errors.New("no header row found above the first position code")
	ErrNoValueColumns = errors.New("no value columns found")
	ErrNoEndColumn    = errors.New("end column not found")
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
	// Consolidation entries of a "Spaltenreport" are eliminations, too:
	// Kapital-, Schulden-, Aufwands- und Ertragskonsolidierung (KapKo, SchuKo, A und E).
	consolidationRe  = regexp.MustCompile(`(?i)(^|[^\pL])(elim|konsolidierung|consolidation adj|kapko|schuko|kapitalkons|schuldenkons|aufwands-?\s*und\s*ertragskons|a\s*(und|&|\+)\s*e($|[^\pL]))`)
	corporateGroupRe = regexp.MustCompile(`(?i)(^|[^\pL])(gesamt|konzern|total|consolidated|group)`)
	sumRe            = regexp.MustCompile(`(?i)(^|[^\pL])((zwischen)?summe|sum($|[^\pL]))`)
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

// ClassifyColumn derives the column type from the header text. Consolidation
// wins over corporate_group ("Konzern-Eliminierung"), corporate_group over sum.
func ClassifyColumn(header string) ColumnType {
	switch {
	case consolidationRe.MatchString(header):
		return Consolidation
	case corporateGroupRe.MatchString(header):
		return CorporateGroup
	case sumRe.MatchString(header):
		return Sum
	default:
		return Entity
	}
}

// DefaultEmptyRowsEnd is the number of consecutive empty rows that ends the
// data area (config data.empty_rows_end).
const DefaultEmptyRowsEnd = 3

// TypeRule assigns a column type to headers matching Pattern (config
// columns.types); rules are tried in order before the built-in classification.
type TypeRule struct {
	Pattern *regexp.Regexp
	Type    ColumnType
}

// ExpectedHeader is a contract entry: the header text the column must have,
// and optionally its fixed column type.
type ExpectedHeader struct {
	Col    int
	Header string
	Name   string     // expected text in the name row; "" = not checked
	Type   ColumnType // "" = classify
}

// Overrides replace detection steps (PLAN §4.1); zero fields are detected.
type Overrides struct {
	HeaderRow, NameRow int       // header row with the entity codes; optional row with entity names
	FirstRow, LastRow  int       // data rows
	Mode               LabelMode // "" = detect / derived from the columns
	CodeCol, TextCol   int       // label columns (TextCol 0 = CodeCol)
	FromCol, ToCol     int       // value column range; every column in it is a value column (ToCol 0 = to the last used column)
	// EndAt ends the value columns at the first column whose header or name
	// is this text (case-insensitive), that column included; not found is an
	// error (config columns.end_at). "" = no end column.
	EndAt         string
	Skip          []string // header texts of columns to ignore (case-insensitive)
	Types         []TypeRule
	Expect        []ExpectedHeader // contract: a changed export fails instead of being read differently
	SkipHidden    bool             // hidden value columns are no value columns (config data.skip_hidden)
	LastRowMarker *regexp.Regexp   // a label matching it ends the data area, the row itself excluded (data.last_row_marker)
	EmptyRowsEnd  int              // consecutive empty rows that end the data area; 0 = DefaultEmptyRowsEnd
	// Codes replaces the built-in code test (config code_regex): code alone,
	// or code followed by text. nil = built-in shapes.
	Codes func(label string) (codeOnly, codeText bool)
	// CheckRow is a second row with the entity codes (header.entity_code_check_row):
	// a different code there is a warning. 0 = none.
	CheckRow int
	// GroupRows are rows flagging group membership per entity column
	// (header.group_rows): the row's label names the group, a cell with 1 / x
	// marks a member.
	GroupRows []int
	// EndScanFrom is where last_row: auto starts looking for the end of the
	// data (the first row of the last statement); 0 = FirstRow.
	EndScanFrom int
}

// Detect finds the header row, label columns, value columns and data rows.
func Detect(s *excel.Sheet) (*Layout, error) { return DetectWith(s, Overrides{}) }

// DetectWith detects the layout, using ov wherever it is set.
func DetectWith(s *excel.Sheet, ov Overrides) (*Layout, error) {
	l := &Layout{Sheet: s.Name, codes: ov.Codes}
	fail := func(err error) (*Layout, error) { return nil, fmt.Errorf("sheet %q: %w", s.Name, err) }
	if ov.CodeCol > 0 {
		l.CodeCol, l.TextCol = ov.CodeCol, ov.TextCol
		if l.TextCol == 0 {
			l.TextCol = l.CodeCol
		}
		l.LabelMode = Combined
		if l.TextCol != l.CodeCol {
			l.LabelMode = Split
		}
	} else if err := l.detectLabels(s); err != nil {
		return fail(err)
	}
	if ov.Mode != "" {
		l.LabelMode = ov.Mode
	}
	if ov.HeaderRow > 0 {
		l.HeaderRow = ov.HeaderRow
	} else if err := l.detectHeader(s); err != nil {
		return fail(err)
	}
	l.detectDataRows(s, ov)
	if ov.FirstRow > 0 {
		l.FirstDataRow = ov.FirstRow
	}
	if ov.LastRow > 0 {
		l.LastDataRow, l.EndedBy = ov.LastRow, "config"
	}
	if l.FirstDataRow == 0 || l.LastDataRow < l.FirstDataRow {
		return fail(fmt.Errorf("%w: no data rows below header row %d", ErrNoValueColumns, l.HeaderRow))
	}
	if err := l.detectValueCols(s, ov); err != nil {
		return fail(err)
	}
	for _, e := range ov.Expect {
		got := strings.Join(strings.Fields(s.Resolved(l.HeaderRow, e.Col).Value), " ")
		if !strings.EqualFold(got, strings.Join(strings.Fields(e.Header), " ")) {
			return fail(fmt.Errorf("%w: column %s header is %q, config expects %q", ErrContract, colLetter(e.Col), got, e.Header))
		}
		if e.Name != "" && ov.NameRow > 0 {
			if got := strings.Join(strings.Fields(s.Resolved(ov.NameRow, e.Col).Value), " "); !strings.EqualFold(got, strings.Join(strings.Fields(e.Name), " ")) {
				return fail(fmt.Errorf("%w: column %s name is %q, config expects %q", ErrContract, colLetter(e.Col), got, e.Name))
			}
		}
	}
	return l, nil
}

func colLetter(col int) string {
	name, err := excelize.ColumnNumberToName(col)
	if err != nil {
		return fmt.Sprint(col)
	}
	return name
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
			o, t := l.looksLikeCode(c.Value)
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
			if o, _ := l.looksLikeCode(s.Cell(row, best).Value); o && s.Cell(row, col).Kind == excel.KindString {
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
	o, t := l.looksLikeCode(c.Value)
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

// rowHasValues reports whether the row holds a value cell (isValueCell) or a
// dash placeholder ("-": an amount shown as none, NULL or 0 in the output)
// right of the label columns — so a final total shown as "-" is no footnote.
func (l *Layout) rowHasValues(s *excel.Sheet, row int) bool {
	for col := l.labelCols() + 1; col <= s.MaxCol; col++ {
		if c := s.Cell(row, col); isValueCell(c) || (c.Kind == excel.KindString && model.IsDash(c.Value)) {
			return true
		}
	}
	return false
}

// isValueCell: a number, a formula, an Excel error, or an amount stored as
// text in a format the value parser reads ("100", "1.234,56", "(500)",
// "1.234-") — so text amounts are detected exactly as they are converted.
func isValueCell(c excel.Cell) bool {
	return c.Kind == excel.KindNumber || c.Kind == excel.KindError || c.IsFormula() ||
		(c.Kind == excel.KindString && model.LooksNumeric(c.Value))
}

// isTextCell is text that is no amount; dashes ("-", "–") are placeholders
// for "no amount" and count as neither.
func isTextCell(c excel.Cell) bool {
	return c.Kind == excel.KindString && !model.LooksNumeric(c.Value) && !model.IsDash(c.Value) && strings.TrimSpace(c.Value) != ""
}

func (l *Layout) rowHasLabel(s *excel.Sheet, row int) bool {
	return strings.TrimSpace(s.Cell(row, l.CodeCol).Value) != "" || strings.TrimSpace(s.Cell(row, l.TextCol).Value) != ""
}

// detectDataRows: data starts at the first row below the header with a code
// or with label + values, and ends at the last such row before a run of
// EmptyRowsEnd empty rows, before a row whose label matches LastRowMarker
// (e.g. "Quelle: SAP"), or at the end of the sheet.
func (l *Layout) detectDataRows(s *excel.Sheet, ov Overrides) {
	isData := func(row int) bool {
		return l.isCodeRow(s, row) || (l.rowHasLabel(s, row) && l.rowHasValues(s, row))
	}
	limit := ov.EmptyRowsEnd
	if limit <= 0 {
		limit = DefaultEmptyRowsEnd
	}
	l.EndedBy = "end of sheet"
	empty := 0
	for row := max(l.HeaderRow+1, ov.FirstRow, ov.EndScanFrom); row <= s.MaxRow; row++ {
		if l.FirstDataRow != 0 && ov.LastRowMarker != nil && l.labelMatches(s, row, ov.LastRowMarker) {
			l.EndedBy = fmt.Sprintf("marker row %d", row)
			return
		}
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
		if empty >= limit {
			l.EndedBy = fmt.Sprintf("%d empty rows", limit)
			return
		}
	}
}

func (l *Layout) labelMatches(s *excel.Sheet, row int, re *regexp.Regexp) bool {
	for _, col := range []int{l.CodeCol, l.TextCol} {
		if v := strings.TrimSpace(s.Cell(row, col).Value); v != "" && re.MatchString(v) {
			return true
		}
	}
	return false
}

// detectValueCols keeps every column right of the labels whose data rows hold
// more value cells (numbers, formulas, errors, amounts as text) than text cells — or every
// column of the configured range. Skipped headers are dropped; type rules
// come before the built-in classification; a name row supplies entity names.
func (l *Layout) detectValueCols(s *excel.Sheet, ov Overrides) error {
	from, to := l.labelCols()+1, s.MaxCol
	if ov.FromCol > 0 {
		from, to = ov.FromCol, ov.ToCol
		if to == 0 || to > s.MaxCol { // open range "D:", or beyond the used columns
			to = s.MaxCol
		}
	}
	if ov.EndAt != "" {
		end := l.findEndCol(s, from, to, ov)
		if end == 0 {
			return fmt.Errorf("%w: no column from %s on has the header or name %q (columns.end_at)", ErrNoEndColumn, colLetter(from), ov.EndAt)
		}
		to, l.EndCol = end, end
	}
	for col := from; col <= to; col++ {
		if ov.SkipHidden && s.ColHidden(col) {
			l.SkippedCols = append(l.SkippedCols, col)
			continue
		}
		if ov.FromCol == 0 {
			values, texts := 0, 0
			for row := l.FirstDataRow; row >= 1 && row <= l.LastDataRow; row++ {
				c := s.Cell(row, col)
				switch {
				case isValueCell(c):
					values++
				case isTextCell(c):
					texts++
				}
			}
			if values == 0 || values < texts {
				continue
			}
		}
		header := strings.Join(strings.Fields(s.Resolved(l.HeaderRow, col).Value), " ")
		rowName := ""
		if ov.NameRow > 0 {
			rowName = strings.Join(strings.Fields(s.Resolved(ov.NameRow, col).Value), " ")
		}
		// columns.skip and columns.types match the header or the name row
		// (consolidation columns often have a name but no code)
		texts := []string{header}
		if rowName != "" {
			texts = []string{rowName}
			if header != "" {
				texts = []string{header, rowName}
			}
		}
		if skipped(texts, ov.Skip) {
			continue
		}
		if ov.FromCol > 0 && header == "" && rowName == "" && !l.hasValueCell(s, col) {
			l.EmptyCols = append(l.EmptyCols, col) // spacer column inside the configured range
			continue
		}
		code, name := ParseHeader(header)
		if rowName != "" {
			name = rowName
		}
		if code == "" { // no code in the header row: the name identifies the column
			code = name
		}
		letter, err := excelize.ColumnNumberToName(col)
		if err != nil {
			return fmt.Errorf("column %d: %w", col, err)
		}
		typ := ClassifyColumn(header)
		if header == "" { // a total or consolidation column without code: its name tells
			typ = ClassifyColumn(rowName)
		}
	rules:
		for _, r := range ov.Types {
			for _, t := range texts {
				if r.Pattern.MatchString(t) {
					typ = r.Type
					break rules
				}
			}
		}
		for _, e := range ov.Expect {
			if e.Col == col && e.Type != "" {
				typ = e.Type
			}
		}
		l.ValueCols = append(l.ValueCols, ValueColumn{Col: col, Letter: letter, Header: header, EntityCode: code, EntityName: name, Type: typ})
	}
	if len(l.ValueCols) == 0 {
		return ErrNoValueColumns
	}
	l.readGroups(s, ov.GroupRows)
	l.checkCodes(s, ov.CheckRow)
	return nil
}

// findEndCol returns the first column in from..to whose header (or name row
// text) is ov.EndAt, case-insensitive with spaces normalised; 0 if none.
func (l *Layout) findEndCol(s *excel.Sheet, from, to int, ov Overrides) int {
	want := strings.Join(strings.Fields(ov.EndAt), " ")
	for col := from; col <= to; col++ {
		for _, row := range []int{l.HeaderRow, ov.NameRow} {
			if row > 0 && strings.EqualFold(strings.Join(strings.Fields(s.Resolved(row, col).Value), " "), want) {
				return col
			}
		}
	}
	return 0
}

// hasValueCell: a value cell in the column's data rows.
func (l *Layout) hasValueCell(s *excel.Sheet, col int) bool {
	for row := l.FirstDataRow; row >= 1 && row <= l.LastDataRow; row++ {
		if isValueCell(s.Cell(row, col)) {
			return true
		}
	}
	return false
}

// groupFlagRe is the membership note after a group name: "Teilkonzern Nord = 1".
var groupFlagRe = regexp.MustCompile(`(?i)\s*=\s*(1|x|ja|yes|true)?\s*$`)

// readGroups sets the groups of every value column: per group row, the group
// name is the first text left of the value columns (without "= 1"), and a
// member cell holds a non-zero number or x / ja / yes / true.
func (l *Layout) readGroups(s *excel.Sheet, rows []int) {
	for _, row := range rows {
		name := ""
		for col := 1; col < l.ValueCols[0].Col && name == ""; col++ {
			name = groupFlagRe.ReplaceAllString(strings.Join(strings.Fields(s.Resolved(row, col).Value), " "), "")
		}
		if name == "" {
			name = fmt.Sprintf("row %d", row)
		}
		for i := range l.ValueCols {
			if isMember(s.Cell(row, l.ValueCols[i].Col)) {
				l.ValueCols[i].Groups = append(l.ValueCols[i].Groups, name)
			}
		}
	}
}

func isMember(c excel.Cell) bool {
	v := strings.ToLower(strings.TrimSpace(c.Value))
	switch v {
	case "", "0", "-":
		return false
	case "x", "ja", "yes", "true", "wahr":
		return true
	}
	if n, ok := model.NormalizeNumber(v, "de"); ok {
		if d, err := model.ParseDecimal(n); err == nil {
			return d.Sign() != 0
		}
	}
	return false
}

// checkCodes compares every entity code with the check row: a different
// non-empty code there is a warning (e.g. a renamed company code).
func (l *Layout) checkCodes(s *excel.Sheet, row int) {
	if row <= 0 {
		return
	}
	for _, vc := range l.ValueCols {
		got := strings.Join(strings.Fields(s.Resolved(row, vc.Col).Value), " ")
		if got == "" || vc.Type != Entity || sameCode(got, vc.EntityCode) {
			continue
		}
		l.Warnings = append(l.Warnings, Warning{Cell: vc.Letter + fmt.Sprint(row), Entity: vc.EntityCode, Expected: vc.EntityCode, Actual: got,
			Message: fmt.Sprintf("entity code %q in row %d differs from %q in header row %d (entity_code_check_row)", got, row, vc.EntityCode, l.HeaderRow)})
	}
}

// sameCode compares entity codes case-insensitively; numeric codes by value,
// since a code typed as number loses its leading zeros ("0700" = 700).
func sameCode(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	digits := func(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }
	return digits(a) && digits(b) && strings.TrimLeft(a, "0") == strings.TrimLeft(b, "0")
}

// skipped: one of the column's texts (header, name) is in the skip list.
func skipped(texts []string, skip []string) bool {
	for _, s := range skip {
		for _, t := range texts {
			if strings.EqualFold(t, strings.Join(strings.Fields(s), " ")) {
				return true
			}
		}
	}
	return false
}
