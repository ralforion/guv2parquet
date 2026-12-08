package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
	"gopkg.in/yaml.v3"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/flatten"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
	"github.com/ralforion/guv2parquet/internal/model"
	"github.com/ralforion/guv2parquet/internal/validate"
)

// Config is the optional layout config (PLAN §4.1). Every key is optional;
// what is set overrides auto-detection, the rest is detected.
type Config struct {
	Sheet           string     `yaml:"sheet,omitempty"`
	SheetIndex      *int       `yaml:"sheet_index,omitempty"`
	Header          Header     `yaml:"header,omitempty"`
	Data            Data       `yaml:"data,omitempty"`
	Statements      Statements `yaml:"statements,omitempty"`
	Columns         Columns    `yaml:"columns,omitempty"`
	Hierarchy       Hierarchy  `yaml:"hierarchy,omitempty"`
	Meta            Meta       `yaml:"meta,omitempty"`
	Values          Values     `yaml:"values,omitempty"`
	ManualDetection Manual     `yaml:"manual_detection,omitempty"`
	Validation      Validation `yaml:"validation,omitempty"`
}

// Header: rows of the column headers.
type Header struct {
	EntityCodeRow int `yaml:"entity_code_row,omitempty"`
	EntityNameRow int `yaml:"entity_name_row,omitempty"`
	// EntityCodeCheckRow is a second row with the entity codes: a different
	// code there is a warning.
	EntityCodeCheckRow int `yaml:"entity_code_check_row,omitempty"`
	// GroupRows flag group membership per entity (1 / x), e.g. subgroups of
	// a consolidation; the row label names the group (entity_groups).
	GroupRows []int `yaml:"group_rows,omitempty"`
}

// Statement is a block of rows with its own numbering (balance sheet, P&L,
// KPIs, breakdowns stacked in one sheet): its positions carry the statement
// name, codes and calc-total definitions resolve within it, and its hierarchy
// keys override the top-level ones.
type Statement struct {
	Name      string    `yaml:"name"`
	FirstRow  int       `yaml:"first_row"`
	LastRow   int       `yaml:"last_row,omitempty"` // 0 = up to the next statement / the end of the data
	Hierarchy Hierarchy `yaml:"hierarchy,omitempty"`
}

// Statements are the blocks of the sheet, top-down.
type Statements []Statement

// Data: data rows, label columns, value columns.
type Data struct {
	FirstRow   int    `yaml:"first_row,omitempty"`
	LastRow    Row    `yaml:"last_row,omitempty"` // number or "auto"
	Label      Label  `yaml:"label,omitempty"`
	ValueCols  string `yaml:"value_cols,omitempty"`  // "C:Q"
	SkipHidden bool   `yaml:"skip_hidden,omitempty"` // hidden rows and columns are left out
	// last_row: auto ends the data area after empty_rows_end empty rows
	// (default 3) or before a label matching last_row_marker ("^Quelle").
	LastRowMarker string `yaml:"last_row_marker,omitempty"`
	EmptyRowsEnd  int    `yaml:"empty_rows_end,omitempty"`
}

// Label: where code and text are.
type Label struct {
	Mode      string `yaml:"mode,omitempty"` // combined | split
	CodeCol   string `yaml:"code_col,omitempty"`
	TextCol   string `yaml:"text_col,omitempty"`
	DepthFrom string `yaml:"depth_from,omitempty"` // code (default) | indent | spaces — sheets without numbering
}

// Columns: value-column selection and classification.
type Columns struct {
	Skip   []string  `yaml:"skip,omitempty"`   // header texts to ignore
	Types  TypeRules `yaml:"types,omitempty"`  // header regex → column type, in order
	Expect []Expect  `yaml:"expect,omitempty"` // contract: header (and type) per column
	EndAt  string    `yaml:"end_at,omitempty"` // the value columns end at the column with this header or name
}

// Expect is one contract entry, written by inspect --write-config.
type Expect struct {
	Col    string `yaml:"col"`
	Header string `yaml:"header"`
	Name   string `yaml:"name,omitempty"` // text in header.entity_name_row, if set
	Type   string `yaml:"type,omitempty"`
}

// Hierarchy: positions, calc totals, footers, "davon" rows.
type Hierarchy struct {
	MaxLevels            int           `yaml:"max_levels,omitempty"`
	CodeRegex            string        `yaml:"code_regex,omitempty"`  // custom code parser; groups = segments, last/named "text" = text
	CalcTotals           OptionalList  `yaml:"calc_totals,omitempty"` // [] = none (unset = defaults)
	GrandTotal           *string       `yaml:"grand_total,omitempty"`
	Unnumbered           string        `yaml:"unnumbered,omitempty"` // calc_total | skip | error
	SkipRowsRegex        *string       `yaml:"skip_rows_regex,omitempty"`
	RatioRowsRegex       *string       `yaml:"ratio_rows_regex,omitempty"` // percentage rows → record_type = ratio
	SectionTotals        SectionTotals `yaml:"section_totals,omitempty"`
	CalcTotalDefinitions Definitions   `yaml:"calc_total_definitions,omitempty"`
	Signs                Signs         `yaml:"signs,omitempty"` // position → -1: values shown positive but subtracted
}

