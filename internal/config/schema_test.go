package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const schemaFile = "../../configs/guv2parquet.schema.json"

// TestSchemaGolden keeps configs/guv2parquet.schema.json (for editors) equal
// to the generated schema. Refresh: UPDATE_GOLDEN=1 go test ./internal/config
func TestSchemaGolden(t *testing.T) {
	got, err := SchemaJSON()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(schemaFile, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(schemaFile)
	if err != nil {
		t.Fatalf("%v (create it with UPDATE_GOLDEN=1 go test ./internal/config)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is out of date: UPDATE_GOLDEN=1 go test ./internal/config", schemaFile)
	}
	var v map[string]any
	if err := json.Unmarshal(got, &v); err != nil || v["$schema"] != "http://json-schema.org/draft-07/schema#" {
		t.Errorf("schema is no draft-07 JSON document: %v", err)
	}
}

func TestCheckSchema(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want []string // problems; nil = valid
	}{
		{name: "empty", yaml: ""},
		{name: "only comments", yaml: "# nothing set\n"},
		{name: "full example", yaml: full},
		{name: "empty sections and values are unset", yaml: "header:\ndata:\n  label:\n  last_row:\nhierarchy:\n  grand_total:\n"},
		{name: "empty enum values are unset", yaml: "data:\n  label:\n    mode:\nhierarchy:\n  max_levels:\nvalues:\n  locale:\n"},
		{name: "numbers where text is expected", yaml: "sheet: 2026\ncolumns:\n  skip: [1000]\n  expect:\n    - {col: C, header: 1000}\nhierarchy:\n  calc_totals: [2026]\n  calc_total_definitions:\n    EBIT: [+1, -4]\nvalidation:\n  tolerance: 0.5\n"},
		{name: "unquoted date", yaml: "meta:\n  period: 2026-10-31\n"},
		{name: "unicode minus component", yaml: "hierarchy:\n  calc_total_definitions:\n    EBIT: ['−4']\n"},
		{name: "alias", yaml: "columns:\n  skip: &s [Kommentar]\nmanual_detection:\n  fill_colors: [FFFF00]\nx: *s\n",
			want: []string{"line 5: x: unknown key (allowed: columns, data, header, hierarchy, manual_detection, meta, sheet, sheet_index, statements, validation, values)"}},
		{name: "typos get a suggestion", yaml: "data:\n  frist_row: 2\n  skip_hiden: true\n",
			want: []string{"line 2: data.frist_row: unknown key (did you mean first_row?)", "line 3: data.skip_hiden: unknown key (did you mean skip_hidden?)"}},
		{name: "unknown key lists the allowed ones", yaml: "values:\n  thousands: '.'\n",
			want: []string{"line 2: values.thousands: unknown key (allowed: dash_as_zero, locale)"}},
		{name: "every problem with its line", yaml: "sheet_index: -1\ndata:\n  label:\n    mode: both\n    code_col: A1\n  value_cols: C-H\nmeta:\n  period: 31.10.2026\n  unit_factor: 0\n",
			want: []string{
				"line 1: sheet_index: must be >= 0, got -1",
				`line 4: data.label.mode: "both" is not one of combined, split`,
				`line 5: data.label.code_col: "A1" is no column letter`,
				`line 6: data.value_cols: "C-H" is no column range like C:H or D:`,
				`line 8: meta.period: "31.10.2026" is no YYYY-MM-DD date`,
				"line 9: meta.unit_factor: must be >= 1, got 0",
			}},
		{name: "wrong types", yaml: "data:\n  skip_hidden: yes\n  first_row: zwei\ncolumns:\n  skip: Kommentar\nhierarchy: [a]\n",
			want: []string{
				`line 2: data.skip_hidden: must be true or false, got "yes"`,
				`line 3: data.first_row: must be a whole number, got "zwei"`,
				`line 5: columns.skip: must be a list, got "Kommentar"`,
				"line 6: hierarchy: must be a mapping (key: value), got a list",
			}},
		{name: "number where a string is needed", yaml: "manual_detection:\n  fill_colors: [000000]\nmeta:\n  currency: 978\n",
			want: []string{
				`line 2: manual_detection.fill_colors[0]: must be a string, got the number 000000 (write it in quotes: "000000")`,
				`line 4: meta.currency: must be a string, got the number 978 (write it in quotes: "978")`,
			}},
		{name: "map values", yaml: "columns:\n  types:\n    '^X': gesamt\nhierarchy:\n  signs:\n    '4': -1\n    '5': minus\n  calc_total_definitions:\n    EBIT: ['+', '-4']\n    EBT: 7\n",
			want: []string{
				`line 3: columns.types[^X]: "gesamt" is not one of entity, consolidation, corporate_group, sum, elimination, consolidated`,
				`line 7: hierarchy.signs[5]: must be a whole number, got "minus"`,
				`line 9: hierarchy.calc_total_definitions[EBIT][0]: "+" is an empty component`,
				"line 10: hierarchy.calc_total_definitions[EBT]: must be a list, got the number 7",
			}},
		{name: "contract entries", yaml: "columns:\n  expect:\n    - {col: C, header: BU 1}\n    - {header: BU 2, type: entity}\n    - {col: E, header: X, typ: sum}\n",
			want: []string{"line 4: columns.expect[1]: missing key col", "line 5: columns.expect[2].typ: unknown key (did you mean type?)"}},
		{name: "last_row", yaml: "data:\n  last_row: 0\n", want: []string{"line 2: data.last_row: must be a row number (>= 1) or auto, got the number 0"}},
		{name: "single allowed value", yaml: "hierarchy:\n  max_levels: 5\n", want: []string{"line 2: hierarchy.max_levels: must be 4, got 5"}},
		{name: "int32 range", yaml: "meta:\n  unit_factor: 3000000000\n", want: []string{"line 2: meta.unit_factor: must be <= 2147483647, got 3000000000"}},
		{name: "tolerance", yaml: "validation:\n  tolerance: '-1'\n", want: []string{`line 2: validation.tolerance: "-1" is no non-negative number`}},
		{name: "negative tolerance number", yaml: "validation:\n  tolerance: -0.5\n", want: []string{"line 2: validation.tolerance: must be >= 0, got -0.5"}},
		{name: "duplicate key", yaml: "sheet: GuV\nsheet: Bilanz\n", want: []string{"line 2: sheet: duplicate key"}},
		{name: "merge key", yaml: "base: &b {first_row: 2}\n", want: []string{"line 1: base: unknown key (allowed: columns, data, header, hierarchy, manual_detection, meta, sheet, sheet_index, statements, validation, values)"}},
		{name: "merge keys unsupported", yaml: "data:\n  <<: {first_row: 2}\n", want: []string{"line 2: data: merge keys (<<) are not supported"}},
		{name: "top level is no mapping", yaml: "- sheet: GuV\n", want: []string{"line 1: (top level): must be a mapping (key: value), got a list"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckSchema([]byte(tt.yaml))
			var got []string
			var se *SchemaError
			switch {
			case err == nil:
			case errors.As(err, &se):
				for _, p := range se.Problems {
					got = append(got, p.String())
				}
			default:
				t.Fatalf("unexpected error: %v", err)
			}
			if strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
			// what the schema accepts, Parse must decode (Validate may still refuse)
			if err == nil {
				if _, perr := Parse([]byte(tt.yaml)); perr != nil && !errors.Is(perr, ErrInvalid) {
					t.Errorf("Parse: %v", perr)
				}
			}
		})
	}
}

