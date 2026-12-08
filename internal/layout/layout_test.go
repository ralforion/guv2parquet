package layout

import (
	"errors"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
)

const refWorkbook = "../../testdata/GuV_Beispiel.xlsx"

// fx is a formula cell with its cached value.
type fx struct {
	v any
	f string
}

// buildSheet writes rows (nil = empty cell) plus merged ranges to a temporary
// workbook and loads it back through the excel package.
func buildSheet(t *testing.T, rows [][]any, merges ...[2]string) *excel.Sheet {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	const name = "Sheet1"
	for r, row := range rows {
		for c, v := range row {
			ref, err := excelize.CoordinatesToCellName(c+1, r+1)
			if err != nil {
				t.Fatal(err)
			}
			switch v := v.(type) {
			case nil:
			case fx:
				if err := f.SetCellValue(name, ref, v.v); err != nil {
					t.Fatal(err)
				}
				if err := f.SetCellFormula(name, ref, v.f); err != nil {
					t.Fatal(err)
				}
			default:
				if err := f.SetCellValue(name, ref, v); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, m := range merges {
		if err := f.MergeCell(name, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "layout.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	s, err := excel.Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestParseHeader(t *testing.T) {
	tests := []struct{ in, code, name string }{
		{"BU 1 Industrie (PC 1000)", "PC 1000", "BU 1 Industrie"},
		{"IC-Eliminierung (PC 9999)", "PC 9999", "IC-Eliminierung"},
		{"  Corporate   HQ  ( PC 9000 ) ", "PC 9000", "Corporate HQ"},
		{"Musterfirma GmbH [C100]", "C100", "Musterfirma GmbH"},
		{"(PC 1000)", "PC 1000", ""},
		{"1000 Musterfirma GmbH", "1000", "Musterfirma GmbH"},
		{"1000 - Musterfirma GmbH", "1000", "Musterfirma GmbH"},
		{"C200: Muster Tochter AG", "C200", "Muster Tochter AG"},
		{"Gesamt", "Gesamt", ""},
		{"BU 1 Industrie", "BU 1 Industrie", ""},
		{"C100", "C100", ""},
		{"", "", ""},
	}
	for _, tt := range tests {
		code, name := ParseHeader(tt.in)
		if code != tt.code || name != tt.name {
			t.Errorf("ParseHeader(%q) = (%q, %q), want (%q, %q)", tt.in, code, name, tt.code, tt.name)
		}
	}
}

func TestClassifyColumn(t *testing.T) {
	tests := []struct {
		in   string
		want ColumnType
	}{
		{"BU 1 Industrie (PC 1000)", Entity},
		{"IC-Eliminierung (PC 9999)", Consolidation},
		{"Eliminierung", Consolidation},
		{"Konsolidierung", Consolidation},
		{"Konzern-Eliminierung", Consolidation},
		{"Gesamt", CorporateGroup},
		{"Gesamtsumme", CorporateGroup},
		{"Konzern", CorporateGroup},
		{"Total Group", CorporateGroup},
		{"Summe Gesellschaften", Sum},
		{"Zwischensumme", Sum},
		{"Sum", Sum},
		{"Preliminary Results", Entity},
		{"Sumatra Muster GmbH", Entity},
		{"", Entity},
	}
	for _, tt := range tests {
		if got := ClassifyColumn(tt.in); got != tt.want {
			t.Errorf("ClassifyColumn(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestLooksLikeCode(t *testing.T) {
	tests := []struct {
		in             string
		codeOnly, text bool
	}{
		{"1.", true, false},
		{"1.1", true, false},
		{"2.1.3.4", true, false},
		{" 10. ", true, false},
		{"IV.", true, false},
		{"A.", true, false},
		{"2.1.a", true, false},
		{"2.1.ii", true, false},
		{"iv.", true, false},
		{"II. Sonstige", false, true},
		{"2.1.3 Fremdbezug", false, true},
		{"A. Umsatz", false, true},
		{"1. Umsatzerloese", false, true},
		{"EBIT", false, false},
		{"CD", false, false},
		{"A Text", false, false},
		{"Gliederung", false, false},
		{"2026", false, false},
		{"1.2.3.4.5", false, false},
		{"", false, false},
	}
	for _, tt := range tests {
		o, x := looksLikeCode(tt.in)
		if o != tt.codeOnly || x != tt.text {
			t.Errorf("looksLikeCode(%q) = (%v, %v), want (%v, %v)", tt.in, o, x, tt.codeOnly, tt.text)
		}
	}
}

func TestDetectReferenceWorkbook(t *testing.T) {
	s, err := excel.Load(refWorkbook, "GuV")
	if err != nil {
		t.Fatal(err)
	}
	l, err := Detect(s)
	if err != nil {
		t.Fatal(err)
	}
	if l.Sheet != "GuV" || l.HeaderRow != 1 || l.FirstDataRow != 2 || l.LastDataRow != 28 ||
		l.LabelMode != Split || l.CodeCol != 1 || l.TextCol != 2 {
		t.Fatalf("layout = %+v", l)
	}
	want := []ValueColumn{
		{3, "C", "BU 1 Industrie (PC 1000)", "PC 1000", "BU 1 Industrie", Entity, nil},
		{4, "D", "BU 2 Consumer (PC 2000)", "PC 2000", "BU 2 Consumer", Entity, nil},
		{5, "E", "BU 3 Digital (PC 3000)", "PC 3000", "BU 3 Digital", Entity, nil},
		{6, "F", "Corporate HQ (PC 9000)", "PC 9000", "Corporate HQ", Entity, nil},
		{7, "G", "IC-Eliminierung (PC 9999)", "PC 9999", "IC-Eliminierung", Consolidation, nil},
		{8, "H", "Gesamt", "Gesamt", "", CorporateGroup, nil},
	}
	if len(l.ValueCols) != len(want) {
		t.Fatalf("value cols = %+v", l.ValueCols)
	}
	for i := range want {
		if !reflect.DeepEqual(l.ValueCols[i], want[i]) {
			t.Errorf("value col %d = %+v, want %+v", i, l.ValueCols[i], want[i])
		}
	}
}

func TestDetectSynthetic(t *testing.T) {
	tests := []struct {
		name    string
		rows    [][]any
		merges  [][2]string
		want    Layout // Sheet and ValueCols are not compared here
		headers []string
		types   []ColumnType
		codes   []string
	}{
		{
			name: "combined labels, title + unit rows, sum column, footnote after gap",
			rows: [][]any{
				{"GuV Konzern 10/2026"},
				nil,
				{"Position", "C100 Muster Alpha GmbH", "C200 Muster Beta AG", "Summe Gesellschaften", "Kommentar"},
				{nil, "TEUR", "TEUR", "TEUR"},
				{"1 Umsatzerlöse", fx{300, "B6+B7"}, 200, fx{500, "SUM(B5:C5)"}, "ok"},
				{"1.1 Inland", 200, 150, fx{350, "SUM(B6:C6)"}},
				{"1.2 Ausland", 100, 50, fx{150, "SUM(B7:C7)"}, "geprüft"},
				{"Rohergebnis", fx{300, "B5"}, 200, fx{500, "SUM(B8:C8)"}},
				nil, nil, nil,
				{"Quelle: SAP"},
			},
			want:    Layout{HeaderRow: 3, FirstDataRow: 5, LastDataRow: 8, LabelMode: Combined, CodeCol: 1, TextCol: 1},
			headers: []string{"C100 Muster Alpha GmbH", "C200 Muster Beta AG", "Summe Gesellschaften"},
			types:   []ColumnType{Entity, Entity, Sum},
			codes:   []string{"C100", "C200", "Summe Gesellschaften"},
		},
		{
			name: "split labels with an empty spacer column, merged header, error value",
			rows: [][]any{
				{"Nr", nil, "Text", "Gesellschaften", nil, "Konzern"},
				{"1.", nil, "Umsatz", 10, 20, 30},
				{"1.1", nil, "Inland", 10, "#REF!", 30},
				{"2.", nil, "Material", -5, -5, -10},
			},
			merges:  [][2]string{{"D1", "E1"}},
			want:    Layout{HeaderRow: 1, FirstDataRow: 2, LastDataRow: 4, LabelMode: Split, CodeCol: 1, TextCol: 3},
			headers: []string{"Gesellschaften", "Gesellschaften", "Konzern"},
			types:   []ColumnType{Entity, Entity, CorporateGroup},
			codes:   []string{"Gesellschaften", "Gesellschaften", "Konzern"},
		},
		{
			name: "label in second column, empty rows inside the data are kept",
			rows: [][]any{
				{nil, "Gliederung", "PC 1 (P1)", "PC 2 (P2)"},
				{nil, "1. Umsatz", 1, 2},
				nil,
				{nil, "2. Material", -1, -2},
				{nil, "EBIT", fx{0, "C2+C4"}, fx{0, "D2+D4"}},
			},
			want:    Layout{HeaderRow: 1, FirstDataRow: 2, LastDataRow: 5, LabelMode: Combined, CodeCol: 2, TextCol: 2},
			headers: []string{"PC 1 (P1)", "PC 2 (P2)"},
			types:   []ColumnType{Entity, Entity},
			codes:   []string{"P1", "P2"},
		},
		{
			// SAP exports often store amounts as text: such a column is a value
			// column, and an unnumbered total with text amounts ends the data
			// (it used to be dropped silently, with 0 warnings)
			name: "amounts stored as text, final total with text amounts",
			rows: [][]any{
				{"Position", "Company A", "Company B", "Kommentar"},
				{"1. Revenue", "100", 200, "ok"},
				{"2. Cost", "-50", -80, "-"},
				{"3. Other", "1.234,56", "(1.234)", nil},
				{"EBITDA", "1.284,56", "-1.114", nil},
			},
			want:    Layout{HeaderRow: 1, FirstDataRow: 2, LastDataRow: 5, LabelMode: Combined, CodeCol: 1, TextCol: 1},
			headers: []string{"Company A", "Company B"},
			types:   []ColumnType{Entity, Entity},
			codes:   []string{"Company A", "Company B"},
		},
		{
			name: "a column of dashes and text is no value column",
			rows: [][]any{
				{"Position", "A", "Notes"},
				{"1. X", 1, "-"},
				{"2. Y", "2", "–"},
				{"3. Z", 3, "see note"},
			},
			want:    Layout{HeaderRow: 1, FirstDataRow: 2, LastDataRow: 4, LabelMode: Combined, CodeCol: 1, TextCol: 1},
			headers: []string{"A"},
			types:   []ColumnType{Entity},
			codes:   []string{"A"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, err := Detect(buildSheet(t, tt.rows, tt.merges...))
			if err != nil {
				t.Fatal(err)
			}
			got := *l
			got.Sheet, got.ValueCols = "", nil
			if got.HeaderRow != tt.want.HeaderRow || got.FirstDataRow != tt.want.FirstDataRow ||
				got.LastDataRow != tt.want.LastDataRow || got.LabelMode != tt.want.LabelMode ||
				got.CodeCol != tt.want.CodeCol || got.TextCol != tt.want.TextCol {
				t.Fatalf("layout = %+v, want %+v", got, tt.want)
			}
			if len(l.ValueCols) != len(tt.headers) {
				t.Fatalf("value cols = %+v, want headers %v", l.ValueCols, tt.headers)
			}
			for i, vc := range l.ValueCols {
				if vc.Header != tt.headers[i] || vc.Type != tt.types[i] || vc.EntityCode != tt.codes[i] {
					t.Errorf("value col %d = %+v, want header %q type %q code %q", i, vc, tt.headers[i], tt.types[i], tt.codes[i])
				}
			}
		})
	}
}

func TestDetectErrors(t *testing.T) {
	tests := []struct {
		name string
		rows [][]any
		want error
	}{
		{"no codes", [][]any{{"Text", "A"}, {"Umsatz", 1}, {"Material", 2}}, ErrNoCodeColumn},
		{"single code only", [][]any{{"Text", "A"}, {"1. Umsatz", 1}, {"Material", 2}}, ErrNoCodeColumn},
		{"no header above data", [][]any{{"1. Umsatz", 1}, {"2. Material", 2}}, ErrNoHeaderRow},
		{"no value columns", [][]any{{"Pos", "Kommentar"}, {"1. Umsatz", "x"}, {"2. Material", "y"}}, ErrNoValueColumns},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Detect(buildSheet(t, tt.rows)); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestDetectWithOverrides(t *testing.T) {
	rows := [][]any{
		{"Bericht", nil, nil, nil, nil, nil},
		{"Pos", "Text", "C100", "C200", "Kommentar", "Konzernwert"},
		{nil, nil, "Muster Alpha GmbH", "Muster Beta AG", nil, nil},
		{"1", "Umsatz", 10, 20, "x", 30},
		{"2", "Material", -1, -2, nil, -3},
		{"3", "Steuern", -1, -1, nil, -2},
		{"Fußnote", nil, 99, nil, nil, nil},
	}
	sh := buildSheet(t, rows)
	tests := []struct {
		name  string
		ov    Overrides
		check func(t *testing.T, l *Layout)
	}{
		{"name row and type rule", Overrides{HeaderRow: 2, NameRow: 3, Types: []TypeRule{{regexp.MustCompile(`(?i)konzernwert`), Sum}}},
			func(t *testing.T, l *Layout) {
				if len(l.ValueCols) != 3 || l.ValueCols[0].EntityName != "Muster Alpha GmbH" || l.ValueCols[2].Type != Sum {
					t.Errorf("value cols = %+v", l.ValueCols)
				}
			}},
		{"value range includes the text column unless skipped", Overrides{HeaderRow: 2, FromCol: 3, ToCol: 6, Skip: []string{" kommentar "}},
			func(t *testing.T, l *Layout) {
				var letters []string
				for _, vc := range l.ValueCols {
					letters = append(letters, vc.Letter)
				}
				if got := strings.Join(letters, ""); got != "CDF" {
					t.Errorf("value cols = %s, want CDF", got)
				}
			}},
		{"data rows", Overrides{HeaderRow: 2, FirstRow: 5, LastRow: 6},
			func(t *testing.T, l *Layout) {
				if l.FirstDataRow != 5 || l.LastDataRow != 6 {
					t.Errorf("rows %d-%d", l.FirstDataRow, l.LastDataRow)
				}
			}},
		{"label columns", Overrides{CodeCol: 1, TextCol: 2, HeaderRow: 2},
			func(t *testing.T, l *Layout) {
				if l.LabelMode != Split || l.CodeCol != 1 || l.TextCol != 2 {
					t.Errorf("labels = %v %d %d", l.LabelMode, l.CodeCol, l.TextCol)
				}
			}},
		{"expected type fixes the column", Overrides{HeaderRow: 2, Expect: []ExpectedHeader{{Col: 6, Header: "konzernwert", Type: Consolidation}}},
			func(t *testing.T, l *Layout) {
				if vc := l.ValueCols[len(l.ValueCols)-1]; vc.Type != Consolidation {
					t.Errorf("F type = %s", vc.Type)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, err := DetectWith(sh, tt.ov)
			if err != nil {
				t.Fatal(err)
			}
			tt.check(t, l)
		})
	}
	if _, err := DetectWith(sh, Overrides{HeaderRow: 2, Expect: []ExpectedHeader{{Col: 3, Header: "C999"}}}); !errors.Is(err, ErrContract) ||
		!strings.Contains(err.Error(), `column C header is "C100", config expects "C999"`) {
		t.Errorf("contract violation: err = %v", err)
	}
	if _, err := DetectWith(sh, Overrides{HeaderRow: 2, FirstRow: 20}); err == nil {
		t.Error("data rows beyond the sheet: want error")
	}
}

func TestDataEnd(t *testing.T) {
	rows := [][]any{
		{"Pos", "Text", "C100"},
		{"1", "Umsatz", 10},
		{"2", "Material", -4},
		nil,
		{"3", "Steuern", -1}, // after 1 empty row
		{"Quelle: SAP FI, Stand 31.10.", nil, nil},
		{"4", "Anhang", 99}, // after the marker: not data
	}
	sh := buildSheet(t, rows)
	tests := []struct {
		name        string
		ov          Overrides
		first, last int
		endedBy     string
	}{
		{"default: marker text is a label without values, row 7 still data", Overrides{}, 2, 7, "end of sheet"},
		{"marker ends the data before it", Overrides{LastRowMarker: regexp.MustCompile(`(?i)^quelle`)}, 2, 5, "marker row 6"},
		{"one empty row ends the data", Overrides{EmptyRowsEnd: 1}, 2, 3, "1 empty rows"},
		{"fixed last row", Overrides{LastRow: 3}, 2, 3, "config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, err := DetectWith(sh, tt.ov)
			if err != nil {
				t.Fatal(err)
			}
			if l.FirstDataRow != tt.first || l.LastDataRow != tt.last || l.EndedBy != tt.endedBy {
				t.Errorf("rows %d-%d ended by %q, want %d-%d %q", l.FirstDataRow, l.LastDataRow, l.EndedBy, tt.first, tt.last, tt.endedBy)
			}
		})
	}
	// a marker before the data starts does not end anything
	sh2 := buildSheet(t, [][]any{{"Pos", "Text", "C100"}, {"Quelle: SAP"}, {"1", "Umsatz", 10}, {"2", "Material", 5}})
	if l, err := DetectWith(sh2, Overrides{LastRowMarker: regexp.MustCompile(`^Quelle`)}); err != nil || l.FirstDataRow != 3 || l.LastDataRow != 4 {
		t.Errorf("marker above the data: %+v, %v", l, err)
	}
}