// OptionalList is a list whose absence means "the defaults" and whose
// emptiness means "none" (calc_totals: [], fill_colors: []): unset stays nil,
// an empty list stays empty — and is written back as [] (omitempty only drops
// nil), so a written config keeps the switched-off defaults off.
type OptionalList []string

// IsZero is what yaml omitempty asks: only an unset list is left out.
func (l OptionalList) IsZero() bool { return l == nil }

// SignRule is one sign override.
type SignRule struct {
	Ref  string
	Sign int
}

// Signs is a YAML mapping position (code or name) → -1 / 1, in order.
type Signs []SignRule

// IsZero is what yaml omitempty asks: only unset signs are left out; {} (none,
// in a statement: instead of the top-level signs) is kept.
func (s Signs) IsZero() bool { return s == nil }

// UnmarshalYAML reads the mapping in order.
func (s *Signs) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: hierarchy.signs must be a mapping of position to -1 or 1", n.Line)
	}
	*s = Signs{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		v, err := strconv.Atoi(n.Content[i+1].Value)
		if err != nil || (v != 1 && v != -1) {
			return fmt.Errorf("line %d: hierarchy.signs[%s] must be -1 or 1, got %q", n.Content[i+1].Line, n.Content[i].Value, n.Content[i+1].Value)
		}
		*s = append(*s, SignRule{Ref: n.Content[i].Value, Sign: v})
	}
	return nil
}

// MarshalYAML writes the mapping in order.
func (s Signs) MarshalYAML() (any, error) {
	m := &yaml.Node{Kind: yaml.MappingNode}
	for _, r := range s {
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: r.Ref, Style: yaml.DoubleQuotedStyle}, scalar(strconv.Itoa(r.Sign)))
	}
	return m, nil
}

// SectionTotals: totals at the end of a section (PLAN §4.3).
type SectionTotals struct {
	Position         string  `yaml:"position,omitempty"` // auto | header | footer
	FooterRegex      *string `yaml:"footer_regex,omitempty"`
	UseFormulas      *bool   `yaml:"use_formulas,omitempty"`
	UseStyle         *bool   `yaml:"use_style,omitempty"`
	StyleOnly        string  `yaml:"style_only,omitempty"`         // accept | warn | ignore
	HeaderWithValues string  `yaml:"header_with_values,omitempty"` // keep_header | keep_footer | error
	SortOrder        string  `yaml:"sort_order,omitempty"`         // caption | footer
	MissingValues    string  `yaml:"missing_values,omitempty"`     // null | sum_children
}

// Meta: metadata columns.
type Meta struct {
	UnitFactor int32  `yaml:"unit_factor,omitempty"`
	Currency   string `yaml:"currency,omitempty"`
	Period     string `yaml:"period,omitempty"`   // YYYY-MM-DD; --period wins
	Scenario   string `yaml:"scenario,omitempty"` // --scenario wins
}

// Values: number parsing (PLAN §4.4).
type Values struct {
	DashAsZero *bool  `yaml:"dash_as_zero,omitempty"`
	Locale     string `yaml:"locale,omitempty"` // de | en
}

// Manual: manual-correction detection (PLAN §5).
type Manual struct {
	FillColors             OptionalList `yaml:"fill_colors,omitempty"` // [] = none (unset = defaults)
	HardcodedInFormulaRows *bool        `yaml:"hardcoded_in_formula_rows,omitempty"`
	Comments               *bool        `yaml:"comments,omitempty"`
}

// Validation: check parameters (PLAN §6).
type Validation struct {
	Tolerance    string  `yaml:"tolerance,omitempty"` // decimal, displayed unit
	NetZeroRegex *string `yaml:"net_zero_regex,omitempty"`
}

// Row is a row number or "auto" (0).
type Row int

// UnmarshalYAML accepts an integer or "auto".
func (r *Row) UnmarshalYAML(n *yaml.Node) error {
	if n.Value == "auto" {
		*r = 0
		return nil
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil || v < 1 {
		return fmt.Errorf("line %d: last_row must be a row number or auto, got %q", n.Line, n.Value)
	}
	*r = Row(v)
	return nil
}

// TypeRule maps a header regex to a column type.
type TypeRule struct {
	Pattern string
	Type    string
}

// TypeRules is a YAML mapping kept in document order (first match wins).
type TypeRules []TypeRule

// UnmarshalYAML reads the mapping in order.
func (r *TypeRules) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: columns.types must be a mapping of header regex to type", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		*r = append(*r, TypeRule{Pattern: n.Content[i].Value, Type: n.Content[i+1].Value})
	}
	return nil
}

// MarshalYAML writes the mapping in order.
func (r TypeRules) MarshalYAML() (any, error) {
	m := &yaml.Node{Kind: yaml.MappingNode}
	for _, t := range r {
		m.Content = append(m.Content, scalar(t.Pattern), scalar(t.Type))
	}
	return m, nil
}

// Definition is one calc-total definition: components like "+1", "-4",
// "+Rohergebnis" (section code or calc-total name/label with sign).
type Definition struct {
	Name       string
	Components []string
}

// Definitions is a YAML mapping kept in document order.
type Definitions []Definition

// IsZero is what yaml omitempty asks: only unset definitions are left out; {}
// (none, in a statement: instead of the top-level definitions) is kept.
func (d Definitions) IsZero() bool { return d == nil }

