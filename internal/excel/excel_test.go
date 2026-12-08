package excel

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"
)

const refWorkbook = "../../testdata/GuV_Beispiel.xlsx"

// writeFixture builds a small synthetic workbook covering every cell feature
// the loader reads and returns its path.
func writeFixture(t *testing.T) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	const s = "Daten"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.SetSheetName("Sheet1", s))
	_, err := f.NewSheet("Zweites")
	must(err)

	must(f.SetCellStr(s, "A1", "Gliederung"))
	must(f.SetCellStr(s, "C1", "Gesellschaften"))
	must(f.MergeCell(s, "C1", "E1"))
	must(f.SetCellStr(s, "A2", "1."))
	must(f.SetCellStr(s, "B2", "Umsatz"))
	// formula with cached value: value first, then formula (SetCellValue drops formulas)
	must(f.SetCellValue(s, "C2", 1500.5))
	must(f.SetCellFormula(s, "C2", "=C3+C4"))
	must(f.SetCellFormula(s, "D2", "D3+D4")) // no cached value
	must(f.SetCellValue(s, "C3", -1000))
	must(f.SetCellBool(s, "D3", true))
	must(f.SetCellStr(s, "E3", "#REF!"))
	must(f.SetCellStr(s, "F3", "(1.234)"))
	must(f.SetCellValue(s, "C4", 2500.5))

	bold, err := f.NewStyle(&excelize.Style{
		Font:   &excelize.Font{Bold: true, Italic: true, Underline: "double", Color: "0000ff"},
		Fill:   excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"#FFFF00"}},
		Border: []excelize.Border{{Type: "top", Style: 1}, {Type: "bottom", Style: 6}, {Type: "left", Style: 2}},
	})
	must(err)
	must(f.SetCellStyle(s, "C2", "C2", bold))
	indent, err := f.NewStyle(&excelize.Style{Alignment: &excelize.Alignment{Indent: 3}, NumFmt: 3})
	must(err)
	must(f.SetCellStyle(s, "B2", "B2", indent))
	gradient, err := f.NewStyle(&excelize.Style{Fill: excelize.Fill{Type: "gradient", Color: []string{"FFC000", "FFFFFF"}, Shading: 1}})
	must(err)
	must(f.SetCellStyle(s, "C4", "C4", gradient))

	must(f.AddComment(s, excelize.Comment{Cell: "C3", Author: "QA", Paragraph: []excelize.RichTextRun{{Text: "manuell "}, {Text: "korrigiert"}}}))
	must(f.AddComment(s, excelize.Comment{Cell: "H6", Author: "QA", Text: "outside data"}))
	must(f.SetRowVisible(s, 4, false))
	must(f.SetColVisible(s, "F", false))

	p := filepath.Join(t.TempDir(), "fixture.xlsx")
	must(f.SaveAs(p))
	return p
}

func TestReadSheetCells(t *testing.T) {
	sh, err := Load(writeFixture(t), "Daten")
	if err != nil {
		t.Fatal(err)
	}
	if sh.Name != "Daten" || sh.MaxRow != 6 || sh.MaxCol != 8 {
		t.Fatalf("sheet %q extent %dx%d, want Daten 6x8 (comment at H6 extends it)", sh.Name, sh.MaxRow, sh.MaxCol)
	}
	tests := []struct {
		ref     string
		kind    Kind
		value   string
		formula string
		comment string
		missing bool
	}{
		{ref: "A1", kind: KindString, value: "Gliederung"},
		{ref: "B1", kind: KindEmpty},
		{ref: "A2", kind: KindString, value: "1."},
		{ref: "C2", kind: KindNumber, value: "1500.5", formula: "C3+C4"},
		{ref: "D2", kind: KindEmpty, formula: "D3+D4", missing: true},
		{ref: "C3", kind: KindNumber, value: "-1000", comment: "manuell korrigiert"},
		{ref: "D3", kind: KindBool, value: "1"},
		{ref: "E3", kind: KindError, value: "#REF!"},
		{ref: "F3", kind: KindString, value: "(1.234)"},
		{ref: "H6", kind: KindEmpty, comment: "outside data"},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			col, row, err := excelize.CellNameToCoordinates(tt.ref)
			if err != nil {
				t.Fatal(err)
			}
			c := sh.Cell(row, col)
			if c.Ref != tt.ref || c.Row != row || c.Col != col {
				t.Errorf("coords = %s (%d,%d), want %s (%d,%d)", c.Ref, c.Row, c.Col, tt.ref, row, col)
			}
			if c.Kind != tt.kind || c.Value != tt.value || c.Formula != tt.formula || c.Comment != tt.comment {
				t.Errorf("got kind=%v value=%q formula=%q comment=%q, want kind=%v value=%q formula=%q comment=%q",
					c.Kind, c.Value, c.Formula, c.Comment, tt.kind, tt.value, tt.formula, tt.comment)
			}
			if c.IsFormula() != (tt.formula != "") || c.MissingCache() != tt.missing {
				t.Errorf("IsFormula=%v MissingCache=%v", c.IsFormula(), c.MissingCache())
			}
		})
	}
}

