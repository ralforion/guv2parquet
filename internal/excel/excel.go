package excel

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// Kind is the data type of a cell's cached value.
type Kind int

const (
	KindEmpty  Kind = iota // no cached value
	KindNumber             // numeric value (also numeric formula results)
	KindString             // text
	KindBool               // boolean (t="b")
	KindDate               // ISO date value (t="d")
	KindError              // Excel error value such as #REF! or #DIV/0!
)

var kindNames = [...]string{"empty", "number", "string", "bool", "date", "error"}

func (k Kind) String() string {
	if k < 0 || int(k) >= len(kindNames) {
		return fmt.Sprintf("Kind(%d)", int(k))
	}
	return kindNames[k]
}

// errorLiterals are the Excel error values; a cell holding one of them is
// KindError regardless of the storage type (values pasted as text keep them).
var errorLiterals = map[string]bool{
	"#NULL!": true, "#DIV/0!": true, "#VALUE!": true, "#REF!": true, "#NAME?": true,
	"#NUM!": true, "#N/A": true, "#GETTING_DATA": true, "#SPILL!": true, "#CALC!": true,
	"#FIELD!": true, "#BLOCKED!": true, "#CONNECT!": true, "#BUSY!": true, "#UNKNOWN!": true,
}

// ColumnName returns the column letters for a 1-based index (3 → "C");
// "" for an invalid index.
func ColumnName(col int) string {
	name, err := excelize.ColumnNumberToName(col)
	if err != nil {
		return ""
	}
	return name
}

// IsErrorValue reports whether s is an Excel error literal like "#REF!".
func IsErrorValue(s string) bool { return errorLiterals[strings.TrimSpace(s)] }

// Borders holds the line style of each cell edge: "" (none), "thin", "medium",
// "double", "thick", ... (OOXML ST_BorderStyle names).
type Borders struct {
	Left, Right, Top, Bottom string
}

// Style is the subset of cell formatting relevant for layout detection,
// footer-total signals (§4.3) and manual-correction detection (§5).
type Style struct {
	Bold      bool
	Italic    bool
	Underline string // "", "single", "double", "singleAccounting", "doubleAccounting"
	FontColor string // RRGGBB upper-case; "" = automatic
	FillColor string // RRGGBB upper-case of the pattern/gradient fill; "" = no fill
	Indent    int    // alignment indent level
	Border    Borders
	NumFmt    int  // built-in number format id
	Percent   bool // the number format shows a percentage ("0%", "0.00%", "#,##0.0 %"): Excel shows the value × 100
}

// Cell is one worksheet cell. Row and Col are 1-based.
type Cell struct {
	Row, Col int
	Ref      string // A1-style reference, e.g. "C2"
	Value    string // cached raw value as stored in the file (unformatted)
	Display  string // value formatted with the cell's number format
	Formula  string // formula text without the leading '='; "" for constants
	Kind     Kind
	Style    Style
	Comment  string // text of the cell comment/note
}

// IsFormula reports whether the cell contains a formula.
func (c Cell) IsFormula() bool { return c.Formula != "" }

// MissingCache reports a formula cell without a cached result, i.e. the file
// was not saved by Excel after the formula was entered (§4.4).
func (c Cell) MissingCache() bool { return c.Formula != "" && c.Value == "" }