func TestSchemaErrorMessage(t *testing.T) {
	_, err := Parse([]byte("sheet_index: -1\ndata:\n  frist_row: 2\n"))
	want := "invalid config: 2 problems:\n  line 1: sheet_index: must be >= 0, got -1\n  line 3: data.frist_row: unknown key (did you mean first_row?)"
	if err == nil || err.Error() != want || !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v\nwant %s", err, want)
	}
	if _, err := Parse([]byte("sheet: [")); err == nil || !strings.HasPrefix(err.Error(), "invalid config: yaml: ") {
		t.Errorf("syntax error = %v", err)
	}
}

func TestEditDistance(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"", "", 0}, {"sheet", "sheet", 0}, {"sheets", "sheet", 1}, {"frist_row", "first_row", 1},
		{"mod", "mode", 1}, {"thousands", "locale", 7}, {"größe", "grösse", 2},
	}
	for _, tt := range tests {
		if got := editDistance(tt.a, tt.b); got != tt.want {
			t.Errorf("editDistance(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

// checkJSONSchema returns the check-jsonschema CLI, or skips — unless
// CHECK_JSONSCHEMA_REQUIRED is set (CI).
func checkJSONSchema(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("check-jsonschema")
	if err != nil {
		if os.Getenv("CHECK_JSONSCHEMA_REQUIRED") != "" {
			t.Fatal("CHECK_JSONSCHEMA_REQUIRED is set but check-jsonschema is not in PATH")
		}
		t.Skip("check-jsonschema not installed (pipx install check-jsonschema)")
	}
	return p
}

// TestSchemaIndependentValidator checks the schema file with an independent
// JSON Schema implementation (check-jsonschema, Python): it must be a valid
// draft-07 schema, and for every document it must agree with CheckSchema on
// valid / invalid — so editors flag exactly what guv2parquet refuses.
func TestSchemaIndependentValidator(t *testing.T) {
	bin := checkJSONSchema(t)
	if out, err := exec.Command(bin, "--check-metaschema", schemaFile).CombinedOutput(); err != nil {
		t.Fatalf("schema fails the draft-07 metaschema: %v\n%s", err, out)
	}
	docs := map[string]string{
		"full.yaml":       full,
		"example.yaml":    mustRead(t, "../../configs/example-layout.yaml"),
		"tapete.yaml":     mustRead(t, "../../configs/schema-tapete.yaml"),
		"input-def.yaml":  "hierarchy:\n  calc_total_definitions:\n    Bereinigungen: []\n",
		"statements.yaml": "header:\n  group_rows: [2, 3]\nstatements:\n  - name: GuV\n    first_row: 5\n    hierarchy:\n      unnumbered: error\n      calc_total_definitions: {}\n  - {name: 2026, first_row: 40}\n",
		"readme.yaml":     readmeConfig(t),
		"nulls.yaml":      "header:\ndata:\n  label:\n  last_row:\nhierarchy:\n  grand_total:\n",
		"null-enums.yaml": "data:\n  label:\n    mode:\n    depth_from:\nhierarchy:\n  max_levels:\n  unnumbered:\nvalues:\n  locale:\n  dash_as_zero:\nmeta:\n  period:\n",
		"numbers.yaml":    "sheet: 2026\ncolumns:\n  skip: [1000]\n  expect:\n    - {col: C, header: 1000}\nhierarchy:\n  calc_total_definitions:\n    EBIT: [+1, -4]\nvalidation:\n  tolerance: 0.5\n",
		"date.yaml":       "meta:\n  period: '2026-10-31'\n",
		"auto.yaml":       "data:\n  last_row: auto\n",
		"signs.yaml":      "hierarchy:\n  signs:\n    '4': -1\n    4.2: 1\n",
		"bad-key.yaml":    "data:\n  frist_row: 2\n",
		"bad-enum.yaml":   "data:\n  label:\n    mode: both\n",
		"bad-col.yaml":    "data:\n  label:\n    code_col: A1\n",
		"bad-range.yaml":  "data:\n  value_cols: C-H\n",
		"bad-row.yaml":    "data:\n  last_row: 0\n",
		"bad-row2.yaml":   "data:\n  last_row: soon\n",
		"bad-bool.yaml":   "data:\n  skip_hidden: yes\n",
		"bad-int.yaml":    "header:\n  entity_code_row: 0\n",
		"bad-color.yaml":  "manual_detection:\n  fill_colors: [000000]\n",
		"bad-sign.yaml":   "hierarchy:\n  signs:\n    '4': 2\n",
		"bad-type.yaml":   "columns:\n  types:\n    '^X': gesamt\n",
		"bad-stmt.yaml":   "statements:\n  - {first_row: 5}\n",
		"bad-stmt2.yaml":  "statements:\n  - name: GuV\n    first_row: 5\n    hierarchy:\n      unnumbered: maybe\n",
		"bad-stmt3.yaml":  "statements:\n  - name: GuV\n    first_row: 5\n    hierarchy:\n      frist_row: 5\n",
		"bad-group.yaml":  "header:\n  group_rows: [0]\n",
		"bad-comp.yaml":   "hierarchy:\n  calc_total_definitions:\n    EBIT: ['+']\n",
		"bad-tol.yaml":    "validation:\n  tolerance: '-1'\n",
		"bad-tol2.yaml":   "validation:\n  tolerance: -1\n",
		"bad-expect.yaml": "columns:\n  expect:\n    - {header: BU 2}\n",
		"bad-max.yaml":    "hierarchy:\n  max_levels: 5\n",
		"bad-i32.yaml":    "meta:\n  unit_factor: 3000000000\n",
		"bad-date.yaml":   "meta:\n  period: 31.10.2026\n",
		"bad-scen.yaml":   "meta:\n  scenario: ACT 1\n",
		"bad-root.yaml":   "- sheet: GuV\n",
	}
	dir := t.TempDir()
	var files []string
	for name, doc := range docs {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
	}
	args := append([]string{"--schemafile", schemaFile, "--output-format", "json"}, files...)
	out, _ := exec.Command(bin, args...).Output() // exit 1 when any document fails
	var res struct {
		Errors []struct {
			Filename string `json:"filename"`
			Message  string `json:"message"`
		} `json:"errors"`
		ParseErrors []any `json:"parse_errors"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("check-jsonschema output: %v\n%s", err, out)
	}
	if len(res.ParseErrors) > 0 {
		t.Fatalf("check-jsonschema could not read documents: %v", res.ParseErrors)
	}
	independent := map[string][]string{}
	for _, e := range res.Errors {
		independent[filepath.Base(e.Filename)] = append(independent[filepath.Base(e.Filename)], e.Message)
	}
	for name, doc := range docs {
		ours := CheckSchema([]byte(doc))
		theirs, theyFail := independent[name]
		if (ours != nil) != theyFail {
			t.Errorf("%s: CheckSchema = %v, check-jsonschema = %v", name, ours, theirs)
		}
		if strings.HasPrefix(name, "bad-") != (ours != nil) {
			t.Errorf("%s: CheckSchema = %v", name, ours)
		}
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// readmeConfig is the yaml block of the README's Config section.
func readmeConfig(t *testing.T) string {
	t.Helper()
	_, after, ok := strings.Cut(mustRead(t, "../../README.md"), "## Config")
	if !ok {
		t.Fatal("README has no Config section")
	}
	_, block, ok := strings.Cut(after, "```yaml\n")
	if !ok {
		t.Fatal("README Config section has no yaml block")
	}
	block, _, _ = strings.Cut(block, "```")
	return block
}

func ExampleCheckSchema() {
	err := CheckSchema([]byte("data:\n  frist_row: 2\n  label:\n    mode: both\n"))
	fmt.Println(err)
	// Output:
	// 2 problems:
	//   line 2: data.frist_row: unknown key (did you mean first_row?)
	//   line 4: data.label.mode: "both" is not one of combined, split
}
