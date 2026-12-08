package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// Schema is the subset of JSON Schema (draft-07) the config needs. It is
// generated from the config structs (see buildSchema), written to
// configs/guv2parquet.schema.json for editors, and checked by CheckSchema
// before a config is used.
type Schema struct {
	Schema               string             `json:"$schema,omitempty"`
	Title                string             `json:"title,omitempty"`
	Description          string             `json:"description,omitempty"`
	Type                 typeList           `json:"type,omitempty"`
	Enum                 []any              `json:"enum,omitempty"`
	Pattern              string             `json:"pattern,omitempty"`
	Minimum              *int64             `json:"minimum,omitempty"`
	Maximum              *int64             `json:"maximum,omitempty"`
	MinItems             int                `json:"minItems,omitempty"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	AdditionalProperties any                `json:"additionalProperties,omitempty"` // false or *Schema
	Items                *Schema            `json:"items,omitempty"`
	AnyOf                []*Schema          `json:"anyOf,omitempty"`

	hint    string         // problem text when Pattern or AnyOf fail; %q = the value
	pattern *regexp.Regexp // compiled Pattern
}

// typeList is "type": one name, or a list of names.
type typeList []string

// MarshalJSON writes a single type as a plain string.
func (t typeList) MarshalJSON() ([]byte, error) {
	if len(t) == 1 {
		return json.Marshal(t[0])
	}
	return json.Marshal([]string(t))
}

// field documents one config key: its description and what the schema can
// check. Everything across keys (sheet vs sheet_index, last_row before
// first_row, regex syntax, …) stays in Config.Validate.
type field struct {
	desc    string
	enum    []string // allowed strings
	ints    []int64  // allowed integers
	pattern string   // for strings (items of a list)
	hint    string   // problem text when pattern fails, %q = value
	min     *int64
	text    bool // a number is fine, too: YAML reads 1000 or +1 as numbers, the config uses the text
}

func minimum(v int64) *int64 { return &v }

var (
	labelModes  = []string{"combined", "split"}
	depthFroms  = []string{hierarchy.DepthFromCode, hierarchy.DepthFromIndent, hierarchy.DepthFromSpaces}
	columnTypes = []string{string(layout.Entity), string(layout.Consolidation), string(layout.CorporateGroup), string(layout.Sum)}
	// legacyColumnTypes are the names before v0.6.0, still read (columnTypeAliases)
	legacyColumnTypes     = []string{"elimination", "consolidated"}
	allColumnTypes        = append(slices.Clone(columnTypes), legacyColumnTypes...)
	unnumberedModes       = []string{"calc_total", "skip", "warn+skip", "error"}
	footerPositions       = []string{"auto", "header", "footer"}
	styleOnlyModes        = []string{"accept", "warn", "ignore"}
	headerWithValuesModes = []string{"keep_header", "keep_footer", "error"}
	sortOrders            = []string{"caption", "footer"}
	missingValuesModes    = []string{"null", "sum_children"}
	locales               = []string{"de", "en"}
)

const (
	colPattern      = `^[A-Za-z]{1,3}$`
	colHint         = `%q is no column letter`
	numberPattern   = `^\s*\+?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?\s*$` // non-negative model.ParseDecimal input
	scenarioPattern = `^[A-Za-z0-9_-]+$`
	colorPattern    = `^#?[0-9A-Fa-f]{6}$`
)