// Number returns the cached numeric value of a KindNumber cell.
func (c Cell) Number() (float64, bool) {
	if c.Kind != KindNumber {
		return 0, false
	}
	v, err := strconv.ParseFloat(c.Value, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// MergedRange is a merged cell area; its value lives in the top-left cell.
type MergedRange struct {
	Ref                string // e.g. "C1:E1"
	StartRow, StartCol int
	EndRow, EndCol     int
}

// Contains reports whether (row, col) lies inside the range.
func (m MergedRange) Contains(row, col int) bool {
	return row >= m.StartRow && row <= m.EndRow && col >= m.StartCol && col <= m.EndCol
}

// Sheet is a fully loaded worksheet.
type Sheet struct {
	Name   string
	MaxRow int // last used row (1-based); 0 for an empty sheet
	MaxCol int // last used column (1-based)
	Merged []MergedRange

	cells      [][]Cell // [row-1][col-1]; each row only up to its last stored cell
	hiddenRows map[int]bool
	hiddenCols map[int]bool
}

// Cell returns the cell at (row, col), 1-based. Cells outside the used range
// are returned as empty cells with Row, Col and Ref set.
func (s *Sheet) Cell(row, col int) Cell {
	if row >= 1 && row <= len(s.cells) && col >= 1 && col <= len(s.cells[row-1]) {
		return s.cells[row-1][col-1]
	}
	ref, _ := excelize.CoordinatesToCellName(max(col, 1), max(row, 1))
	return Cell{Row: row, Col: col, Ref: ref}
}

// MergedAt returns the merged range covering (row, col), if any.
func (s *Sheet) MergedAt(row, col int) (MergedRange, bool) {
	for _, m := range s.Merged {
		if m.Contains(row, col) {
			return m, true
		}
	}
	return MergedRange{}, false
}

// Resolved returns the cell at (row, col), or the top-left cell of the merged
// range covering it, so a header spanning several columns is propagated.
func (s *Sheet) Resolved(row, col int) Cell {
	if m, ok := s.MergedAt(row, col); ok {
		return s.Cell(m.StartRow, m.StartCol)
	}
	return s.Cell(row, col)
}

// RowHidden reports whether the 1-based row is hidden.
func (s *Sheet) RowHidden(row int) bool { return s.hiddenRows[row] }

// ColHidden reports whether the 1-based column is hidden.
func (s *Sheet) ColHidden(col int) bool { return s.hiddenCols[col] }

// Workbook is an open .xlsx file.
type Workbook struct {
	Path string
	f    *excelize.File
}

// Open opens the workbook at path. Call Close when done.
func Open(path string) (*Workbook, error) {
	f, err := excelize.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("open workbook %s: %w", path, err)
	}
	return &Workbook{Path: path, f: f}, nil
}

// Close releases the workbook.
func (w *Workbook) Close() error { return w.f.Close() }

// SheetNames returns the sheet names in workbook order.
func (w *Workbook) SheetNames() []string { return w.f.GetSheetList() }

// ErrSheetNotFound is returned when a requested sheet does not exist.
var ErrSheetNotFound = errors.New("sheet not found")

// ReadSheet loads all cells of the named sheet; "" selects the first sheet.
func (w *Workbook) ReadSheet(name string) (*Sheet, error) {
	names := w.SheetNames()
	if len(names) == 0 {
		return nil, fmt.Errorf("%s: %w: workbook has no sheets", w.Path, ErrSheetNotFound)
	}
	if name == "" {
		name = names[0]
	} else if !contains(names, name) {
		return nil, fmt.Errorf("%s: %w: %q (available: %s)", w.Path, ErrSheetNotFound, name, strings.Join(names, ", "))
	}
	r := sheetReader{f: w.f, name: name, styles: map[int]Style{}}
	s, err := r.read()
	if err != nil {
		return nil, fmt.Errorf("%s: sheet %q: %w", w.Path, name, err)
	}
	return s, nil
}

// Load opens path, reads one sheet ("" = first) and closes the file.
func Load(path, sheet string) (s *Sheet, err error) {
	w, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := w.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close workbook %s: %w", path, cerr)
		}
	}()
	return w.ReadSheet(sheet)
}

type sheetReader struct {
	f      *excelize.File
	name   string
	styles map[int]Style // style id → resolved style
}

