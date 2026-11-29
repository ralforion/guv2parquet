package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/model"
)

// End-to-end regressions of the code review at 5d03ee6: each case failed
// silently (or panicked) before; the numbers in the comments refer to it.

// convertStrict converts in (with cfg, if set) under --strict and reads the
// Parquet output back.
func convertStrict(t *testing.T, in, cfg string) ([]model.Record, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out.parquet")
	args := []string{"convert", "--in", in, "--out", out, "--strict"}
	if cfg != "" {
		args = append(args, "--config", cfg)
	}
	stdout, stderr, err := runCLI(t, args...)
	if err != nil {
		return nil, stdout + stderr, err
	}
	recs, err := parquet.ReadFile[model.Record](out)
	return recs, stdout + stderr, err
}

func valueOf(r model.Record) string {
	if r.Value == nil {
		return "NULL"
	}
	return model.DecimalFromBytes16(*r.Value).String()
}

// facts renders value records as "position|entity|value".
func facts(recs []model.Record) []string {
	var out []string
	for _, r := range recs {
		if r.RecordType == model.RecordValue {
			out = append(out, r.PositionName+"|"+*r.EntityCode+"|"+valueOf(r))
		}
	}
	return out
}

// #1: amounts stored as text are values — the column and the final total
// used to disappear with 0 errors and 0 warnings.
func TestRegressionTextAmounts(t *testing.T) {
	tests := []struct {
		name string
		grid [][]any
		cfg  string
		want []string
	}{
		{name: "text column", grid: [][]any{{"Position", "Company A", "Company B"}, {"1. Revenue", "100", 200}, {"2. Cost", "-50", -80}},
			want: []string{"Revenue|Company A|100.0000", "Revenue|Company B|200.0000", "Cost|Company A|-50.0000", "Cost|Company B|-80.0000"}},
		{name: "final total as text, explicit value_cols", cfg: "data: {value_cols: 'B:C'}\n",
			grid: [][]any{{"Position", "Company A", "Company B"}, {"1. Revenue", 100, 200}, {"2. Cost", -50, -80}, {"EBITDA", "50", "120"}},
			want: []string{"Revenue|Company A|100.0000", "Revenue|Company B|200.0000", "Cost|Company A|-50.0000", "Cost|Company B|-80.0000",
				"EBITDA|Company A|50.0000", "EBITDA|Company B|120.0000"}},
		{name: "German formatted text", grid: [][]any{{"Position", "A"}, {"1. Umsatz", "1.234,56"}, {"2. Kosten", "(234,56)"}, {"EBIT", "1.000,00"}},
			want: []string{"Umsatz|A|1234.5600", "Kosten|A|-234.5600", "EBIT|A|1000.0000"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := ""
			if tt.cfg != "" {
				cfg = writeFile(t, "c.yaml", tt.cfg)
			}
			recs, log, err := convertStrict(t, writeWorkbook(t, tt.grid), cfg)
			if err != nil {
				t.Fatalf("%v\n%s", err, log)
			}
			if got := facts(recs); !slices.Equal(got, tt.want) {
				t.Errorf("facts:\n%s\nwant:\n%s\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"), log)
			}
		})
	}
}