// UnmarshalYAML reads the mapping in order.
func (d *Definitions) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: calc_total_definitions must be a mapping of calc total to components", n.Line)
	}
	*d = Definitions{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		var comps []string
		if err := n.Content[i+1].Decode(&comps); err != nil {
			return fmt.Errorf("line %d: components of %q must be a list: %w", n.Content[i+1].Line, n.Content[i].Value, err)
		}
		*d = append(*d, Definition{Name: n.Content[i].Value, Components: comps})
	}
	return nil
}

// MarshalYAML writes the mapping in order, components as a flow list.
func (d Definitions) MarshalYAML() (any, error) {
	m := &yaml.Node{Kind: yaml.MappingNode}
	for _, def := range d {
		list := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, c := range def.Components {
			list.Content = append(list.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: c, Style: yaml.DoubleQuotedStyle})
		}
		m.Content = append(m.Content, scalar(def.Name), list)
	}
	return m, nil
}

func scalar(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: s} }

// ErrInvalid marks config errors.
var ErrInvalid = errors.New("invalid config")

// Load reads and validates a config file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse checks the YAML against the schema (CheckSchema: every problem with
// its line), decodes it strictly and validates what the schema cannot
// express (Validate).
func Parse(data []byte) (*Config, error) {
	if err := CheckSchema(data); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) { // empty file = empty config
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

var (
	colRe      = regexp.MustCompile(colPattern)
	scenarioRe = regexp.MustCompile(scenarioPattern)
	hexRe      = regexp.MustCompile(colorPattern)
)

// Validate checks every set key; all problems are returned joined.
func (c *Config) Validate() error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...)))
	}
	oneOf := func(key, v string, allowed ...string) {
		if v == "" {
			return
		}
		for _, a := range allowed {
			if v == a {
				return
			}
		}
		bad("%s: %q is not one of %s", key, v, strings.Join(allowed, ", "))
	}
	re := func(key string, p *string) {
		if p != nil && *p != "" {
			if _, err := regexp.Compile(*p); err != nil {
				bad("%s: %v", key, err)
			}
		}
	}
	col := func(key, v string) {
		if v != "" && !colRe.MatchString(v) {
			bad("%s: %q is no column letter", key, v)
		}
	}
	if c.Sheet != "" && c.SheetIndex != nil {
		bad("sheet and sheet_index are mutually exclusive")
	}
	if c.SheetIndex != nil && *c.SheetIndex < 0 {
		bad("sheet_index: must be >= 0")
	}
	for k, v := range map[string]int{"header.entity_code_row": c.Header.EntityCodeRow, "header.entity_name_row": c.Header.EntityNameRow, "data.first_row": c.Data.FirstRow} {
		if v < 0 {
			bad("%s: must be a row number", k)
		}
	}
	if c.Data.LastRow > 0 && c.Data.FirstRow > 0 && int(c.Data.LastRow) < c.Data.FirstRow {
		bad("data.last_row %d is before data.first_row %d", c.Data.LastRow, c.Data.FirstRow)
	}
	if c.Data.LastRow > 0 && (c.Data.LastRowMarker != "" || c.Data.EmptyRowsEnd != 0) {
		bad("data.last_row_marker / data.empty_rows_end only apply with last_row: auto")
	}
	re("data.last_row_marker", &c.Data.LastRowMarker)
	if c.Data.EmptyRowsEnd < 0 {
		bad("data.empty_rows_end: must be >= 1")
	}
	oneOf("data.label.mode", c.Data.Label.Mode, labelModes...)
	oneOf("data.label.depth_from", c.Data.Label.DepthFrom, depthFroms...)
	if c.depthMode() {
		if c.Data.Label.CodeCol == "" || c.Header.EntityCodeRow == 0 {
			bad("data.label.depth_from: %s needs data.label.code_col (the label column) and header.entity_code_row — without codes the layout cannot be detected", c.Data.Label.DepthFrom)
		}
		if c.Hierarchy.CodeRegex != "" {
			bad("data.label.depth_from: %s and hierarchy.code_regex exclude each other", c.Data.Label.DepthFrom)
		}
	}
	col("data.label.code_col", c.Data.Label.CodeCol)
	col("data.label.text_col", c.Data.Label.TextCol)
	if c.Data.Label.TextCol != "" && c.Data.Label.CodeCol == "" {
		bad("data.label.text_col needs data.label.code_col")
	}
	if c.Data.ValueCols != "" {
		if _, _, err := colRange(c.Data.ValueCols); err != nil {
			bad("data.value_cols: %v", err)
		}
	}
	for _, t := range c.Columns.Types {
		re("columns.types", &t.Pattern)
		oneOf("columns.types["+t.Pattern+"]", t.Type, allColumnTypes...)
	}
	for _, e := range c.Columns.Expect {
		if !colRe.MatchString(e.Col) {
			bad("columns.expect: %q is no column letter", e.Col)
		}
		oneOf("columns.expect["+e.Col+"].type", e.Type, allColumnTypes...)
	}
	validHierarchy := func(key string, h Hierarchy) {
		if h.MaxLevels != 0 && h.MaxLevels != hierarchy.MaxLevels {
			bad("%s.max_levels: only %d is supported", key, hierarchy.MaxLevels)
		}
		oneOf(key+".unnumbered", h.Unnumbered, unnumberedModes...)
		if h.CodeRegex != "" {
			if _, err := hierarchy.NewCodePattern(h.CodeRegex); err != nil {
				bad("%s.code_regex: %v", key, err)
			}
			if c.depthMode() && key != "hierarchy" {
				bad("data.label.depth_from: %s and %s.code_regex exclude each other", c.Data.Label.DepthFrom, key)
			}
		}
		re(key+".skip_rows_regex", h.SkipRowsRegex)
		re(key+".ratio_rows_regex", h.RatioRowsRegex)
		st := h.SectionTotals
		oneOf(key+".section_totals.position", st.Position, footerPositions...)
		oneOf(key+".section_totals.style_only", st.StyleOnly, styleOnlyModes...)
		oneOf(key+".section_totals.header_with_values", st.HeaderWithValues, headerWithValuesModes...)
		oneOf(key+".section_totals.sort_order", st.SortOrder, sortOrders...)
		oneOf(key+".section_totals.missing_values", st.MissingValues, missingValuesModes...)
		re(key+".section_totals.footer_regex", st.FooterRegex)
		for _, d := range h.CalcTotalDefinitions {
			for _, comp := range d.Components {
				if _, _, err := parseComponent(comp); err != nil {
					bad("%s.calc_total_definitions[%s]: %v", key, d.Name, err)
				}
			}
		}
	}
	validHierarchy("hierarchy", c.Hierarchy)
	if c.Header.EntityCodeCheckRow < 0 {
		bad("header.entity_code_check_row: must be a row number")
	}
	for _, r := range c.Header.GroupRows {
		if r < 1 {
			bad("header.group_rows: %d is no row number", r)
		}
	}
	if len(c.Statements) > 0 {
		if c.Data.FirstRow > 0 {
			bad("data.first_row: the first row of statements[0] is the first data row; remove data.first_row")
		}
		if last := c.Statements[len(c.Statements)-1]; last.LastRow > 0 && c.Data.LastRow > 0 {
			bad("data.last_row and the last_row of the last statement (%s) both end the data; keep one", last.Name)
		}
		if c.Data.LastRow > 0 && int(c.Data.LastRow) < c.Statements[len(c.Statements)-1].FirstRow {
			bad("data.last_row %d is before the first row of the last statement", c.Data.LastRow)
		}
	}
	names := map[string]int{}
	for i, st := range c.Statements {
		key := fmt.Sprintf("statements[%d]", i)
		name := strings.TrimSpace(st.Name)
		switch prev, dup := names[strings.ToLower(name)]; {
		case name == "":
			bad("%s.name: empty", key)
		case dup:
			bad("%s.name: %q already names statements[%d]", key, st.Name, prev)
		default:
			names[strings.ToLower(name)] = i
		}
		if st.FirstRow < 1 {
			bad("%s.first_row: must be a row number", key)
		}
		if st.LastRow != 0 && st.LastRow < st.FirstRow {
			bad("%s.last_row %d is before its first_row %d", key, st.LastRow, st.FirstRow)
		}
		if i > 0 {
			prev := c.Statements[i-1]
			if st.FirstRow <= prev.FirstRow || (prev.LastRow != 0 && st.FirstRow <= prev.LastRow) {
				bad("%s (%s) starts in row %d, inside or above statements[%d] (%s); statements go top-down without overlap", key, st.Name, st.FirstRow, i-1, prev.Name)
			}
		}
		validHierarchy(key+".hierarchy", st.Hierarchy)
	}
	if c.Meta.UnitFactor < 0 {
		bad("meta.unit_factor: must be positive")
	}
	if c.Meta.Period != "" {
		if _, err := time.Parse(time.DateOnly, c.Meta.Period); err != nil {
			bad("meta.period: %q is no YYYY-MM-DD date", c.Meta.Period)
		}
	}
	if c.Meta.Scenario != "" && !scenarioRe.MatchString(c.Meta.Scenario) {
		bad("meta.scenario: %q (letters, digits, _ and - only)", c.Meta.Scenario)
	}
	oneOf("values.locale", c.Values.Locale, locales...)
	for _, f := range c.ManualDetection.FillColors {
		if !hexRe.MatchString(f) {
			bad("manual_detection.fill_colors: %q is no RRGGBB colour", f)
		}
	}
	if c.Validation.Tolerance != "" {
		if d, err := model.ParseDecimal(c.Validation.Tolerance); err != nil || d.Sign() < 0 {
			bad("validation.tolerance: %q is no non-negative number", c.Validation.Tolerance)
		}
	}
	re("validation.net_zero_regex", c.Validation.NetZeroRegex)
	return errors.Join(errs...)
}

