package flatten

import (
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
)

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func valueString(cv CellValue) string {
	if cv.Value == nil {
		return "NULL"
	}
	return cv.Value.String()
}

func TestParseCell(t *testing.T) {
	de, en, zero := DefaultValueOptions(), ValueOptions{Locale: "en"}, ValueOptions{Locale: "de", DashAsZero: true}
	tests := []struct {
		name   string
		cell   excel.Cell
		opts   ValueOptions
		value  string
		raw    string
		status ValueStatus
	}{
		{"cached number", excel.Cell{Kind: excel.KindNumber, Value: "12050000"}, de, "12050000.00", "<nil>", StatusNumber},
		{"percent as shown", excel.Cell{Kind: excel.KindNumber, Value: "0.45238095238095238", Style: excel.Style{Percent: true}}, de, "45.24", "<nil>", StatusNumber},
		{"fraction without percent format", excel.Cell{Kind: excel.KindNumber, Value: "0.45238095238095238"}, de, "0.45", "<nil>", StatusNumber},
		{"float artefact", excel.Cell{Kind: excel.KindNumber, Value: "1234.5600000000001", Formula: "C3+C4"}, de, "1234.56", "<nil>", StatusNumber},
		{"number overflow", excel.Cell{Kind: excel.KindNumber, Value: "1E+300"}, de, "NULL", "1E+300", StatusOverflow},
		{"empty", excel.Cell{}, de, "NULL", "<nil>", StatusEmpty},
		{"formula without cache", excel.Cell{Formula: "C3+C4"}, de, "NULL", "<nil>", StatusMissingCache},
		{"excel error", excel.Cell{Kind: excel.KindError, Value: "#DIV/0!"}, de, "NULL", "#DIV/0!", StatusError},
		{"bool", excel.Cell{Kind: excel.KindBool, Value: "1"}, de, "NULL", "1", StatusText},
		{"blank text", excel.Cell{Kind: excel.KindString, Value: "   "}, de, "NULL", "<nil>", StatusEmpty},
		{"dash", excel.Cell{Kind: excel.KindString, Value: "-"}, de, "NULL", "-", StatusDash},
		{"en dash", excel.Cell{Kind: excel.KindString, Value: " – "}, de, "NULL", " – ", StatusDash},
		{"dash as zero", excel.Cell{Kind: excel.KindString, Value: "-"}, zero, "0.00", "-", StatusDash},
		{"n/a", excel.Cell{Kind: excel.KindString, Value: "n/a"}, de, "NULL", "n/a", StatusText},
		{"plain text number", excel.Cell{Kind: excel.KindString, Value: "1234"}, de, "1234.00", "<nil>", StatusNumberText},
		{"negative plain text", excel.Cell{Kind: excel.KindString, Value: "-5"}, de, "-5.00", "<nil>", StatusNumberText},
		{"german", excel.Cell{Kind: excel.KindString, Value: "1.234,56"}, de, "1234.56", "1.234,56", StatusNumberText},
		{"parentheses", excel.Cell{Kind: excel.KindString, Value: "(1.234)"}, de, "-1234.00", "(1.234)", StatusNumberText},
		{"text overflow", excel.Cell{Kind: excel.KindString, Value: "1e999"}, de, "NULL", "1e999", StatusOverflow},
		{"english locale", excel.Cell{Kind: excel.KindString, Value: "1,234"}, en, "1234.00", "1,234", StatusNumberText},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cv := ParseCell(tt.cell, tt.opts)
			if valueString(cv) != tt.value || str(cv.Raw) != tt.raw || cv.Status != tt.status {
				t.Errorf("ParseCell = %s raw %s %s, want %s raw %s %s", valueString(cv), str(cv.Raw), cv.Status, tt.value, tt.raw, tt.status)
			}
		})
	}
}

// TestParseCellWorkbook reads real excelize cells: numbers, numbers stored as
// text, an error literal, a formula without cache.
func TestParseCellWorkbook(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	set := func(ref string, v any) {
		if err := f.SetCellValue("Sheet1", ref, v); err != nil {
			t.Fatal(err)
		}
	}
	set("A1", -1396500.5)
	set("A2", "(1.234,50)")
	set("A3", "#REF!")
	set("A4", "–")
	if err := f.SetCellFormula("Sheet1", "A5", "A1*2"); err != nil {
		t.Fatal(err)
	}
	set("A6", 0.1+0.2)
	p := filepath.Join(t.TempDir(), "v.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	sh, err := excel.Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		value, raw string
		status     ValueStatus
	}{
		{"-1396500.50", "<nil>", StatusNumber},
		{"-1234.50", "(1.234,50)", StatusNumberText},
		{"NULL", "#REF!", StatusError},
		{"NULL", "–", StatusDash},
		{"NULL", "<nil>", StatusMissingCache},
		{"0.30", "<nil>", StatusNumber},
	}
	for i, w := range want {
		cv := ParseCell(sh.Cell(i+1, 1), DefaultValueOptions())
		if valueString(cv) != w.value || str(cv.Raw) != w.raw || cv.Status != w.status {
			t.Errorf("A%d: %s raw %s %s, want %s raw %s %s", i+1, valueString(cv), str(cv.Raw), cv.Status, w.value, w.raw, w.status)
		}
	}
}