// #2: inspect --config … --write-config freezes the detection on top of the
// config in use — converting with the written config gives the same output
// (it lost signs and unit_factor, and wrote definitions in output terms).
func TestRegressionFreezeKeepsConfig(t *testing.T) {
	fixClock(t, time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))
	in := writeWorkbook(t, [][]any{
		{"Position", "Company A", "Company B"},
		{"1. Revenue", 100, "1.234"},
		{"2. Cost", 30, "-"},
		{"2.1 Material", 20, nil},
		{"2.2 Services", 10, nil},
		{"EBITDA", 70, 1234},
	})
	cfg := writeFile(t, "c.yaml", `hierarchy:
  signs: {'2': -1, '2.2': 1}
  calc_total_definitions:
    EBITDA: ["+1", "+2"]
meta: {unit_factor: 1000, currency: EUR, scenario: PLAN}
values: {dash_as_zero: true, locale: en}
validation: {tolerance: "2"}
`)
	before, log, err := convertStrict(t, in, cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	frozen := filepath.Join(t.TempDir(), "frozen.yaml")
	if _, stderr, err := runCLI(t, "inspect", "--in", in, "--config", cfg, "--write-config", frozen); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	after, log, err := convertStrict(t, in, frozen)
	if err != nil {
		t.Fatalf("frozen config: %v\n%s", err, log)
	}
	data, _ := os.ReadFile(frozen)
	render := func(recs []model.Record) string {
		var b strings.Builder
		for _, r := range recs {
			fmt.Fprintf(&b, "%s %s %v %s uf=%d %v %s %v %v %v\n", r.RecordType, r.PositionName, deref(r.EntityCode), valueOf(r), r.UnitFactor,
				deref(r.Currency), r.Scenario, deref(r.CalcFormula), deref(r.CompCode), deref(r.CompSign))
		}
		return b.String()
	}
	if render(before) != render(after) {
		t.Errorf("output differs with the frozen config:\n%s\n--- before:\n%s--- after:\n%s", data, render(before), render(after))
	}
	for _, want := range []string{`EBITDA: ["+1", "+2"]`, "unit_factor: 1000", "dash_as_zero: true", "locale: en", `"2": -1`} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("frozen config lacks %q:\n%s", want, data)
		}
	}
	// the cost really is subtracted: -30 in output terms, and EBITDA = 1 - 2 as comp_sign
	for _, r := range before {
		if r.PositionName == "Cost" && r.RecordType == model.RecordValue && *r.EntityCode == "Company A" && valueOf(r) != "-30.0000" {
			t.Errorf("cost = %s, want -30", valueOf(r))
		}
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// #6: a computed sum beyond DECIMAL(38,4) is an error — it wrapped to a
// negative value (2 children) or panicked in math/big (4 children).
func TestRegressionComputedOverflow(t *testing.T) {
	for _, n := range []int{2, 4} {
		t.Run(fmt.Sprint(n, " children"), func(t *testing.T) {
			grid := [][]any{{"Position", "Company A"}, {"1. Aggregate", nil}}
			for i := range n {
				grid = append(grid, []any{fmt.Sprintf("1.%d Detail", i+1), 9e33})
			}
			cfg := writeFile(t, "c.yaml", "hierarchy:\n  section_totals: {missing_values: sum_children}\n")
			_, log, err := convertStrict(t, writeWorkbook(t, grid), cfg)
			if err == nil || !strings.Contains(log, "computed sum of the children") || !strings.Contains(log, "exceeds DECIMAL(38,4)") {
				t.Fatalf("err = %v, want an overflow error\n%s", err, log)
			}
		})
	}
}

// #7: configured definitions reference positions of a code_regex by code.
func TestRegressionCustomCodeReferences(t *testing.T) {
	in := writeWorkbook(t, [][]any{{"Position", "Company A"}, {"K10 Revenue", 100}, {"K20 Cost", -30}, {"EBIT", 70}})
	cfg := writeFile(t, "c.yaml", "hierarchy:\n  code_regex: '^(K\\d+)(?:-(\\d+))?\\s+(.+)$'\n  calc_total_definitions:\n    EBIT: ['+K10', '+K20']\n")
	recs, log, err := convertStrict(t, in, cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	var comps []string
	for _, r := range recs {
		if r.RecordType == model.RecordCalcComponent {
			comps = append(comps, fmt.Sprintf("%+d %s", *r.CompSign, *r.CompCode))
		}
	}
	if got := strings.Join(comps, ", "); got != "+1 K10, +1 K20" {
		t.Errorf("components = %s", got)
	}
}

// #8: outputs never overwrite each other, the workbook or the config — and
// nothing is written when they would.
func TestRegressionOutputPaths(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "GuV.xlsx")
	data, err := os.ReadFile(refWorkbook)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "c.yaml")
	if err := os.WriteFile(cfg, []byte("sheet: GuV\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.parquet")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"csv onto parquet", []string{"convert", "--in", in, "--out", out, "--csv", out}, "--out " + out + " and --csv " + out + " are the same file"},
		{"report onto csv", []string{"convert", "--in", in, "--out", out, "--csv", filepath.Join(dir, "x.csv"), "--report", filepath.Join(dir, "x.csv")}, "are the same file"},
		{"out onto the workbook", []string{"convert", "--in", in, "--out", in}, "is the same file as --in " + in},
		{"csv onto the config", []string{"convert", "--in", in, "--config", cfg, "--out", out, "--csv", cfg}, "--csv " + cfg + " is the same file as --config"},
		{"spelled differently", []string{"convert", "--in", in, "--out", out, "--csv", filepath.Join(dir, ".", "sub", "..", "out.parquet")}, "are the same file"},
		{"validate report onto the workbook", []string{"validate", "--in", in, "--report", in}, "--report " + in + " is the same file as --in"},
		{"write-config onto the config", []string{"inspect", "--in", in, "--config", cfg, "--write-config", cfg}, "--write-config " + cfg + " is the same file as --config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := runCLI(t, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Errorf("an output was written: %v", err)
			}
			if got, _ := os.ReadFile(in); !bytes.Equal(got, data) {
				t.Error("the workbook was changed")
			}
			if got, _ := os.ReadFile(cfg); string(got) != "sheet: GuV\n" {
				t.Error("the config was changed")
			}
		})
	}
	if err := os.Symlink(out, filepath.Join(dir, "link.parquet")); err == nil {
		if err := os.WriteFile(out, nil, 0o644); err != nil { // links are compared once the target exists
			t.Fatal(err)
		}
		_, _, err := runCLI(t, "convert", "--in", in, "--out", out, "--csv", filepath.Join(dir, "link.parquet"))
		if err == nil || !strings.Contains(err.Error(), "are the same file") {
			t.Errorf("symlinked outputs: err = %v", err)
		}
	}
}