// colRange parses "C:Q" (or a single "C") into column numbers; an open range
// "C:" ends at the last used column (to = 0).
func colRange(s string) (from, to int, err error) {
	a, b, found := strings.Cut(strings.ReplaceAll(s, " ", ""), ":")
	if !found {
		b = a
	}
	if found && b == "" {
		if from, err = excelize.ColumnNameToNumber(a); err != nil {
			return 0, 0, fmt.Errorf("%q: %w", s, err)
		}
		return from, 0, nil
	}
	if from, err = excelize.ColumnNameToNumber(a); err != nil {
		return 0, 0, fmt.Errorf("%q: %w", s, err)
	}
	if to, err = excelize.ColumnNameToNumber(b); err != nil {
		return 0, 0, fmt.Errorf("%q: %w", s, err)
	}
	if to < from {
		return 0, 0, fmt.Errorf("%q: end before start", s)
	}
	return from, to, nil
}

// columnTypeAliases maps the column types' names before v0.6.0 to the current
// ones, so older configs keep working.
var columnTypeAliases = map[string]layout.ColumnType{
	"elimination":  layout.Consolidation,
	"consolidated": layout.CorporateGroup,
}

// columnType returns the column type of a config value, old names mapped.
func columnType(s string) layout.ColumnType {
	if t, ok := columnTypeAliases[s]; ok {
		return t
	}
	return layout.ColumnType(s)
}

