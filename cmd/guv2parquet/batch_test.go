package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/ralforion/guv2parquet/internal/model"
)

// batchInputs writes three monthly workbooks plus an Excel lock file into a
// directory and returns its glob.
func batchInputs(t *testing.T) (dir, glob string) {
	t.Helper()
	dir = t.TempDir()
	for i, name := range []string{"GuV_2026-09.xlsx", "GuV_2026-10.xlsx", "GuV_2026-11.xlsx"} {
		src := writeWorkbook(t, [][]any{
			{"Nr", "Text", "C100 Alpha", "C200 Beta"},
			{"1", "Umsatz", 100 + i, 50},
			{"2", "Material", -30, -20},
		})
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Excel's lock file of an open workbook: must be ignored
	if err := os.WriteFile(filepath.Join(dir, "~$GuV_2026-11.xlsx"), []byte("lock"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, filepath.Join(dir, "*.xlsx")
}

func names(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func TestConvertBatchPerFile(t *testing.T) {
	fixClock(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	_, glob := batchInputs(t)
	out, csvDir, reports := t.TempDir(), t.TempDir(), t.TempDir()
	stdout, stderr, err := runCLI(t, "convert", "--in", glob, "--out", out, "--csv", csvDir, "--report", reports)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if got := names(t, out); got != "GuV_2026-09.parquet GuV_2026-10.parquet GuV_2026-11.parquet" {
		t.Errorf("parquet files = %s", got)
	}
	if got := names(t, csvDir); got != "GuV_2026-09.csv GuV_2026-10.csv GuV_2026-11.csv" {
		t.Errorf("csv files = %s", got)
	}
	if got := names(t, reports); got != "GuV_2026-09.report.csv GuV_2026-10.report.csv GuV_2026-11.report.csv" {
		t.Errorf("reports = %s", got)
	}
	if !strings.Contains(stdout, "batch: 3 of 3 files converted, 12 records; validation: 0 errors, 0 warnings") {
		t.Errorf("stdout = %q", stdout)
	}
	recs, err := parquet.ReadFile[model.Record](filepath.Join(out, "GuV_2026-10.parquet"))
	if err != nil || len(recs) != 4 || recs[0].SourceFile != "GuV_2026-10.xlsx" || model.DecimalFromBytes16(*recs[0].Value).String() != "101.0000" {
		t.Errorf("GuV_2026-10.parquet: %d records, %v", len(recs), err)
	}
}

func TestConvertBatchMerge(t *testing.T) {
	fixClock(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	_, glob := batchInputs(t)
	out := filepath.Join(t.TempDir(), "all", "guv.parquet")
	stdout, _, err := runCLI(t, "convert", "--in", glob, "--merge", "--out", out, "--scenario", "PLAN")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "wrote "+out+": 12 records (12 value, 0 calc_component, 0 thereof) from 3 files (merged)") {
		t.Errorf("stdout = %q", stdout)
	}
	recs, err := parquet.ReadFile[model.Record](out)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]int{}
	ts := map[time.Time]bool{}
	for _, r := range recs {
		files[r.SourceFile]++
		ts[r.LoadTS] = true
		if r.Scenario != "PLAN" {
			t.Fatalf("scenario = %s", r.Scenario)
		}
	}
	if len(files) != 3 || files["GuV_2026-09.xlsx"] != 4 || len(ts) != 1 {
		t.Errorf("merged: per file %v, load_ts values %d (want one for the whole run)", files, len(ts))
	}
}

func TestConvertBatchFailures(t *testing.T) {
	dir, glob := batchInputs(t)
	// a broken workbook among the inputs
	if err := os.WriteFile(filepath.Join(dir, "GuV_2026-12.xlsx"), []byte("not a workbook"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	stdout, stderr, err := runCLI(t, "convert", "--in", glob, "--out", out)
	if !errors.Is(err, errBatch) || !strings.Contains(err.Error(), "1 of 4 files failed: GuV_2026-12.xlsx") {
		t.Fatalf("err = %v", err)
	}
	if got := names(t, out); got != "GuV_2026-09.parquet GuV_2026-10.parquet GuV_2026-11.parquet" {
		t.Errorf("the other files must be converted: %s", got)
	}
	if !strings.Contains(stderr, "level=ERROR") || !strings.Contains(stderr, "file=GuV_2026-12.xlsx") || !strings.Contains(stdout, "batch: 3 of 4 files converted") {
		t.Errorf("stdout %q\nstderr %q", stdout, stderr)
	}
	merged := filepath.Join(t.TempDir(), "m.parquet")
	if _, _, err := runCLI(t, "convert", "--in", glob, "--merge", "--out", merged); err == nil || !strings.Contains(err.Error(), "GuV_2026-12.xlsx") || !strings.Contains(err.Error(), "nothing written") {
		t.Errorf("merge with a broken file: %v", err)
	}
	if _, err := os.Stat(merged); !os.IsNotExist(err) {
		t.Error("merge must not write a partial file")
	}
}

func TestConvertBatchStrictMerge(t *testing.T) {
	dir, glob := batchInputs(t)
	bad := writeWorkbook(t, [][]any{{"Nr", "Text", "C100 Alpha", "C200 Beta"}, {"1", "Umsatz", "#REF!", 1}, {"2", "Material", 1, 1}})
	data, _ := os.ReadFile(bad)
	if err := os.WriteFile(filepath.Join(dir, "GuV_2026-12.xlsx"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "m.parquet")
	if _, _, err := runCLI(t, "convert", "--in", glob, "--merge", "--strict", "--out", out); !errors.Is(err, errStrict) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("strict merge with errors must write nothing")
	}
	// without --strict the error is logged and everything is merged
	if _, stderr, err := runCLI(t, "convert", "--in", glob, "--merge", "--out", out); err != nil || !strings.Contains(stderr, "file=GuV_2026-12.xlsx") {
		t.Errorf("non-strict merge: %v\n%s", err, stderr)
	}
}

func TestConvertBatchArgumentErrors(t *testing.T) {
	_, glob := batchInputs(t)
	dir := t.TempDir()
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"--in", glob, "--out", filepath.Join(dir, "x.parquet")}, "looks like a file, but --in matches several files"},
		{[]string{"--in", glob, "--out", dir, "--csv", filepath.Join(dir, "x.csv")}, "--csv"},
		{[]string{"--in", glob, "--merge", "--out", dir}, "--merge writes one file, but --out"},
		{[]string{"--in", glob, "--out", dir, "--report", filepath.Join(dir, "r.csv")}, "--report must be a directory"},
		{[]string{"--in", filepath.Join(dir, "*.xlsx"), "--out", dir}, "matches no files"},
		{[]string{"--in", refWorkbook, "--merge", "--out", filepath.Join(dir, "x.parquet")}, "--merge needs several inputs"},
	}
	for _, tt := range tests {
		if _, _, err := runCLI(t, append([]string{"convert"}, tt.args...)...); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%v: err = %v, want %q", tt.args, err, tt.want)
		}
	}
}

func TestConvertSingleIntoDirectory(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := runCLI(t, "convert", "--in", refWorkbook, "--out", dir); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); got != "GuV_Beispiel.parquet" {
		t.Errorf("files = %s", got)
	}
}

func TestValidateBatch(t *testing.T) {
	dir, glob := batchInputs(t)
	reports := t.TempDir()
	stdout, _, err := runCLI(t, "validate", "--in", glob, "--report", reports)
	if err != nil || strings.Count(stdout, "validated GuV_2026-") != 3 {
		t.Errorf("validate batch: %v\n%s", err, stdout)
	}
	if got := names(t, reports); got != "GuV_2026-09.report.csv GuV_2026-10.report.csv GuV_2026-11.report.csv" {
		t.Errorf("reports = %s", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "GuV_2026-12.xlsx"), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, "validate", "--in", glob); err == nil || !strings.Contains(err.Error(), "1 of 4 files failed: GuV_2026-12.xlsx") {
		t.Errorf("validate with a broken file: %v", err)
	}
	if _, _, err := runCLI(t, "validate", "--in", glob, "--report", filepath.Join(reports, "r.csv")); err == nil || !strings.Contains(err.Error(), "--report must be a directory") {
		t.Errorf("report file in batch: %v", err)
	}
}

// TestBatchSameFileNames: oct/GuV.xlsx and nov/GuV.xlsx are two reports.
// Every input is named by its path below the inputs' common folder — in
// source_file, the per-input outputs and the reports — so neither --merge
// nor the reports can mix them up (both used the bare file name, and the
// merged records were indistinguishable).
func TestBatchSameFileNames(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile(refWorkbook)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"oct", "nov"} {
		if err := os.MkdirAll(filepath.Join(dir, "in", d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "in", d, "GuV.xlsx"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	glob := filepath.Join(dir, "in", "*", "GuV.xlsx")
	sources := func(path string) map[string]int {
		recs, err := parquet.ReadFile[model.Record](path)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int{}
		for _, r := range recs {
			got[r.SourceFile]++
		}
		return got
	}

	t.Run("merge keeps the sources apart", func(t *testing.T) {
		out, reports := filepath.Join(dir, "merged.parquet"), filepath.Join(dir, "reports")
		if _, stderr, err := runCLI(t, "convert", "--in", glob, "--merge", "--out", out, "--report", reports, "--strict"); err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		if got := fmt.Sprint(sources(out)); got != "map[nov/GuV.xlsx:176 oct/GuV.xlsx:176]" {
			t.Errorf("source_file counts = %s", got)
		}
		for _, d := range []string{"oct", "nov"} {
			if _, err := os.Stat(filepath.Join(reports, d, "GuV.report.csv")); err != nil {
				t.Errorf("report of %s: %v", d, err)
			}
		}
	})
	t.Run("one output per input, mirrored", func(t *testing.T) {
		out := filepath.Join(dir, "out")
		if err := os.Mkdir(out, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, stderr, err := runCLI(t, "convert", "--in", glob, "--out", out); err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		for _, d := range []string{"oct", "nov"} {
			if got := fmt.Sprint(sources(filepath.Join(out, d, "GuV.parquet"))); got != "map["+d+"/GuV.xlsx:176]" {
				t.Errorf("%s: source_file counts = %s", d, got)
			}
		}
	})
	t.Run("validate names the inputs the same way", func(t *testing.T) {
		stdout, _, err := runCLI(t, "validate", "--in", glob)
		if err != nil || !strings.Contains(stdout, "validated nov/GuV.xlsx") || !strings.Contains(stdout, "validated oct/GuV.xlsx") {
			t.Errorf("validate: %v\n%s", err, stdout)
		}
	})
	t.Run("inputs in one folder keep their file name", func(t *testing.T) {
		if got := fmt.Sprint(batchNames([]string{filepath.Join(dir, "a.xlsx"), filepath.Join(dir, "b.xlsx")})); got != "[a.xlsx b.xlsx]" {
			t.Errorf("names = %s", got)
		}
	})
	t.Run("same output name is refused before anything is written", func(t *testing.T) {
		d := filepath.Join(dir, "dup")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"GuV.xlsx", "GuV.xlsm"} {
			if err := os.WriteFile(filepath.Join(d, n), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out := t.TempDir()
		_, _, err := runCLI(t, "convert", "--in", filepath.Join(d, "GuV.*"), "--out", out)
		if err == nil || !strings.Contains(err.Error(), "are the same file; one would overwrite the other") {
			t.Fatalf("err = %v", err)
		}
		if got := names(t, out); got != "" {
			t.Errorf("written despite the collision: %s", got)
		}
	})
}