// #9: a SUM range over an unlabelled amount gives no (incomplete) formula
// definition — it silently totalled 15 instead of 35.
func TestRegressionUnlabelledAmountInRange(t *testing.T) {
	in := writeWorkbook(t, [][]any{{"Position", "Company A"}, {"1. Revenue", 10}, {nil, 20}, {"2. Cost", 5}, {"EBITDA", 35}})
	f, err := excelize.OpenFile(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellFormula("Sheet1", "B5", "SUM(B2:B4)"); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	recs, log, err := convertStrict(t, in, "")
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	for _, r := range recs {
		if r.RecordType == model.RecordCalcComponent {
			t.Errorf("definition %s (%s) leaves out B3 = 20", deref(r.CalcFormula), deref(r.CalcSource))
		}
	}
	if !strings.Contains(log, "its range includes B3 = 20 in row 3, which is no position row") {
		t.Errorf("no warning about B3:\n%s", log)
	}
}

// Follow-up review at 94686b0.

// render lists every record with what the tree decided about it.
func render(recs []model.Record) string {
	var b strings.Builder
	for _, r := range recs {
		fmt.Fprintf(&b, "%s|%s|%s|%v|%s|%v|%v|%v|manual=%v\n", r.RecordType, r.PositionName, r.NodeType, deref(r.EntityCode), valueOf(r),
			deref(r.TotalPosition), deref(r.CalcFormula), deref(r.CompCode), r.IsManual)
	}
	return b.String()
}

// R1: the frozen config reads the sheet that was inspected, also when
// --sheet overrode the config's sheet_index.
func TestRegressionFrozenSheet(t *testing.T) {
	in := writeWorkbook(t, [][]any{{"Position", "Company A"}, {"1. Revenue", 100}, {"2. Cost", -30}})
	f, err := excelize.OpenFile(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.NewSheet("Selected"); err != nil {
		t.Fatal(err)
	}
	for cell, v := range map[string]any{"A1": "Position", "B1": "Company A", "A2": "1. Revenue", "B2": 200, "A3": "2. Cost", "B3": -60} {
		if err := f.SetCellValue("Selected", cell, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, cfg string
		sheetArg  string
		wantSheet string
		wantYAML  string // in the frozen config
	}{
		{"--sheet overrides sheet_index", "sheet_index: 0\n", "Selected", "Selected", "sheet: Selected"},
		{"--sheet overrides sheet", "sheet: Sheet1\n", "Selected", "Selected", "sheet: Selected"},
		{"sheet_index that selects the inspected sheet stays", "sheet_index: 1\n", "", "Selected", "sheet_index: 1"},
		{"sheet_index, --sheet naming the same sheet", "sheet_index: 1\n", "Selected", "Selected", "sheet_index: 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := writeFile(t, "c.yaml", tt.cfg)
			frozen := filepath.Join(t.TempDir(), "frozen.yaml")
			args := []string{"inspect", "--in", in, "--config", cfg, "--write-config", frozen}
			if tt.sheetArg != "" {
				args = append(args, "--sheet", tt.sheetArg)
			}
			if _, stderr, err := runCLI(t, args...); err != nil {
				t.Fatalf("%v\n%s", err, stderr)
			}
			recs, log, err := convertStrict(t, in, frozen)
			if err != nil {
				t.Fatalf("%v\n%s", err, log)
			}
			data, _ := os.ReadFile(frozen)
			if recs[0].SourceSheet != tt.wantSheet || !bytes.Contains(data, []byte(tt.wantYAML)) {
				t.Errorf("frozen config reads sheet %s (revenue %s), want %s; config:\n%s", recs[0].SourceSheet, valueOf(recs[0]), tt.wantSheet, data)
			}
		})
	}
}

// R2: amounts stored as text read the same in the hierarchy heuristics
// (footer value check, value search) as in the output — the same workbook
// with text amounts lost "Operating result" (folded into Revenue as footer).
func TestRegressionTextAmountsInHierarchy(t *testing.T) {
	tests := []struct {
		name string
		grid [][]any
		cfg  string
	}{
		{name: "value check rejects a position-only footer",
			grid: [][]any{{"Position", "Company A"}, {"1. Revenue", 100}, {"1.1 Part", 100}, {"Operating result", 70}, {"2. Cost", -30}}},
		{name: "value search finds the definition",
			grid: [][]any{{"Position", "A", "B"}, {"1. Revenue", 100, 1234.5}, {"2. Cost", -30, -234.5}, {"EBITDA", 70, 1000}, {"3. Tax", -20, -100}, {"EBIT", 50, 900}}},
		{name: "en locale", cfg: "values: {locale: en}\n",
			grid: [][]any{{"Position", "A"}, {"1. Revenue", 1234.5}, {"1.1 Part", 1234.5}, {"Operating result", 1000}, {"2. Cost", -234.5}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := make([][]any, len(tt.grid))
			for i, row := range tt.grid {
				text[i] = slices.Clone(row)
				for j, v := range row {
					if f, ok := v.(float64); ok {
						text[i][j] = formatAmount(f, tt.cfg != "")
					} else if n, ok := v.(int); ok {
						text[i][j] = formatAmount(float64(n), tt.cfg != "")
					}
				}
			}
			cfg := ""
			if tt.cfg != "" {
				cfg = writeFile(t, "c.yaml", tt.cfg)
			}
			numeric, _, err := convertStrict(t, writeWorkbook(t, tt.grid), cfg)
			if err != nil {
				t.Fatal(err)
			}
			asText, log, err := convertStrict(t, writeWorkbook(t, text), cfg)
			if err != nil {
				t.Fatalf("%v\n%s", err, log)
			}
			if render(numeric) != render(asText) {
				t.Errorf("text amounts change the result:\nnumeric:\n%s\ntext:\n%s\n%s", render(numeric), render(asText), log)
			}
		})
	}
}

// formatAmount writes f as text the way an export would: German "1.234,5" or
// English "1,234.5".
func formatAmount(f float64, en bool) string {
	s := strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.2f", f), "0"), ".0")
	s = strings.TrimSuffix(s, ".")
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intPart, frac, _ := strings.Cut(s, ".")
	var grouped []string
	for len(intPart) > 3 {
		grouped = append([]string{intPart[len(intPart)-3:]}, grouped...)
		intPart = intPart[:len(intPart)-3]
	}
	grouped = append([]string{intPart}, grouped...)
	thou, dec := ".", ","
	if en {
		thou, dec = ",", "."
	}
	out := strings.Join(grouped, thou)
	if frac != "" {
		out += dec + frac
	}
	if neg {
		out = "-" + out
	}
	return out
}

func TestFormatAmount(t *testing.T) {
	for _, tt := range []struct {
		f    float64
		en   bool
		want string
	}{{100, false, "100"}, {-30, false, "-30"}, {1234.5, false, "1.234,5"}, {1234.5, true, "1,234.5"}, {-234.5, false, "-234,5"}, {1000, true, "1,000"}} {
		if got := formatAmount(tt.f, tt.en); got != tt.want {
			t.Errorf("formatAmount(%v, %v) = %q, want %q", tt.f, tt.en, got, tt.want)
		}
	}
}

// R3: lists switched off with [] stay off in a frozen config — the defaults
// came back (calc_totals turned EBITDA into a calc total, fill_colors marked
// a yellow cell as manual).
func TestRegressionFreezeEmptyLists(t *testing.T) {
	in := writeWorkbook(t, [][]any{{"Position", "Company A"}, {"1. Revenue", 100}, {"1.1 Part", 100}, {"EBITDA", 100}, {"2. Cost", -30}})
	f, err := excelize.OpenFile(in)
	if err != nil {
		t.Fatal(err)
	}
	style, err := f.NewStyle(&excelize.Style{Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"FFFF00"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellStyle("Sheet1", "B2", "B2", style); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := writeFile(t, "c.yaml", "hierarchy:\n  calc_totals: []\nmanual_detection:\n  fill_colors: []\n")
	before, log, err := convertStrict(t, in, cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	frozen := filepath.Join(t.TempDir(), "frozen.yaml")
	if _, stderr, err := runCLI(t, "inspect", "--in", in, "--config", cfg, "--write-config", frozen); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	after, log, err := convertStrict(t, in, frozen)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	data, _ := os.ReadFile(frozen)
	if render(before) != render(after) || !bytes.Contains(data, []byte("calc_totals: []")) || !bytes.Contains(data, []byte("fill_colors: []")) {
		t.Errorf("frozen config differs:\n%s\nbefore:\n%s\nafter:\n%s", data, render(before), render(after))
	}
}

// R4: codes that differ only in case are different positions: a sign
// override for "a." must not hit "A.".
func TestRegressionCaseSensitiveCodes(t *testing.T) {
	in := writeWorkbook(t, [][]any{{"Position", "Company A"}, {"A. Revenue", 100}, {"a. Cost", 30}})
	for _, tt := range []struct{ ref, want string }{{"'a.'", "Revenue=100.0000 Cost=-30.0000"}, {"'A'", "Revenue=-100.0000 Cost=30.0000"}} {
		cfg := writeFile(t, "c.yaml", "hierarchy:\n  signs: {"+tt.ref+": -1}\n")
		recs, log, err := convertStrict(t, in, cfg)
		if err != nil {
			t.Fatalf("%v\n%s", err, log)
		}
		got := fmt.Sprintf("Revenue=%s Cost=%s", valueOf(recs[0]), valueOf(recs[1]))
		if got != tt.want {
			t.Errorf("signs %s: %s, want %s", tt.ref, got, tt.want)
		}
	}
}

// R5: a directory symlink does not hide that two outputs are one file.
func TestRegressionSymlinkedOutputDir(t *testing.T) {
	dir := t.TempDir()
	real, link := filepath.Join(dir, "real"), filepath.Join(dir, "link")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks:", err)
	}
	for _, tt := range []struct{ out, csv string }{
		{filepath.Join(real, "result.parquet"), filepath.Join(link, "result.parquet")},
		{filepath.Join(link, "sub", "result.parquet"), filepath.Join(real, "sub", "result.parquet")}, // below the link, not yet existing
	} {
		_, _, err := runCLI(t, "convert", "--in", refWorkbook, "--out", tt.out, "--csv", tt.csv)
		if err == nil || !strings.Contains(err.Error(), "are the same file") {
			t.Errorf("--out %s --csv %s: err = %v", tt.out, tt.csv, err)
		}
		if _, err := os.Stat(tt.out); !os.IsNotExist(err) {
			t.Errorf("%s was written", tt.out)
		}
	}
}

// R6: footer detection, too, only skips empty rows of a SUM range — an
// unlabelled 50 inside it made the formula look like Σ section and folded
// "Operating result" 60 into Revenue.
func TestRegressionFooterRangeWithUnlabelledAmount(t *testing.T) {
	in := writeWorkbook(t, [][]any{{"Position", "Company A"}, {"1. Revenue", nil}, {"1.1 Part", 10}, {nil, 50}, {"Operating result", 60}, {"2. Cost", 100}})
	f, err := excelize.OpenFile(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellFormula("Sheet1", "B5", "SUM(B3:B4)"); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	recs, log, err := convertStrict(t, in, "")
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	if !strings.Contains(render(recs), "value|Operating result|calc_total|Company A|60.0000") {
		t.Errorf("Operating result is gone:\n%s\n%s", render(recs), log)
	}
}

// Third review at ae3f032.

// S1: ".." after a symlink climbs from the link's target, as the OS does —
// cleaning it lexically first let base/link/../x and other/x (link →
// other/sub) pass as different files.
func TestRegressionSymlinkDotDot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip(`POSIX ".." semantics; Windows normalises ".." lexically (TestWindowsPaths)`)
	}
	dir := t.TempDir()
	base, other := filepath.Join(dir, "base"), filepath.Join(dir, "other")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "sub"), filepath.Join(base, "link")); err != nil {
		t.Skip("no symlinks:", err)
	}
	sep := string(filepath.Separator)
	out := base + sep + "link" + sep + ".." + sep + "result.parquet" // = other/result.parquet
	csv := filepath.Join(other, "result.parquet")
	_, _, err := runCLI(t, "convert", "--in", refWorkbook, "--out", out, "--csv", csv)
	if err == nil || !strings.Contains(err.Error(), "are the same file") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(csv); !os.IsNotExist(err) {
		t.Errorf("%s was written", csv)
	}
	// and no false alarm: base/link/../x is not base/x
	if _, stderr, err := runCLI(t, "convert", "--in", refWorkbook, "--out", out, "--csv", filepath.Join(base, "result.csv")); err != nil {
		t.Errorf("distinct files refused: %v\n%s", err, stderr)
	}
}

// S2: with dash_as_zero a "-" is 0 for the hierarchy, as in the output — the
// row "Operating result" shown as "-" became a footer of Revenue and was gone.
// A final row of dashes is a position, too (also without dash_as_zero).
func TestRegressionDashAmounts(t *testing.T) {
	dashZero := "values: {dash_as_zero: true}\n"
	tests := []struct {
		name          string
		numeric, dash [][]any
		cfg           string
	}{
		{name: "dash_as_zero: footer value check", cfg: dashZero,
			numeric: [][]any{{"Position", "Company A"}, {"1. Revenue", 100}, {"1.1 Part", 100}, {"Operating result", 0}, {"2. Cost", -100}},
			dash:    [][]any{{"Position", "Company A"}, {"1. Revenue", 100}, {"1.1 Part", 100}, {"Operating result", "-"}, {"2. Cost", -100}}},
		// column B alone is ambiguous (+1, +1+2, +1-2 all give 10); only A's
		// total "-" = 0 leaves +1+2 — if the search can read it
		{name: "dash_as_zero: value search target", cfg: dashZero,
			numeric: [][]any{{"Position", "A", "B"}, {"1. Revenue", 50, 10}, {"2. Cost", -50, 0}, {"EBITDA", 0, 10}},
			dash:    [][]any{{"Position", "A", "B"}, {"1. Revenue", 50, 10}, {"2. Cost", -50, 0}, {"EBITDA", "–", 10}}},
		{name: "dash_as_zero: final row of dashes", cfg: dashZero,
			numeric: [][]any{{"Position", "A"}, {"1. Revenue", 100}, {"2. Cost", -100}, {"EBIT", 0}},
			dash:    [][]any{{"Position", "A"}, {"1. Revenue", 100}, {"2. Cost", -100}, {"EBIT", "-"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := writeFile(t, "c.yaml", tt.cfg)
			numeric, _, err := convertStrict(t, writeWorkbook(t, tt.numeric), cfg)
			if err != nil {
				t.Fatal(err)
			}
			dash, log, err := convertStrict(t, writeWorkbook(t, tt.dash), cfg)
			if err != nil {
				t.Fatalf("%v\n%s", err, log)
			}
			if render(numeric) != render(dash) {
				t.Errorf("dashes change the result:\nnumeric:\n%s\ndash:\n%s\n%s", render(numeric), render(dash), log)
			}
		})
	}
	t.Run("final row of dashes without dash_as_zero", func(t *testing.T) {
		recs, log, err := convertStrict(t, writeWorkbook(t, [][]any{{"Position", "A"}, {"1. Revenue", 100}, {"2. Cost", -100}, {"EBIT", "-"}}), "")
		if err != nil {
			t.Fatalf("%v\n%s", err, log)
		}
		if !strings.Contains(render(recs), "value|EBIT|calc_total|A|NULL") {
			t.Errorf("EBIT is gone:\n%s", render(recs))
		}
	})
}

// S3: a configured definition target resolves against the whole tree when
// typing components — "a." must not make section "A." a calc total.
func TestRegressionConfiguredComponentCase(t *testing.T) {
	in := writeWorkbook(t, [][]any{{"Position", "Company A"}, {"A. Base", 100}, {"a. Subtotal", 100}})
	cfg := writeFile(t, "c.yaml", "hierarchy:\n  calc_total_definitions:\n    'a.': ['+A.']\n")
	recs, log, err := convertStrict(t, in, cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	var comps []string
	for _, r := range recs {
		if r.RecordType == model.RecordCalcComponent {
			comps = append(comps, *r.CompType+" "+*r.CompCode)
		}
	}
	if got := strings.Join(comps, ", "); got != "section A" {
		t.Errorf("components = %q, want section A\n%s", got, render(recs))
	}
}

// Fourth review at 55f8cf8.

// T1: after a missing component the walk goes on — writing --report creates
// base/new, after which base/new/../link/x is other/x (link → other): the
// collision must be found before anything is written.
func TestRegressionSymlinkAfterMissingDir(t *testing.T) {
	dir := t.TempDir()
	base, other := filepath.Join(dir, "base"), filepath.Join(dir, "other")
	for _, d := range []string{base, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(base, "link")); err != nil {
		t.Skip("no symlinks:", err)
	}
	sep := string(filepath.Separator)
	out := base + sep + "new" + sep + ".." + sep + "link" + sep + "result.parquet"
	csv := filepath.Join(other, "result.parquet")
	_, _, err := runCLI(t, "convert", "--in", refWorkbook, "--report", filepath.Join(base, "new", "report.csv"), "--out", out, "--csv", csv)
	if err == nil || !strings.Contains(err.Error(), "are the same file") {
		t.Fatalf("err = %v", err)
	}
	for _, p := range []string{csv, filepath.Join(base, "new")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s was written", p)
		}
	}
}
