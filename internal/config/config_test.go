package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// full is the PLAN §4.1 example (implemented keys) plus the newer sections.
const full = `
sheet: "GuV"
header:
  entity_code_row: 3
  entity_name_row: 4
data:
  first_row: 6
  last_row: auto
  label:
    mode: split
    code_col: A
    text_col: B
  value_cols: "C:Q"
columns:
  skip: ["Summe Spalten"]
  types:
    "^Elim": elimination
    "^Konzern|^Gesamt": consolidated
hierarchy:
  max_levels: 4
  calc_totals: ["Rohergebnis", "EBITDA"]
  grand_total: "Jahresergebnis"
  unnumbered: warn+skip
  section_totals:
    position: auto
    footer_regex: '^\s*(Summe|Total)(?:\s+(?P<ref>.*))?$'
    use_formulas: true
    use_style: false
    style_only: ignore
    header_with_values: keep_footer
  calc_total_definitions:
    Rohergebnis: ["+1", "+2", "-3"]
    EBITDA:      ["+Rohergebnis", "-4", "−5"]
  skip_rows_regex: '^(davon|thereof)'
meta:
  unit_factor: 1000
  currency: EUR
  period: 2026-10-31
  scenario: PLAN
values:
  dash_as_zero: true
  locale: en
manual_detection:
  fill_colors: ["FFFF00"]
  hardcoded_in_formula_rows: false
validation:
  tolerance: "1.5"
  net_zero_regex: ""
`

func TestParseFull(t *testing.T) {
	c, err := Parse([]byte(full))
	if err != nil {
		t.Fatal(err)
	}
	ov, err := c.LayoutOverrides()
	if err != nil {
		t.Fatal(err)
	}
	if ov.HeaderRow != 3 || ov.NameRow != 4 || ov.FirstRow != 6 || ov.LastRow != 0 || ov.Mode != layout.Split ||
		ov.CodeCol != 1 || ov.TextCol != 2 || ov.FromCol != 3 || ov.ToCol != 17 || len(ov.Skip) != 1 ||
		len(ov.Types) != 2 || ov.Types[0].Type != layout.Consolidation || ov.Types[1].Pattern.String() != "^Konzern|^Gesamt" {
		t.Errorf("overrides = %+v", ov)
	}
	h, err := c.HierarchyOptions()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(h.CalcTotals, ",") != "Rohergebnis,EBITDA" || h.GrandTotal != "Jahresergebnis" || h.Unnumbered != hierarchy.WarnSkip ||
		!h.Thereof.MatchString("thereof x") || h.Footer.Regex.MatchString("Zwischensumme") || h.Footer.UseStyle || !h.Footer.UseFormulas ||
		h.Footer.StyleOnly != "ignore" || h.Footer.HeaderWithValues != "keep_footer" {
		t.Errorf("hierarchy options = %+v", h)
	}
	if len(h.CalcDefinitions) != 2 || h.CalcDefinitions[0].Name != "Rohergebnis" || h.CalcDefinitions[1].Components[2].Sign != -1 ||
		h.CalcDefinitions[1].Components[0].Ref != "Rohergebnis" || h.CalcDefinitions[0].Components[2] != (hierarchy.ConfigComponent{Sign: -1, Ref: "3"}) {
		t.Errorf("definitions = %+v", h.CalcDefinitions)
	}
	if v := c.ValueOptions(); !v.DashAsZero || v.Locale != "en" {
		t.Errorf("values = %+v", v)
	}
	if m := c.ManualOptions(); m.HardcodedInFormulaRows || !m.Comments || strings.Join(m.FillColors, ",") != "FFFF00" {
		t.Errorf("manual = %+v", m)
	}
	vo, err := c.ValidateOptions()
	if err != nil || vo.Tolerance.String() != "1.50" || vo.NetZero != nil {
		t.Errorf("validate options = %+v, %v", vo, err)
	}
	if p := c.Period(); p == nil || p.Format("2006-01-02") != "2026-10-31" || c.Meta.UnitFactor != 1000 || c.Meta.Currency != "EUR" || c.Meta.Scenario != "PLAN" {
		t.Errorf("meta = %+v", c.Meta)
	}
}