// fields describes every key of Config by its YAML path; "[]" marks the
// items of a list. buildSchema fails on a key without entry or an entry
// without key, so new config keys cannot miss the schema.
var fields = map[string]field{
	"sheet":                        {desc: "Sheet to read, by name. --sheet wins; excludes sheet_index.", text: true},
	"sheet_index":                  {desc: "Sheet to read, 0-based. Excludes sheet.", min: minimum(0)},
	"header":                       {desc: "Rows of the value-column headers."},
	"header.entity_code_row":       {desc: `Row with the value-column headers, e.g. "BU 1 Industrie (PC 1000)".`, min: minimum(1)},
	"header.entity_name_row":       {desc: "Optional second header row with the entity names.", min: minimum(1)},
	"header.entity_code_check_row": {desc: "Optional second row with the entity codes: a code that differs from entity_code_row is a warning.", min: minimum(1)},
	"header.group_rows": {desc: "Rows flagging group membership per entity (1 / x), e.g. subgroups of a consolidation; " +
		`the row label names the group ("Teilkonzern Nord = 1" → Teilkonzern Nord), entity_groups lists the entity's groups.`, min: minimum(1)},

	"data":                 {desc: "Data rows, label columns and value columns."},
	"data.first_row":       {desc: "First data row.", min: minimum(1)},
	"data.last_row":        {desc: "Last data row, or auto: until empty_rows_end empty rows, a label matching last_row_marker, or the end of the sheet."},
	"data.last_row_marker": {desc: "With last_row: auto, a label matching this regex ends the data (the row is excluded), e.g. (?i)^quelle."},
	"data.empty_rows_end":  {desc: "With last_row: auto, this many empty rows end the data (default 3).", min: minimum(1)},
	"data.label":           {desc: "Where position code and text are."},
	"data.label.mode":      {desc: `split = code column + text column; combined = "2.1 Text" in one cell.`, enum: labelModes},
	"data.label.code_col":  {desc: "Column of the position codes (combined mode: of the labels), e.g. A.", pattern: colPattern, hint: colHint},
	"data.label.text_col":  {desc: "Column of the position texts in split mode, e.g. B.", pattern: colPattern, hint: colHint},
	"data.label.depth_from": {desc: "Where the level comes from: code (default), or the Excel indent / leading spaces of the label " +
		"for sheets without position numbers (needs code_col = label column and header.entity_code_row).", enum: depthFroms},
	"data.value_cols": {desc: "Range of the value columns, e.g. C:H, or D: up to the last used column (with columns.end_at). Every column in it is a value column, minus columns.skip and empty spacer columns.",
		pattern: `^\s*[A-Za-z]{1,3}\s*(:\s*([A-Za-z]{1,3})?\s*)?$`, hint: `%q is no column range like C:H or D:`},
	"data.skip_hidden": {desc: "Leave hidden rows and columns out."},

	"statements": {desc: "Blocks of rows with their own numbering, top-down (balance sheet, P&L, KPIs, breakdowns in one sheet): " +
		"the statement column names the block, codes and calc-total definitions resolve within it. Replaces data.first_row."},
	"statements[].name":      {desc: "Statement name, e.g. Bilanz, GuV (column statement).", text: true},
	"statements[].first_row": {desc: "First row of the statement.", min: minimum(1)},
	"statements[].last_row":  {desc: "Last row of the statement; default: the row before the next statement, for the last one the end of the data (data.last_row).", min: minimum(1)},
	"statements[].hierarchy": {desc: "Hierarchy keys for this statement; each key set here replaces the top-level one (calc_total_definitions: {} = none)."},

	"columns":        {desc: "Selection and classification of the value columns."},
	"columns.skip":   {desc: "Header texts of value columns to ignore, e.g. Kommentar.", text: true},
	"columns.types":  {desc: "Header regex → column type, in order; the first match wins, before the built-in rules."},
	"columns.expect": {desc: "Contract, written by inspect --write-config: a changed header (or type) fails the run."},
	"columns.end_at": {desc: "The value columns end at the first column whose header or name is this text (case-insensitive), e.g. Gesamt-Konzern; " +
		"that column is included, columns after it are not read. Not found = error.", text: true},
	"columns.expect[].col":    {desc: "Column letter.", pattern: colPattern, hint: colHint},
	"columns.expect[].header": {desc: "Expected header text.", text: true},
	"columns.expect[].name":   {desc: "Expected text in header.entity_name_row.", text: true},
	"columns.expect[].type":   {desc: "Expected column type (elimination / consolidated: old names of consolidation / corporate_group).", enum: allColumnTypes},

	"hierarchy":            {desc: `Positions, calc totals, footer totals and "davon" rows.`},
	"hierarchy.max_levels": {desc: "Number of levels (lvl1..lvl4); only 4 is supported.", ints: []int64{4}},
	"hierarchy.code_regex": {desc: "Custom code parser: the capture groups are the code segments, the last group (or one named text) is the text. " +
		"The built-in parser already handles 1. / 1.1 / IV. / A.II / 2.1.a."},
	"hierarchy.calc_totals":     {desc: "Names of unnumbered calc totals, e.g. EBITDA.", text: true},
	"hierarchy.grand_total":     {desc: "Name of the grand total row, e.g. Jahresergebnis.", text: true},
	"hierarchy.unnumbered":      {desc: "Other unnumbered rows: calc_total (with a warning), skip / warn+skip, or error.", enum: unnumberedModes},
	"hierarchy.skip_rows_regex": {desc: `Rows matching this regex (e.g. davon) are kept as record_type = thereof; "" switches it off.`},
	"hierarchy.ratio_rows_regex": {desc: `Unnumbered percentage rows (default (?i)^\s*in\s*%: "in %", "in % vom Umsatz") are kept as record_type = ratio ` +
		`below the position above them, unit_factor 1, never summed; "" switches it off.`},
	"hierarchy.section_totals":                    {desc: "Totals at the end of a section (footers)."},
	"hierarchy.section_totals.position":           {desc: "auto / footer = recognise footer totals; header = never.", enum: footerPositions},
	"hierarchy.section_totals.footer_regex":       {desc: `Footer label regex; a named group ref names the section. "" switches the text signal off.`},
	"hierarchy.section_totals.use_formulas":       {desc: "SUM ranges / + references that cover one open section mark a footer."},
	"hierarchy.section_totals.use_style":          {desc: "Bold, top border or double underline as supporting signal."},
	"hierarchy.section_totals.style_only":         {desc: "Footer recognised by position / style only: accept, warn or ignore.", enum: styleOnlyModes},
	"hierarchy.section_totals.header_with_values": {desc: "Caption and footer both have values: keep_header, keep_footer or error.", enum: headerWithValuesModes},
	"hierarchy.section_totals.sort_order":         {desc: "sort_order of a section with footer: caption, or footer (the total below its children).", enum: sortOrders},
	"hierarchy.section_totals.missing_values":     {desc: "Caption without values and a footer: null (with a warning) or sum_children (total_position = computed).", enum: missingValuesModes},
	"hierarchy.calc_total_definitions": {desc: "Calc total → its components; decisive (calc_source = config). " +
		`A component is a section code or calc-total name with sign, e.g. ["+1", "-4", "+EBITDA"]; [] = a calc total without definition (an input line).`},
	"hierarchy.signs": {desc: "Position (code or name) → -1 for expenses shown positive but subtracted: flips the position and everything below it; " +
		"the closest override wins (1 exempts a part)."},

	"meta":             {desc: "Metadata columns."},
	"meta.unit_factor": {desc: "Values are stored as displayed; 1000 for TEUR.", min: minimum(1)},
	"meta.currency":    {desc: "Currency code, e.g. EUR."},
	"meta.period":      {desc: "Reporting period date, YYYY-MM-DD. --period wins.", pattern: `^\d{4}-\d{2}-\d{2}$`, hint: `%q is no YYYY-MM-DD date`},
	"meta.scenario":    {desc: "Scenario, e.g. ACT, PLAN, FC. --scenario wins.", pattern: scenarioPattern, hint: `%q (letters, digits, _ and - only)`},

	"values":              {desc: "Numbers stored as text."},
	"values.dash_as_zero": {desc: `"-" / "–" → 0 instead of NULL.`},
	"values.locale":       {desc: `de: "1.234" = 1234; en: "1,234" = 1234.`, enum: locales},

	"manual_detection":                           {desc: "Detection of manual corrections (is_manual)."},
	"manual_detection.fill_colors":               {desc: "RRGGBB fill colours that mark manual cells.", pattern: colorPattern, hint: `%q is no RRGGBB colour`},
	"manual_detection.hardcoded_in_formula_rows": {desc: "A constant among formula cells of the same row is manual."},
	"manual_detection.comments":                  {desc: "A cell comment / note marks the cell as manual."},

	"validation": {desc: "Parameters of the validation checks."},
	"validation.tolerance": {desc: "Allowed deviation of the rollup / column-total / calc-total checks, in the displayed unit.",
		text: true, pattern: numberPattern, hint: `%q is no non-negative number`, min: minimum(0)},
	"validation.net_zero_regex": {desc: `Allocations matching this regex must net to 0 in the group; "" switches the check off.`},
}

