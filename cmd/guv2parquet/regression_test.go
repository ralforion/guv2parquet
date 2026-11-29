package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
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