func TestParseEmptyAndDefaults(t *testing.T) {
	c, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := c.HierarchyOptions()
	def := hierarchy.DefaultOptions()
	if strings.Join(h.CalcTotals, ",") != strings.Join(def.CalcTotals, ",") || h.GrandTotal != def.GrandTotal || h.Thereof == nil || h.Footer.Regex == nil {
		t.Errorf("empty config must keep the defaults: %+v", h)
	}
	if ov, _ := c.LayoutOverrides(); ov.HeaderRow != 0 || ov.CodeCol != 0 || ov.FromCol != 0 {
		t.Errorf("empty config overrides = %+v", ov)
	}
	if c.Period() != nil {
		t.Error("period")
	}
	off, err := Parse([]byte("hierarchy:\n  skip_rows_regex: \"\"\n  section_totals:\n    footer_regex: \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := off.HierarchyOptions(); h.Thereof != nil || h.Footer.Regex != nil {
		t.Errorf("empty regexes must switch the detection off: %+v", h)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct{ yaml, want string }{
		{"sheets: GuV", "line 1: sheets: unknown key (did you mean sheet?)"},
		{"data:\n  label:\n    mod: split", "line 3: data.label.mod: unknown key (did you mean mode?)"},
		{"sheet: GuV\nsheet_index: 1", "mutually exclusive"},
		{"data:\n  last_row: soon", `data.last_row: must be a row number (>= 1) or auto, got "soon"`},
		{"data:\n  first_row: 10\n  last_row: 5", "before data.first_row"},
		{"data:\n  last_row: 20\n  last_row_marker: '^Quelle'", "only apply with last_row: auto"},
		{"data:\n  last_row: 20\n  empty_rows_end: 2", "only apply with last_row: auto"},
		{"data:\n  last_row_marker: '['", "data.last_row_marker"},
		{"data:\n  empty_rows_end: -1", "must be >= 1"},
		{"data:\n  label:\n    mode: both", `"both" is not one of combined, split`},
		{"data:\n  label:\n    code_col: A1", `"A1" is no column letter`},
		{"data:\n  label:\n    text_col: B", "text_col needs data.label.code_col"},
		{"data:\n  value_cols: H:C", "end before start"},
		{"columns:\n  types:\n    '[': entity", "columns.types"},
		{"columns:\n  types:\n    '^X': gesamt", `"gesamt" is not one of`},
		{"columns:\n  types: [a]", "must be a mapping"},
		{"columns:\n  expect:\n    - {col: '1', header: x}", `"1" is no column letter`},
		{"hierarchy:\n  max_levels: 5", "hierarchy.max_levels: must be 4, got 5"},
		{"hierarchy:\n  signs:\n    '3': 2", "hierarchy.signs[3]: 2 is not one of -1, 1"},
		{"hierarchy:\n  signs: [3]", "hierarchy.signs: must be a mapping (key: value), got a list"},
		{"data:\n  label:\n    depth_from: tabs", `"tabs" is not one of code, indent, spaces`},
		{"data:\n  label:\n    depth_from: indent", "needs data.label.code_col (the label column) and header.entity_code_row"},
		{"header:\n  entity_code_row: 1\ndata:\n  label:\n    code_col: A\n    depth_from: spaces\nhierarchy:\n  code_regex: '^(\\d+) (.+)$'", "exclude each other"},
		{"hierarchy:\n  code_regex: '^(.+)$'", "needs at least one code segment group"},
		{"hierarchy:\n  code_regex: '('", "hierarchy.code_regex"},
		{"hierarchy:\n  unnumbered: maybe", "hierarchy.unnumbered"},
		{"hierarchy:\n  section_totals:\n    style_only: sometimes", "style_only"},
		{"hierarchy:\n  section_totals:\n    sort_order: last", "hierarchy.section_totals.sort_order"},
		{"hierarchy:\n  section_totals:\n    missing_values: zero", "hierarchy.section_totals.missing_values"},
		{"hierarchy:\n  section_totals:\n    footer_regex: '('", "footer_regex"},
		{"statements:\n  - {name: GuV, first_row: 5}\n  - {name: guv, first_row: 3}", "statements[1].name: \"guv\" already names statements[0]"},
		{"statements:\n  - {name: A, first_row: 5}\n  - {name: B, first_row: 3}", "statements[1] (B) starts in row 3, inside or above statements[0] (A)"},
		{"data: {first_row: 2}\nstatements:\n  - {name: A, first_row: 5}", "data.first_row: the first row of statements[0] is the first data row"},
		{"statements:\n  - {name: A, first_row: 5, last_row: 4}", "statements[0].last_row 4 is before its first_row 5"},
		{"statements:\n  - {name: A, first_row: 5, hierarchy: {unnumbered: maybe}}", "statements[0].hierarchy.unnumbered: \"maybe\" is not one of"},
		{"statements:\n  - {first_row: 5}", "statements[0]: missing key name"},
		{"hierarchy:\n  calc_total_definitions:\n    EBIT: ['+']", "empty component"},
		{"hierarchy:\n  calc_total_definitions:\n    EBIT: 7", "must be a list"},
		{"meta:\n  period: 31.10.2026", "no YYYY-MM-DD date"},
		{"meta:\n  scenario: 'ACT 1'", "meta.scenario"},
		{"meta:\n  unit_factor: -1", "meta.unit_factor: must be >= 1, got -1"},
		{"values:\n  locale: fr", "values.locale"},
		{"manual_detection:\n  fill_colors: [yellow]", "no RRGGBB colour"},
		{"validation:\n  tolerance: '-1'", "validation.tolerance"},
		{"validation:\n  net_zero_regex: '['", "net_zero_regex"},
		{"[", "invalid config"},
	}
	for _, tt := range tests {
		_, err := Parse([]byte(tt.yaml))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("Parse(%q) err = %v, want %q", tt.yaml, err, tt.want)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil || !strings.Contains(err.Error(), "read config") {
		t.Errorf("missing file: %v", err)
	}
}

func TestCodeRegexOption(t *testing.T) {
	c, err := Parse([]byte("hierarchy:\n  code_regex: '^(K\\d+)(?:-(\\d+))?\\s+(.+)$'\n"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := c.HierarchyOptions()
	if err != nil || h.Codes == nil {
		t.Fatalf("Codes = %v, %v", h.Codes, err)
	}
	if code, text, ok := h.Codes.Parse("K10-2 Ausland"); !ok || code.String() != "K10.2" || text != "Ausland" {
		t.Errorf("Parse = %q %q %v", code, text, ok)
	}
	if h, _ := (&Config{}).HierarchyOptions(); h.Codes != nil {
		t.Error("no code_regex: built-in parser")
	}
}

func TestSkipHiddenOption(t *testing.T) {
	c, err := Parse([]byte("data:\n  skip_hidden: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	ov, _ := c.LayoutOverrides()
	h, _ := c.HierarchyOptions()
	if !ov.SkipHidden || !h.SkipHidden {
		t.Errorf("skip_hidden: layout %v, hierarchy %v", ov.SkipHidden, h.SkipHidden)
	}
	ov, _ = (&Config{}).LayoutOverrides()
	h, _ = (&Config{}).HierarchyOptions()
	if ov.SkipHidden || h.SkipHidden {
		t.Error("default must include hidden rows and columns")
	}
}

func TestDataEndOptions(t *testing.T) {
	c, err := Parse([]byte("data:\n  last_row: auto\n  last_row_marker: '(?i)^quelle'\n  empty_rows_end: 5\n"))
	if err != nil {
		t.Fatal(err)
	}
	ov, err := c.LayoutOverrides()
	if err != nil || ov.LastRowMarker == nil || !ov.LastRowMarker.MatchString("Quelle: SAP") || ov.EmptyRowsEnd != 5 || ov.LastRow != 0 {
		t.Errorf("overrides = %+v, %v", ov, err)
	}
}

func TestDepthFromOption(t *testing.T) {
	c, err := Parse([]byte("header:\n  entity_code_row: 1\ndata:\n  label:\n    code_col: A\n    depth_from: indent\n"))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := c.HierarchyOptions()
	ov, _ := c.LayoutOverrides()
	if h.DepthFrom != hierarchy.DepthFromIndent || ov.Codes == nil {
		t.Fatalf("depth_from: hierarchy %q, layout code test %v", h.DepthFrom, ov.Codes != nil)
	}
	if o, x := ov.Codes("Umsatzerlöse"); o || !x {
		t.Errorf("every label counts as a position row: %v %v", o, x)
	}
	if o, x := ov.Codes("  "); o || x {
		t.Errorf("an empty label is no position: %v %v", o, x)
	}
}

func TestSectionTotalOptions(t *testing.T) {
	c, err := Parse([]byte("hierarchy:\n  section_totals:\n    sort_order: footer\n    missing_values: sum_children\n"))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := c.HierarchyOptions()
	if h.Footer.SortOrder != "footer" || h.Footer.MissingValues != "sum_children" {
		t.Errorf("footer options = %+v", h.Footer)
	}
}

func TestSignsOption(t *testing.T) {
	c, err := Parse([]byte("hierarchy:\n  signs:\n    '3': -1\n    Personalaufwand: -1\n    '3.2': 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := c.HierarchyOptions()
	want := []hierarchy.SignOverride{{Ref: "3", Sign: -1}, {Ref: "Personalaufwand", Sign: -1}, {Ref: "3.2", Sign: 1}}
	if len(h.Signs) != 3 || h.Signs[0] != want[0] || h.Signs[1] != want[1] || h.Signs[2] != want[2] {
		t.Errorf("signs = %+v", h.Signs)
	}
	out, err := c.Marshal("x")
	if err != nil || !strings.Contains(string(out), "\"3\": -1") {
		t.Errorf("marshal = %s, %v", out, err)
	}
}

func TestSelectSheet(t *testing.T) {
	names := []string{"GuV", "Info"}
	idx := 1
	for _, tt := range []struct {
		c    Config
		want string
		err  bool
	}{
		{Config{}, "", false},
		{Config{Sheet: "Info"}, "Info", false},
		{Config{SheetIndex: &idx}, "Info", false},
		{Config{SheetIndex: func() *int { i := 5; return &i }()}, "", true},
	} {
		got, err := tt.c.SelectSheet(names)
		if got != tt.want || (err != nil) != tt.err {
			t.Errorf("SelectSheet(%+v) = %q, %v", tt.c, got, err)
		}
	}
}

// TestFromDetectedRoundTrip: the frozen config of the reference workbook
// parses again and keeps every key in order.
func TestFromDetectedRoundTrip(t *testing.T) {
	sh, err := excel.Load("../../testdata/GuV_Beispiel.xlsx", "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.Detect(sh)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := hierarchy.Build(sh, l, hierarchy.DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	c := FromDetected(nil, []string{"GuV"}, sh, l, tree)
	data, err := c.Marshal("test\nsecond line")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"# test\n# second line\n", "sheet: GuV", "value_cols: C:H", "header: Gesamt\n      type: corporate_group",
		`7. EBITDA: ["+3. Gesamtleistung", "+4", "+5", "+6"]`, "unit_factor: 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("config lacks %q:\n%s", want, text)
		}
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("written config does not parse: %v\n%s", err, text)
	}
	if len(back.Columns.Expect) != 6 || back.Columns.Expect[4].Type != "consolidation" || len(back.Hierarchy.CalcTotalDefinitions) != 6 ||
		back.Hierarchy.CalcTotalDefinitions[5].Name != "15. Jahresueberschuss" || back.Data.LastRow != 28 || len(back.Columns.Skip) != 0 {
		t.Errorf("round trip = %+v", back)
	}
	again, _ := back.Marshal("test\nsecond line")
	if string(again) != text {
		t.Errorf("marshal(parse(x)) != x:\n%s\n---\n%s", again, text)
	}
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Errorf("Load: %v", err)
	}
}

// TestREADMEConfigExample keeps the README's config example valid.
func TestREADMEConfigExample(t *testing.T) {
	data, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(data), "## Config")
	if !ok {
		t.Fatal("README has no Config section")
	}
	_, block, ok := strings.Cut(after, "```yaml\n")
	if !ok {
		t.Fatal("README Config section has no yaml block")
	}
	block, _, _ = strings.Cut(block, "```")
	c, err := Parse([]byte(block))
	if err != nil {
		t.Fatalf("README config example is invalid: %v", err)
	}
	if _, err := c.HierarchyOptions(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.LayoutOverrides(); err != nil {
		t.Fatal(err)
	}
}

func TestExampleLayoutConfig(t *testing.T) {
	c, err := Load("../../configs/example-layout.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.HierarchyOptions(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ValidateOptions(); err != nil {
		t.Fatal(err)
	}
	ov, err := c.LayoutOverrides()
	if err != nil || ov.HeaderRow != 1 || ov.FromCol != 3 || ov.ToCol != 8 || len(ov.Types) != 2 {
		t.Errorf("overrides = %+v, %v", ov, err)
	}
}