func (r *sheetReader) read() (*Sheet, error) {
	s := &Sheet{Name: r.name, hiddenRows: map[int]bool{}, hiddenCols: map[int]bool{}}

	rows, err := r.f.GetRows(r.name, excelize.Options{RawCellValue: true})
	if err != nil {
		return nil, fmt.Errorf("read rows: %w", err)
	}
	// The extent comes from the cells that hold something: GetRows returns
	// every cell with a value or a formula (also one without cached value),
	// trailing empty cells trimmed. The <dimension> element is not used: it
	// may claim far more than is stored (A1:Z1000 for four cells), and a dense
	// grid of it would cost memory before any row limit applies.
	s.MaxRow = len(rows)
	for _, row := range rows {
		s.MaxCol = max(s.MaxCol, len(row))
	}

	merged, err := r.f.GetMergeCells(r.name, true)
	if err != nil {
		return nil, fmt.Errorf("read merged cells: %w", err)
	}
	for _, m := range merged {
		sc, sr, err1 := excelize.CellNameToCoordinates(m.GetStartAxis())
		ec, er, err2 := excelize.CellNameToCoordinates(m.GetEndAxis())
		if err := errors.Join(err1, err2); err != nil {
			return nil, fmt.Errorf("merged range %s:%s: %w", m.GetStartAxis(), m.GetEndAxis(), err)
		}
		s.Merged = append(s.Merged, MergedRange{
			Ref: m.GetStartAxis() + ":" + m.GetEndAxis(), StartRow: sr, StartCol: sc, EndRow: er, EndCol: ec,
		})
		s.MaxRow, s.MaxCol = max(s.MaxRow, er), max(s.MaxCol, ec)
	}

	comments, err := r.f.GetComments(r.name)
	if err != nil {
		return nil, fmt.Errorf("read comments: %w", err)
	}
	commentAt := map[string]string{}
	width := make([]int, len(rows)) // stored cells per row: values, formulas, comments
	for ri, row := range rows {
		width[ri] = len(row)
	}
	for _, c := range comments {
		commentAt[c.Cell] = commentText(c)
		if col, row, err := excelize.CellNameToCoordinates(c.Cell); err == nil {
			s.MaxRow, s.MaxCol = max(s.MaxRow, row), max(s.MaxCol, col)
			for len(width) < row {
				width = append(width, 0)
			}
			width[row-1] = max(width[row-1], col)
		}
	}

	// Rows are stored up to their last stored cell (sparse rows stay short or
	// nil); Cell returns an empty cell for everything else, merged ranges
	// resolve to their top-left cell.
	s.cells = make([][]Cell, len(width))
	for ri, w := range width {
		if w == 0 {
			continue
		}
		s.cells[ri] = make([]Cell, w)
		for ci := range w {
			var raw string
			if ri < len(rows) && ci < len(rows[ri]) {
				raw = rows[ri][ci]
			}
			c, err := r.cell(ri+1, ci+1, raw)
			if err != nil {
				return nil, err
			}
			c.Comment = commentAt[c.Ref]
			s.cells[ri][ci] = c
		}
	}

	for row := 1; row <= s.MaxRow; row++ {
		visible, err := r.f.GetRowVisible(r.name, row)
		if err != nil {
			return nil, fmt.Errorf("row %d visibility: %w", row, err)
		}
		if !visible {
			s.hiddenRows[row] = true
		}
	}
	for col := 1; col <= s.MaxCol; col++ {
		colName, err := excelize.ColumnNumberToName(col)
		if err != nil {
			return nil, fmt.Errorf("column %d: %w", col, err)
		}
		visible, err := r.f.GetColVisible(r.name, colName)
		if err != nil {
			return nil, fmt.Errorf("column %s visibility: %w", colName, err)
		}
		if !visible {
			s.hiddenCols[col] = true
		}
	}
	return s, nil
}

func (r *sheetReader) cell(row, col int, raw string) (Cell, error) {
	ref, err := excelize.CoordinatesToCellName(col, row)
	if err != nil {
		return Cell{}, fmt.Errorf("cell (%d,%d): %w", row, col, err)
	}
	c := Cell{Row: row, Col: col, Ref: ref, Value: raw}
	if c.Formula, err = r.f.GetCellFormula(r.name, ref); err != nil {
		return Cell{}, fmt.Errorf("%s formula: %w", ref, err)
	}
	c.Formula = strings.TrimPrefix(c.Formula, "=")
	typ, err := r.f.GetCellType(r.name, ref)
	if err != nil {
		return Cell{}, fmt.Errorf("%s type: %w", ref, err)
	}
	c.Kind = kindOf(typ, raw)
	if raw != "" {
		if c.Display, err = r.f.GetCellValue(r.name, ref); err != nil {
			return Cell{}, fmt.Errorf("%s value: %w", ref, err)
		}
	}
	styleID, err := r.f.GetCellStyle(r.name, ref)
	if err != nil {
		return Cell{}, fmt.Errorf("%s style: %w", ref, err)
	}
	if c.Style, err = r.style(styleID); err != nil {
		return Cell{}, fmt.Errorf("%s style %d: %w", ref, styleID, err)
	}
	return c, nil
}