// parseComponent splits "+4" / "-Rohergebnis" / "4" into sign and reference.
func parseComponent(s string) (int, string, error) {
	s = strings.TrimSpace(s)
	sign := 1
	switch {
	case strings.HasPrefix(s, "+"):
		s = s[1:]
	case strings.HasPrefix(s, "-"), strings.HasPrefix(s, "−"):
		sign, s = -1, strings.TrimLeft(s, "-−")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, "", fmt.Errorf("empty component")
	}
	return sign, s, nil
}

func colNumber(s string) int {
	n, _ := excelize.ColumnNameToNumber(s) // validated
	return n
}

func (c *Config) depthMode() bool {
	return c.Data.Label.DepthFrom == hierarchy.DepthFromIndent || c.Data.Label.DepthFrom == hierarchy.DepthFromSpaces
}

// SelectSheet returns the configured sheet name for a workbook, "" if not set.
func (c *Config) SelectSheet(names []string) (string, error) {
	if c.SheetIndex != nil {
		if *c.SheetIndex >= len(names) {
			return "", fmt.Errorf("%w: sheet_index %d, but the workbook has %d sheets", ErrInvalid, *c.SheetIndex, len(names))
		}
		return names[*c.SheetIndex], nil
	}
	return c.Sheet, nil
}

// LayoutOverrides converts the layout keys.
func (c *Config) LayoutOverrides() (layout.Overrides, error) {
	ov := layout.Overrides{
		HeaderRow: c.Header.EntityCodeRow, NameRow: c.Header.EntityNameRow,
		FirstRow: c.Data.FirstRow, LastRow: int(c.Data.LastRow),
		Mode: layout.LabelMode(c.Data.Label.Mode), Skip: c.Columns.Skip, SkipHidden: c.Data.SkipHidden,
		EmptyRowsEnd: c.Data.EmptyRowsEnd,
		CheckRow:     c.Header.EntityCodeCheckRow, GroupRows: c.Header.GroupRows,
	}
	if n := len(c.Statements); n > 0 { // the statements span the data area
		ov.FirstRow = c.Statements[0].FirstRow
		if last := c.Statements[n-1]; last.LastRow > 0 {
			ov.LastRow = last.LastRow
		} else if ov.LastRow == 0 {
			ov.EndScanFrom = last.FirstRow // last_row: auto ends the last statement
		}
	}
	if c.Data.LastRowMarker != "" {
		re, err := regexp.Compile(c.Data.LastRowMarker)
		if err != nil {
			return ov, fmt.Errorf("%w: data.last_row_marker: %v", ErrInvalid, err)
		}
		ov.LastRowMarker = re
	}
	if c.Data.Label.CodeCol != "" {
		ov.CodeCol = colNumber(c.Data.Label.CodeCol)
		if c.Data.Label.TextCol != "" {
			ov.TextCol = colNumber(c.Data.Label.TextCol)
		}
	}
	if c.Data.ValueCols != "" {
		from, to, err := colRange(c.Data.ValueCols)
		if err != nil {
			return ov, err
		}
		ov.FromCol, ov.ToCol = from, to
	}
	ov.EndAt = c.Columns.EndAt
	for _, t := range c.Columns.Types {
		re, err := regexp.Compile(t.Pattern)
		if err != nil {
			return ov, fmt.Errorf("%w: columns.types: %v", ErrInvalid, err)
		}
		ov.Types = append(ov.Types, layout.TypeRule{Pattern: re, Type: columnType(t.Type)})
	}
	for _, e := range c.Columns.Expect {
		ov.Expect = append(ov.Expect, layout.ExpectedHeader{Col: colNumber(e.Col), Header: e.Header, Name: e.Name, Type: columnType(e.Type)})
	}
	if c.depthMode() { // no codes: every labelled row is a position row for the data-row detection
		ov.Codes = func(label string) (bool, bool) { return false, strings.TrimSpace(label) != "" }
	}
	if c.Hierarchy.CodeRegex != "" { // the custom codes also drive layout detection
		p, err := hierarchy.NewCodePattern(c.Hierarchy.CodeRegex)
		if err != nil {
			return ov, fmt.Errorf("%w: hierarchy.code_regex: %v", ErrInvalid, err)
		}
		ov.Codes = func(label string) (bool, bool) {
			_, text, ok := p.Parse(label)
			return ok && text == "", ok && text != ""
		}
	}
	return ov, nil
}

// HierarchyOptions returns the defaults with the configured top-level
// hierarchy keys applied.
func (c *Config) HierarchyOptions() (hierarchy.Options, error) {
	return c.hierarchyOptions(c.Hierarchy)
}