// customSchemas covers the types with their own YAML format.
var customSchemas = map[reflect.Type]func() *Schema{
	reflect.TypeFor[Row](): func() *Schema {
		return &Schema{hint: "must be a row number (>= 1) or auto", AnyOf: []*Schema{
			{Type: typeList{"integer"}, Minimum: minimum(1)},
			{Type: typeList{"string"}, Enum: []any{"auto"}},
		}}
	},
	reflect.TypeFor[TypeRules](): func() *Schema {
		return &Schema{Type: typeList{"object"}, AdditionalProperties: &Schema{
			Description: "Column type of the headers matching the regex key (elimination / consolidated: old names of consolidation / corporate_group).", Type: typeList{"string"}, Enum: anyList(allColumnTypes),
		}}
	},
	reflect.TypeFor[Definitions](): func() *Schema {
		return &Schema{Type: typeList{"object"}, AdditionalProperties: &Schema{
			Description: "Components with sign, in order; [] = no definition (an input line others build on).", Type: typeList{"array"},
			Items: &Schema{Type: typeList{"string", "number"}, Pattern: `[^\s+\-−]`, hint: `%q is an empty component`},
		}}
	},
	reflect.TypeFor[Signs](): func() *Schema {
		return &Schema{Type: typeList{"object"}, AdditionalProperties: &Schema{
			Description: "-1 flips the sign, 1 keeps it (exempts a part below a flipped position).", Type: typeList{"integer"}, Enum: []any{int64(-1), int64(1)},
		}}
	},
}