// kindOf derives the value kind from the stored cell type and cached value.
// Formula results (t="str", or no type) count as numbers when they parse.
func kindOf(t excelize.CellType, v string) Kind {
	switch {
	case v == "":
		return KindEmpty
	case IsErrorValue(v) || t == excelize.CellTypeError:
		return KindError
	case t == excelize.CellTypeBool:
		return KindBool
	case t == excelize.CellTypeDate:
		return KindDate
	case t == excelize.CellTypeSharedString || t == excelize.CellTypeInlineString:
		return KindString
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return KindNumber
	}
	return KindString
}

func (r *sheetReader) style(id int) (Style, error) {
	if st, ok := r.styles[id]; ok {
		return st, nil
	}
	xs, err := r.f.GetStyle(id)
	if err != nil {
		return Style{}, err
	}
	var st Style
	if fnt := xs.Font; fnt != nil {
		st.Bold, st.Italic, st.Underline = fnt.Bold, fnt.Italic, fnt.Underline
		switch {
		case fnt.Color != "":
			st.FontColor = normColor(fnt.Color)
		case fnt.ColorTheme != nil:
			st.FontColor = normColor(excelize.ThemeColor(r.f.GetBaseColor("", 0, fnt.ColorTheme), fnt.ColorTint))
		case fnt.ColorIndexed > 0:
			st.FontColor = normColor(r.f.GetBaseColor("", fnt.ColorIndexed, nil))
		}
	}
	if fill := xs.Fill; len(fill.Color) > 0 && (fill.Type == "gradient" || fill.Pattern > 0) {
		st.FillColor = normColor(fill.Color[0])
	}
	if xs.Alignment != nil {
		st.Indent = xs.Alignment.Indent
	}
	for _, b := range xs.Border {
		name := borderStyleName(b.Style)
		switch b.Type {
		case "left":
			st.Border.Left = name
		case "right":
			st.Border.Right = name
		case "top":
			st.Border.Top = name
		case "bottom":
			st.Border.Bottom = name
		}
	}
	st.NumFmt = xs.NumFmt
	st.Percent = isPercentFormat(xs.NumFmt, xs.CustomNumFmt)
	r.styles[id] = st
	return st, nil
}

// isPercentFormat: built-in formats 9 ("0%") and 10 ("0.00%"), or a custom
// format code with a % outside quoted text, escapes and [..] sections.
func isPercentFormat(id int, custom *string) bool {
	if id == 9 || id == 10 {
		return true
	}
	if custom == nil {
		return false
	}
	code := *custom
	if i := strings.Index(code, ";"); i >= 0 { // the positive section decides
		code = code[:i]
	}
	quoted, bracket := false, false
	for i := 0; i < len(code); i++ {
		switch c := code[i]; {
		case quoted:
			quoted = c != '"'
		case bracket:
			bracket = c != ']'
		case c == '"':
			quoted = true
		case c == '[':
			bracket = true
		case c == '\\' || c == '_' || c == '*':
			i++ // escaped / spacing / fill character
		case c == '%':
			return true
		}
	}
	return false
}

// borderStyles mirrors excelize's border style index → OOXML name.
var borderStyles = [...]string{
	"", "thin", "medium", "dashed", "dotted", "thick", "double", "hair",
	"mediumDashed", "dashDot", "mediumDashDot", "dashDotDot", "mediumDashDotDot", "slantDashDot",
}

func borderStyleName(i int) string {
	if i < 0 || i >= len(borderStyles) {
		return ""
	}
	return borderStyles[i]
}

// normColor turns "FF1F3864", "1f3864" or "#1F3864" into "1F3864"; ARGB alpha
// is dropped. Anything that is not 6 or 8 hex digits yields "".
func normColor(c string) string {
	c = strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(c), "#"))
	if len(c) == 8 {
		c = c[2:]
	}
	if len(c) != 6 {
		return ""
	}
	for _, r := range c {
		if !strings.ContainsRune("0123456789ABCDEF", r) {
			return ""
		}
	}
	return c
}

func commentText(c excelize.Comment) string {
	if c.Text != "" {
		return c.Text
	}
	var b strings.Builder
	for _, run := range c.Paragraph {
		b.WriteString(run.Text)
	}
	return b.String()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