// StatementSpec is one statement with its rows and hierarchy options.
type StatementSpec struct {
	Name              string
	FirstRow, LastRow int // LastRow 0 = to the end of the data area
	Options           hierarchy.Options
}

// StatementSpecs returns the statements (nil without), each with the
// top-level hierarchy keys overridden by its own; a statement without
// last_row ends before the next one.
func (c *Config) StatementSpecs() ([]StatementSpec, error) {
	var specs []StatementSpec
	for i, st := range c.Statements {
		o, err := c.hierarchyOptions(MergeHierarchy(c.Hierarchy, st.Hierarchy))
		if err != nil {
			return nil, fmt.Errorf("statement %s: %w", st.Name, err)
		}
		last := st.LastRow
		if last == 0 && i+1 < len(c.Statements) {
			last = c.Statements[i+1].FirstRow - 1
		}
		specs = append(specs, StatementSpec{Name: strings.TrimSpace(st.Name), FirstRow: st.FirstRow, LastRow: last, Options: o})
	}
	return specs, nil
}

// MergeHierarchy returns base with every key that over sets replaced (key by
// key, section_totals too); a list or mapping replaces the whole one —
// calc_total_definitions: {} means none in this statement.
func MergeHierarchy(base, over Hierarchy) Hierarchy {
	out := base
	mergeFields(reflect.ValueOf(&out).Elem(), reflect.ValueOf(over))
	return out
}

func mergeFields(dst, src reflect.Value) {
	for i := range src.NumField() {
		f := src.Field(i)
		switch {
		case f.Kind() == reflect.Struct:
			mergeFields(dst.Field(i), f)
		case !f.IsZero():
			dst.Field(i).Set(f)
		}
	}
}

func (c *Config) hierarchyOptions(h Hierarchy) (hierarchy.Options, error) {
	o := hierarchy.DefaultOptions()
	if h.CalcTotals != nil {
		o.CalcTotals = []string(h.CalcTotals)
	}
	// the hierarchy heuristics read amounts exactly as the output does
	if c.Values.Locale != "" {
		o.Amounts.Locale = c.Values.Locale
	}
	if c.Values.DashAsZero != nil {
		o.Amounts.DashAsZero = *c.Values.DashAsZero
	}
	if h.GrandTotal != nil {
		o.GrandTotal = *h.GrandTotal
	}
	o.SkipHidden = c.Data.SkipHidden
	for _, s := range h.Signs {
		o.Signs = append(o.Signs, hierarchy.SignOverride{Ref: s.Ref, Sign: s.Sign})
	}
	o.DepthFrom = c.Data.Label.DepthFrom
	if h.CodeRegex != "" {
		p, err := hierarchy.NewCodePattern(h.CodeRegex)
		if err != nil {
			return o, fmt.Errorf("%w: hierarchy.code_regex: %v", ErrInvalid, err)
		}
		o.Codes = p
	}
	switch h.Unnumbered {
	case "calc_total":
		o.Unnumbered = hierarchy.AttachCalcTotal
	case "skip", "warn+skip":
		o.Unnumbered = hierarchy.WarnSkip
	case "error":
		o.Unnumbered = hierarchy.Fail
	}
	if h.SkipRowsRegex != nil {
		o.Thereof = nil
		if *h.SkipRowsRegex != "" {
			re, err := regexp.Compile(*h.SkipRowsRegex)
			if err != nil {
				return o, fmt.Errorf("%w: hierarchy.skip_rows_regex: %v", ErrInvalid, err)
			}
			o.Thereof = re
		}
	}
	if h.RatioRowsRegex != nil {
		o.Ratio = nil
		if *h.RatioRowsRegex != "" {
			re, err := regexp.Compile(*h.RatioRowsRegex)
			if err != nil {
				return o, fmt.Errorf("%w: hierarchy.ratio_rows_regex: %v", ErrInvalid, err)
			}
			o.Ratio = re
		}
	}
	st := h.SectionTotals
	if st.Position != "" {
		o.Footer.Position = st.Position
	}
	if st.FooterRegex != nil {
		o.Footer.Regex = nil
		if *st.FooterRegex != "" {
			re, err := regexp.Compile(*st.FooterRegex)
			if err != nil {
				return o, fmt.Errorf("%w: hierarchy.section_totals.footer_regex: %v", ErrInvalid, err)
			}
			o.Footer.Regex = re
		}
	}
	if st.UseFormulas != nil {
		o.Footer.UseFormulas = *st.UseFormulas
	}
	if st.UseStyle != nil {
		o.Footer.UseStyle = *st.UseStyle
	}
	if st.StyleOnly != "" {
		o.Footer.StyleOnly = st.StyleOnly
	}
	if st.HeaderWithValues != "" {
		o.Footer.HeaderWithValues = st.HeaderWithValues
	}
	if st.SortOrder != "" {
		o.Footer.SortOrder = st.SortOrder
	}
	if st.MissingValues != "" {
		o.Footer.MissingValues = st.MissingValues
	}
	for _, d := range h.CalcTotalDefinitions {
		def := hierarchy.ConfigDefinition{Name: d.Name}
		for _, comp := range d.Components {
			sign, ref, err := parseComponent(comp)
			if err != nil {
				return o, fmt.Errorf("%w: calc_total_definitions[%s]: %v", ErrInvalid, d.Name, err)
			}
			def.Components = append(def.Components, hierarchy.ConfigComponent{Sign: sign, Ref: ref})
		}
		o.CalcDefinitions = append(o.CalcDefinitions, def)
	}
	return o, nil
}