var yamlUnmarshaler = reflect.TypeFor[yaml.Unmarshaler]()

// loadSchema returns the generated schema (built once).
var loadSchema = sync.OnceValues(buildSchema)

// SchemaJSON returns the schema as indented JSON, as in configs/guv2parquet.schema.json.
func SchemaJSON() ([]byte, error) {
	s, err := loadSchema()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		return nil, fmt.Errorf("config schema: %w", err)
	}
	return buf.Bytes(), nil
}

func buildSchema() (*Schema, error) {
	used := map[string]bool{}
	root, err := structSchema(reflect.TypeFor[Config](), "", used)
	if err != nil {
		return nil, err
	}
	root.Schema = "http://json-schema.org/draft-07/schema#"
	root.Title = "guv2parquet layout config"
	root.Description = "Optional layout config of guv2parquet (design/PLAN.md §4.1). Every key is optional: what is set overrides auto-detection, the rest is detected. Unknown keys are errors."
	root.Type = append(root.Type, "null") // an empty file is an empty config
	var stale []string
	for p := range fields {
		if !used[p] {
			stale = append(stale, p)
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		return nil, fmt.Errorf("config schema: descriptions for unknown keys %s", strings.Join(stale, ", "))
	}
	if err := root.compile(); err != nil {
		return nil, err
	}
	return root, nil
}

func structSchema(t reflect.Type, path string, used map[string]bool) (*Schema, error) {
	s := &Schema{Type: typeList{"object"}, Properties: map[string]*Schema{}, AdditionalProperties: false}
	for i := range t.NumField() {
		sf := t.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("yaml"), ",")
		if name == "" || name == "-" {
			return nil, fmt.Errorf("config schema: field %s.%s has no yaml name", t.Name(), sf.Name)
		}
		p := name
		if path != "" {
			p = path + "." + name
		}
		f, ok := fields[p]
		if rest, nested := strings.CutPrefix(p, "statements[].hierarchy."); !ok && nested {
			f, ok = fields["hierarchy."+rest] // a statement's hierarchy keys are the top-level ones
		}
		if !ok {
			return nil, fmt.Errorf("config schema: no description for key %s", p)
		}
		used[p] = true
		ps, err := typeSchema(sf.Type, p, f, used)
		if err != nil {
			return nil, err
		}
		ps.Description = f.desc
		if strings.Contains(opts, "omitempty") {
			ps.allowNull() // "key:" without value = not set
		} else {
			s.Required = append(s.Required, name)
		}
		s.Properties[name] = ps
	}
	return s, nil
}