func TestReadSheetStyles(t *testing.T) {
	sh, err := Load(writeFixture(t), "")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		row, col int
		want     Style
	}{
		{2, 3, Style{Bold: true, Italic: true, Underline: "double", FontColor: "0000FF", FillColor: "FFFF00",
			Border: Borders{Left: "medium", Top: "thin", Bottom: "double"}}},
		{2, 2, Style{FontColor: "000000", Indent: 3, NumFmt: 3}}, // default font = theme dark text
		{4, 3, Style{FontColor: "000000", FillColor: "FFC000"}},
		{3, 3, Style{FontColor: "000000"}},
		{99, 99, Style{}},
	}
	for _, tt := range tests {
		c := sh.Cell(tt.row, tt.col)
		if c.Style != tt.want {
			t.Errorf("%s style = %+v, want %+v", c.Ref, c.Style, tt.want)
		}
	}
}

func TestReadSheetLayoutInfo(t *testing.T) {
	sh, err := Load(writeFixture(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if sh.Name != "Daten" {
		t.Errorf("default sheet = %q, want first sheet Daten", sh.Name)
	}
	want := MergedRange{Ref: "C1:E1", StartRow: 1, StartCol: 3, EndRow: 1, EndCol: 5}
	if len(sh.Merged) != 1 || sh.Merged[0] != want {
		t.Fatalf("merged = %+v, want [%+v]", sh.Merged, want)
	}
	for _, tt := range []struct {
		row, col int
		inMerge  bool
		resolved string
	}{
		{1, 3, true, "Gesellschaften"},
		{1, 4, true, "Gesellschaften"},
		{1, 5, true, "Gesellschaften"},
		{1, 6, false, ""},
		{2, 4, false, ""},
	} {
		_, ok := sh.MergedAt(tt.row, tt.col)
		if got := sh.Resolved(tt.row, tt.col).Value; ok != tt.inMerge || got != tt.resolved {
			t.Errorf("(%d,%d): merged=%v resolved=%q, want %v %q", tt.row, tt.col, ok, got, tt.inMerge, tt.resolved)
		}
	}
	for row := 1; row <= sh.MaxRow; row++ {
		if sh.RowHidden(row) != (row == 4) {
			t.Errorf("RowHidden(%d) = %v", row, sh.RowHidden(row))
		}
	}
	for col := 1; col <= sh.MaxCol; col++ {
		if sh.ColHidden(col) != (col == 6) {
			t.Errorf("ColHidden(%d) = %v", col, sh.ColHidden(col))
		}
	}
	if c := sh.Cell(0, -1); c.Kind != KindEmpty || c.Ref != "A1" {
		t.Errorf("out-of-range cell = %+v", c)
	}
}

func TestWorkbookErrors(t *testing.T) {
	path := writeFixture(t)
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if got := w.SheetNames(); len(got) != 2 || got[0] != "Daten" || got[1] != "Zweites" {
		t.Errorf("SheetNames = %v", got)
	}
	if _, err := w.ReadSheet("Nope"); !errors.Is(err, ErrSheetNotFound) {
		t.Errorf("unknown sheet err = %v, want ErrSheetNotFound", err)
	}
	if sh, err := w.ReadSheet("Zweites"); err != nil || sh.MaxRow != 0 || sh.MaxCol != 0 {
		t.Errorf("empty sheet = %+v, %v", sh, err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.xlsx"), ""); err == nil {
		t.Error("missing file: want error")
	}
}

func TestReferenceWorkbook(t *testing.T) {
	w, err := Open(refWorkbook)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if got := w.SheetNames(); len(got) < 1 || got[0] != "GuV" {
		t.Fatalf("sheets = %v, want GuV first", got)
	}
	sh, err := w.ReadSheet("GuV")
	if err != nil {
		t.Fatal(err)
	}
	if sh.MaxRow != 28 || sh.MaxCol != 8 {
		t.Fatalf("extent = %dx%d, want 28x8", sh.MaxRow, sh.MaxCol)
	}
	tests := []struct {
		ref     string
		kind    Kind
		value   string
		formula string
		bold    bool
		font    string
		fill    string
		indent  int
	}{
		{ref: "C1", kind: KindString, value: "BU 1 Industrie (PC 1000)", bold: true, font: "FFFFFF", fill: "1F3864"},
		{ref: "H1", kind: KindString, value: "Gesamt", bold: true, font: "FFFFFF", fill: "1F3864"},
		{ref: "A2", kind: KindString, value: "1.", bold: true, font: "000000", fill: "D9E1F2"},
		{ref: "C2", kind: KindNumber, value: "12050000", formula: "C3+C4", bold: true, font: "000000", fill: "D9E1F2"},
		{ref: "H2", kind: KindNumber, value: "23705000", formula: "SUM(C2:G2)", bold: true, font: "000000", fill: "D9E1F2"},
		{ref: "B3", kind: KindString, value: "Umsatzerloese (Brutto)", font: "000000", indent: 2},
		{ref: "C3", kind: KindNumber, value: "12500000", font: "0000FF"},
		{ref: "C18", kind: KindNumber, value: "4140000", formula: "C8+C9+C12+C15", bold: true, fill: "FFF2CC"},
		{ref: "H28", kind: KindNumber, value: "1396500", formula: "SUM(C28:G28)", bold: true, fill: "FFF2CC"},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			col, row, _ := excelize.CellNameToCoordinates(tt.ref)
			c := sh.Cell(row, col)
			if c.Kind != tt.kind || c.Value != tt.value || c.Formula != tt.formula {
				t.Errorf("got kind=%v value=%q formula=%q, want %v %q %q", c.Kind, c.Value, c.Formula, tt.kind, tt.value, tt.formula)
			}
			if c.Style.Bold != tt.bold || c.Style.Indent != tt.indent {
				t.Errorf("bold=%v indent=%d, want %v %d", c.Style.Bold, c.Style.Indent, tt.bold, tt.indent)
			}
			if tt.font != "" && c.Style.FontColor != tt.font {
				t.Errorf("font color = %q, want %q", c.Style.FontColor, tt.font)
			}
			if c.Style.FillColor != tt.fill {
				t.Errorf("fill color = %q, want %q", c.Style.FillColor, tt.fill)
			}
		})
	}
	if c := sh.Cell(1, 1); c.Comment == "" {
		t.Error("A1 comment missing")
	}
	if len(sh.Merged) != 0 {
		t.Errorf("merged = %v, want none", sh.Merged)
	}
	if d := sh.Cell(2, 3).Display; d != "12,050,000" {
		t.Errorf("C2 display = %q", d)
	}
	if v, ok := sh.Cell(28, 8).Number(); !ok || v != 1396500 {
		t.Errorf("H28 number = %v %v", v, ok)
	}
}

func TestKindOf(t *testing.T) {
	tests := []struct {
		typ  excelize.CellType
		v    string
		want Kind
	}{
		{excelize.CellTypeUnset, "", KindEmpty},
		{excelize.CellTypeSharedString, "", KindEmpty},
		{excelize.CellTypeUnset, "12.5", KindNumber},
		{excelize.CellTypeNumber, "-3E+2", KindNumber},
		{excelize.CellTypeFormula, "42", KindNumber},
		{excelize.CellTypeFormula, "abc", KindString},
		{excelize.CellTypeSharedString, "123", KindString},
		{excelize.CellTypeInlineString, "Text", KindString},
		{excelize.CellTypeUnset, "n/a", KindString},
		{excelize.CellTypeBool, "1", KindBool},
		{excelize.CellTypeDate, "2026-10-31T00:00:00Z", KindDate},
		{excelize.CellTypeError, "#DIV/0!", KindError},
		{excelize.CellTypeSharedString, "#REF!", KindError},
		{excelize.CellTypeFormula, "#N/A", KindError},
	}
	for _, tt := range tests {
		if got := kindOf(tt.typ, tt.v); got != tt.want {
			t.Errorf("kindOf(%v, %q) = %v, want %v", tt.typ, tt.v, got, tt.want)
		}
	}
}

func TestNormColor(t *testing.T) {
	tests := []struct{ in, want string }{
		{"FF1F3864", "1F3864"},
		{"001f3864", "1F3864"},
		{"#ffc000", "FFC000"},
		{" 0000FF ", "0000FF"},
		{"", ""},
		{"FFF", ""},
		{"GGGGGG", ""},
	}
	for _, tt := range tests {
		if got := normColor(tt.in); got != tt.want {
			t.Errorf("normColor(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestKindString(t *testing.T) {
	if KindError.String() != "error" || Kind(42).String() != "Kind(42)" {
		t.Errorf("Kind.String: %q %q", KindError.String(), Kind(42).String())
	}
}

// TestSparseStorage: storage follows the stored cells, not the <dimension>
// element (a sheet claiming A1:Z1000 for four cells must not become a dense
// 26,000-cell grid); formula cells without cached value and comments beyond a
// row's last value still count.
func TestSparseStorage(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.SetCellValue("Sheet1", "A1", "Position"))
	must(f.SetCellValue("Sheet1", "B1", "Company"))
	must(f.SetCellValue("Sheet1", "A2", "1. Revenue"))
	must(f.SetCellValue("Sheet1", "B2", 100))
	must(f.SetCellFormula("Sheet1", "D3", "B2*2")) // no cached value, alone in its row
	must(f.AddComment("Sheet1", excelize.Comment{Cell: "F5", Author: "x", Text: "note"}))
	must(f.SetSheetDimension("Sheet1", "A1:Z1000"))
	p := filepath.Join(t.TempDir(), "sparse.xlsx")
	must(f.SaveAs(p))

	sh, err := Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	stored := 0
	for _, row := range sh.cells {
		stored += len(row)
	}
	tests := []struct {
		name      string
		got, want any
	}{
		{"extent", fmt.Sprint(sh.MaxRow, "x", sh.MaxCol), "5x6"},
		{"stored cells", stored, 2 + 2 + 4 + 6}, // rows 1-2: A:B, row 3: A:D, row 4: none, row 5: A:F
		{"formula without cache", sh.Cell(3, 4).Formula, "B2*2"},
		{"missing cache", sh.Cell(3, 4).MissingCache(), true},
		{"comment beyond values", sh.Cell(5, 6).Comment, "note"},
		{"empty cell outside storage", sh.Cell(900, 20).Ref, "T900"},
		{"empty row", sh.Cell(4, 1).Kind, KindEmpty},
	}
	for _, tt := range tests {
		if fmt.Sprint(tt.got) != fmt.Sprint(tt.want) {
			t.Errorf("%s = %v, want %v", tt.name, tt.got, tt.want)
		}
	}
}

// Percent formats: Excel shows the stored fraction × 100. A quoted "%" is
// literal text, not a percentage.
func TestPercentFormats(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	const s = "Sheet1"
	formats := []struct {
		ref    string
		style  excelize.Style
		wantPc bool
	}{
		{"A1", excelize.Style{NumFmt: 9}, true},  // 0%
		{"A2", excelize.Style{NumFmt: 10}, true}, // 0.00%
		{"A3", excelize.Style{CustomNumFmt: ptr("#,##0.0 %")}, true},
		{"A4", excelize.Style{CustomNumFmt: ptr(`0.00 "%"`)}, false},
		{"A5", excelize.Style{CustomNumFmt: ptr(`#,##0;[Red]-#,##0`)}, false},
		{"A6", excelize.Style{NumFmt: 4}, false}, // #,##0.00
		{"A7", excelize.Style{CustomNumFmt: ptr(`0.0\%`)}, false},
	}
	for _, ft := range formats {
		id, err := f.NewStyle(&ft.style)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue(s, ft.ref, 0.4524); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStyle(s, ft.ref, ft.ref, id); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "pct.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	sh, err := Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	for i, ft := range formats {
		if c := sh.Cell(i+1, 1); c.Style.Percent != ft.wantPc {
			t.Errorf("%s (%+v): Percent = %v, want %v", ft.ref, ft.style, c.Style.Percent, ft.wantPc)
		}
	}
}

func ptr(s string) *string { return &s }