// ValueOptions returns the number-parsing options.
func (c *Config) ValueOptions() flatten.ValueOptions {
	o := flatten.DefaultValueOptions()
	if c.Values.DashAsZero != nil {
		o.DashAsZero = *c.Values.DashAsZero
	}
	if c.Values.Locale != "" {
		o.Locale = c.Values.Locale
	}
	return o
}

// ManualOptions returns the manual-detection options.
func (c *Config) ManualOptions() flatten.ManualOptions {
	o := flatten.DefaultManualOptions()
	m := c.ManualDetection
	if m.FillColors != nil {
		o.FillColors = []string(m.FillColors)
	}
	if m.HardcodedInFormulaRows != nil {
		o.HardcodedInFormulaRows = *m.HardcodedInFormulaRows
	}
	if m.Comments != nil {
		o.Comments = *m.Comments
	}
	return o
}

// ValidateOptions returns the validation options.
func (c *Config) ValidateOptions() (validate.Options, error) {
	o := validate.DefaultOptions()
	if c.Validation.Tolerance != "" {
		d, err := model.ParseDecimal(c.Validation.Tolerance)
		if err != nil {
			return o, fmt.Errorf("%w: validation.tolerance: %v", ErrInvalid, err)
		}
		o.Tolerance = d
	}
	if p := c.Validation.NetZeroRegex; p != nil {
		o.NetZero = nil
		if *p != "" {
			re, err := regexp.Compile(*p)
			if err != nil {
				return o, fmt.Errorf("%w: validation.net_zero_regex: %v", ErrInvalid, err)
			}
			o.NetZero = re
		}
	}
	return o, nil
}

// Period returns meta.period as a date, nil if unset.
func (c *Config) Period() *time.Time {
	if c.Meta.Period == "" {
		return nil
	}
	p, err := time.Parse(time.DateOnly, c.Meta.Period)
	if err != nil {
		return nil // validated
	}
	return &p
}

// FromDetected builds a config that freezes what was detected (inspect
// --write-config) on top of the config the detection ran with (base; nil =
// none): sheet, rows, label and value columns, the header and type of every
// value column as contract, and the calc-total definitions are written as
// detected; every other key of base — signs, units, currency, locale, hidden
// rows, code_regex, section totals, validation, … — is kept, so converting
// with the written config gives the same output as with base. Non-value
// columns inside the value range are added to columns.skip. Definitions are
// written in sheet terms (as in the formulas), since hierarchy.signs applies
// to them again when the config is used.
func FromDetected(base *Config, sheets []string, sh *excel.Sheet, l *layout.Layout, t *hierarchy.Tree) *Config {
	c := &Config{}
	if base != nil {
		c = base.clone()
	}
	// the sheet that was inspected: a configured sheet_index stays the
	// selector only while it still selects that sheet (--sheet may have
	// chosen another one); otherwise the sheet is frozen by name
	if i := c.SheetIndex; i != nil && (*i < 0 || *i >= len(sheets) || sheets[*i] != l.Sheet) {
		c.SheetIndex = nil
	}
	c.Sheet = ""
	if c.SheetIndex == nil {
		c.Sheet = l.Sheet
	}
	c.Header.EntityCodeRow = l.HeaderRow
	statements := len(c.Statements) > 0
	if !statements { // with statements, their rows are the data area
		c.Data.FirstRow = l.FirstDataRow
	}
	if (!statements || c.Statements[len(c.Statements)-1].LastRow == 0) &&
		(c.Data.LastRow != 0 || (c.Data.LastRowMarker == "" && c.Data.EmptyRowsEnd == 0)) {
		c.Data.LastRow = Row(l.LastDataRow) // a configured end marker keeps last_row: auto
	}
	c.Data.Label.Mode, c.Data.Label.CodeCol, c.Data.Label.TextCol = string(l.LabelMode), excelizeName(l.CodeCol), ""
	if l.TextCol != l.CodeCol {
		c.Data.Label.TextCol = excelizeName(l.TextCol)
	}
	c.Columns.Expect = nil
	if n := len(l.ValueCols); n > 0 {
		c.Data.ValueCols = l.ValueCols[0].Letter + ":" + l.ValueCols[n-1].Letter
		if c.Columns.EndAt != "" { // the end column decides where the values end
			c.Data.ValueCols = l.ValueCols[0].Letter + ":"
		}
	}
	byCol := map[int]layout.ValueColumn{}
	for _, vc := range l.ValueCols {
		byCol[vc.Col] = vc
	}
	if n := len(l.ValueCols); n > 0 {
		seen := map[string]bool{}
		for _, h := range c.Columns.Skip {
			seen[strings.Join(strings.Fields(h), " ")] = true
		}
		for col := l.ValueCols[0].Col; col <= l.ValueCols[n-1].Col; col++ {
			name := ""
			if c.Header.EntityNameRow > 0 {
				name = strings.Join(strings.Fields(sh.Resolved(c.Header.EntityNameRow, col).Value), " ")
			}
			if vc, ok := byCol[col]; ok {
				c.Columns.Expect = append(c.Columns.Expect, Expect{Col: vc.Letter, Header: vc.Header, Name: name, Type: string(vc.Type)})
				continue
			}
			if slices.Contains(l.EmptyCols, col) {
				continue // spacer: left out without a skip entry
			}
			h := strings.Join(strings.Fields(sh.Resolved(l.HeaderRow, col).Value), " ")
			if h == "" {
				h = name // columns.skip matches the name row, too
			}
			if !seen[h] {
				seen[h] = true
				c.Columns.Skip = append(c.Columns.Skip, h)
			}
		}
	}
	defs := hierarchy.DefaultOptions()
	if c.Hierarchy.CalcTotals == nil {
		c.Hierarchy.CalcTotals = OptionalList(defs.CalcTotals)
	}
	if c.Hierarchy.GrandTotal == nil {
		c.Hierarchy.GrandTotal = &defs.GrandTotal
	}
	// definitions per statement (each written, {} for none, so none
	// inherits the top-level ones); without statements at the top level
	c.Hierarchy.CalcTotalDefinitions = nil
	for i := range c.Statements {
		c.Statements[i].Hierarchy.CalcTotalDefinitions = Definitions{}
	}
	stmt := map[string]int{}
	for i, st := range c.Statements {
		stmt[strings.TrimSpace(st.Name)] = i
	}
	for _, n := range t.Nodes {
		if n.Type != hierarchy.CalcTotal || n.Calc == nil {
			continue
		}
		d := Definition{Name: n.Label}
		for _, comp := range n.Calc.Components {
			sign := comp.SheetSign
			if sign == 0 { // tree without applySigns (tests)
				sign = comp.Sign
			}
			prefix := "+"
			if sign < 0 {
				prefix = "-"
			}
			d.Components = append(d.Components, prefix+comp.Code)
		}
		if i, ok := stmt[n.Statement]; ok && statements {
			c.Statements[i].Hierarchy.CalcTotalDefinitions = append(c.Statements[i].Hierarchy.CalcTotalDefinitions, d)
			continue
		}
		c.Hierarchy.CalcTotalDefinitions = append(c.Hierarchy.CalcTotalDefinitions, d)
	}
	if c.Meta.UnitFactor == 0 {
		c.Meta.UnitFactor = 1
	}
	return c
}