// typeSchema maps a Go type to its schema and applies the field's checks.
func typeSchema(t reflect.Type, path string, f field, used map[string]bool) (*Schema, error) {
	if build, ok := customSchemas[t]; ok {
		return build(), nil
	}
	if reflect.PointerTo(t).Implements(yamlUnmarshaler) {
		return nil, fmt.Errorf("config schema: %s (%s) has its own YAML format and needs an entry in customSchemas", path, t)
	}
	var s *Schema
	switch t.Kind() {
	case reflect.Pointer:
		return typeSchema(t.Elem(), path, f, used)
	case reflect.String:
		s = &Schema{Type: typeList{"string"}}
		if f.text {
			s.Type = append(s.Type, "number")
		}
	case reflect.Bool:
		s = &Schema{Type: typeList{"boolean"}}
	case reflect.Int, reflect.Int32, reflect.Int64:
		s = &Schema{Type: typeList{"integer"}}
		if t.Kind() == reflect.Int32 {
			s.Maximum = minimum(math.MaxInt32)
		}
	case reflect.Slice:
		item := f // the checks of a list apply to its items
		item.desc = ""
		var err error
		var items *Schema
		if t.Elem().Kind() == reflect.Struct {
			items, err = structSchema(t.Elem(), path+"[]", used)
		} else {
			items, err = typeSchema(t.Elem(), path+"[]", item, used)
		}
		if err != nil {
			return nil, err
		}
		return &Schema{Type: typeList{"array"}, Items: items}, nil
	case reflect.Struct:
		return structSchema(t, path, used)
	default:
		return nil, fmt.Errorf("config schema: %s has unsupported type %s", path, t)
	}
	if len(f.enum) > 0 {
		s.Enum = anyList(f.enum)
	}
	for _, v := range f.ints {
		s.Enum = append(s.Enum, v)
	}
	s.Pattern, s.hint, s.Minimum = f.pattern, f.hint, cmpOr(f.min, s.Minimum)
	return s, nil
}

func cmpOr(a, b *int64) *int64 {
	if a != nil {
		return a
	}
	return b
}

func anyList(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func (s *Schema) allowNull() {
	if len(s.AnyOf) > 0 {
		s.AnyOf = append(s.AnyOf, &Schema{Type: typeList{"null"}})
		return
	}
	s.Type = append(s.Type, "null")
	if len(s.Enum) > 0 {
		s.Enum = append(s.Enum, nil) // enum applies to null, too
	}
}

// compile compiles all patterns of the tree.
func (s *Schema) compile() error {
	if s.Pattern != "" {
		re, err := regexp.Compile(s.Pattern)
		if err != nil {
			return fmt.Errorf("config schema: pattern %q: %w", s.Pattern, err)
		}
		s.pattern = re
	}
	children := append([]*Schema{s.Items}, s.AnyOf...)
	if ap, ok := s.AdditionalProperties.(*Schema); ok {
		children = append(children, ap)
	}
	for _, p := range s.Properties {
		children = append(children, p)
	}
	for _, c := range children {
		if c != nil {
			if err := c.compile(); err != nil {
				return err
			}
		}
	}
	return nil
}