// clone deep-copies the config (slices and pointers included), so freezing
// never changes the config that is in use.
func (c *Config) clone() *Config {
	d := *c
	d.SheetIndex = clonePtr(c.SheetIndex)
	d.Header.GroupRows = slices.Clone(c.Header.GroupRows)
	d.Columns.Skip = slices.Clone(c.Columns.Skip)
	d.Columns.Types = slices.Clone(c.Columns.Types)
	d.Columns.Expect = slices.Clone(c.Columns.Expect)
	d.Hierarchy = c.Hierarchy.clone()
	d.Statements = nil
	for _, st := range c.Statements {
		st.Hierarchy = st.Hierarchy.clone()
		d.Statements = append(d.Statements, st)
	}
	d.Values.DashAsZero = clonePtr(c.Values.DashAsZero)
	d.ManualDetection.FillColors = slices.Clone(c.ManualDetection.FillColors)
	d.ManualDetection.HardcodedInFormulaRows = clonePtr(c.ManualDetection.HardcodedInFormulaRows)
	d.ManualDetection.Comments = clonePtr(c.ManualDetection.Comments)
	d.Validation.NetZeroRegex = clonePtr(c.Validation.NetZeroRegex)
	return &d
}

// clone deep-copies the hierarchy keys; nil stays nil (unset), empty stays
// empty (none).
func (h Hierarchy) clone() Hierarchy {
	d := h
	d.CalcTotals = cloneKeepEmpty(h.CalcTotals)
	d.GrandTotal = clonePtr(h.GrandTotal)
	d.SkipRowsRegex = clonePtr(h.SkipRowsRegex)
	d.RatioRowsRegex = clonePtr(h.RatioRowsRegex)
	d.Signs = cloneKeepEmpty(h.Signs)
	d.CalcTotalDefinitions = nil
	if h.CalcTotalDefinitions != nil {
		d.CalcTotalDefinitions = Definitions{}
	}
	for _, def := range h.CalcTotalDefinitions {
		d.CalcTotalDefinitions = append(d.CalcTotalDefinitions, Definition{Name: def.Name, Components: slices.Clone(def.Components)})
	}
	st := &d.SectionTotals
	st.FooterRegex, st.UseFormulas, st.UseStyle = clonePtr(st.FooterRegex), clonePtr(st.UseFormulas), clonePtr(st.UseStyle)
	return d
}

// cloneKeepEmpty is slices.Clone that keeps an empty list empty (not nil).
func cloneKeepEmpty[S ~[]E, E any](s S) S {
	if s == nil {
		return nil
	}
	return append(S{}, s...)
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func excelizeName(col int) string {
	n, err := excelize.ColumnNumberToName(col)
	if err != nil {
		return ""
	}
	return n
}

// Marshal renders the config as YAML with a header comment.
func (c *Config) Marshal(comment string) ([]byte, error) {
	var buf bytes.Buffer
	for _, line := range strings.Split(strings.TrimSpace(comment), "\n") {
		buf.WriteString("# " + line + "\n")
	}
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(c); err != nil {
		return nil, fmt.Errorf("encode config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode config: %w", err)
	}
	return buf.Bytes(), nil
}
