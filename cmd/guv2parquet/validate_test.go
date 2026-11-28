package main

import (
	"encoding/csv"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readReport(t *testing.T, path string) [][]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// brokenSheet has one error (#REF! in C4, so 1.2 is NULL) and three sum
// warnings: rollup C2 (100 vs 60), rollup D2 and column total D2 (101 vs 100).
func brokenSheet(t *testing.T) string {
	return writeWorkbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "Gesamt"},
		{"1", "Umsatz", 100, 101},
		{"1.1", "Inland", 60, 60},
		{"1.2", "Ausland", "#REF!", 40},
	})
}

func TestConvertReportAndStrictOnReference(t *testing.T) {
	dir := t.TempDir()
	out, rep := filepath.Join(dir, "guv.parquet"), filepath.Join(dir, "reports", "report.csv")
	stdout, _, err := runCLI(t, "convert", "--in", refWorkbook, "--out", out, "--report", rep, "--strict")
	if err != nil {
		t.Fatalf("strict convert of the reference file (warnings only) failed: %v", err)
	}
	if !strings.Contains(stdout, "wrote "+rep+" (validation report, 1 findings)") {
		t.Errorf("stdout = %q", stdout)
	}
	rows := readReport(t, rep)
	if len(rows) != 2 || rows[1][0] != "warning" || rows[1][1] != "net_zero" || rows[1][2] != "H23" || rows[1][6] != "-920000.0000" {
		t.Errorf("report = %v", rows)
	}
	if _, err := os.Stat(out); err != nil {
		t.Errorf("output missing: %v", err)
	}
}

func TestConvertStrictWithErrors(t *testing.T) {
	dir := t.TempDir()
	in := brokenSheet(t)
	out, rep := filepath.Join(dir, "guv.parquet"), filepath.Join(dir, "report.csv")

	// without --strict: converted, findings only logged
	if _, stderr, err := runCLI(t, "convert", "--in", in, "--out", out, "--report", rep); err != nil {
		t.Fatalf("non-strict convert failed: %v", err)
	} else if !strings.Contains(stderr, "level=ERROR") {
		t.Errorf("stderr = %q", stderr)
	}
	if err := os.Remove(out); err != nil {
		t.Fatalf("output not written without --strict: %v", err)
	}

	// with --strict: exit ≠ 0, no output, report written
	stdout, _, err := runCLI(t, "convert", "--in", in, "--out", out, "--report", rep, "--strict")
	if !errors.Is(err, errStrict) || !strings.Contains(err.Error(), "1 errors; "+out+" not written") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("strict failure must not write %s (stat %v)", out, err)
	}
	if !strings.Contains(stdout, "validation: 1 errors, 3 warnings (rollup 2, column_total 1, calc_total 0)") {
		t.Errorf("stdout = %q", stdout)
	}
	rows := readReport(t, rep)
	if len(rows) != 5 || rows[1][0] != "error" || rows[1][1] != "cell_value" || rows[1][2] != "C4" {
		t.Errorf("report = %v", rows)
	}
	var code int
	var so, se strings.Builder
	code = run([]string{"convert", "--in", in, "--out", out, "--strict"}, &so, &se)
	if code != 1 || !strings.Contains(se.String(), "validation failed (--strict): 1 errors") {
		t.Errorf("exit code %d, stderr %q", code, se.String())
	}
}

func TestValidateCommand(t *testing.T) {
	dir := t.TempDir()
	rep := filepath.Join(dir, "r.csv")
	stdout, stderr, err := runCLI(t, "validate", "--in", refWorkbook, "--report", rep)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "validated GuV_Beispiel.xlsx, sheet GuV: 27 positions × 6 value columns") ||
		!strings.Contains(stdout, "validation: 0 errors, 1 warnings") || !strings.Contains(stderr, "check=net_zero") {
		t.Errorf("stdout %q\nstderr %q", stdout, stderr)
	}
	if rows := readReport(t, rep); len(rows) != 2 {
		t.Errorf("report rows = %d", len(rows))
	}
	if _, _, err := runCLI(t, "validate", "--in", refWorkbook, "--strict"); err != nil {
		t.Errorf("strict validate of the reference file: %v", err)
	}
	broken := brokenSheet(t)
	if _, _, err := runCLI(t, "validate", "--in", broken); err != nil {
		t.Errorf("validate without --strict must succeed: %v", err)
	}
	if _, _, err := runCLI(t, "validate", "--in", broken, "--strict"); !errors.Is(err, errStrict) {
		t.Errorf("strict validate with errors: err = %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("validate wrote %v, want only the report", entries)
	}
	if _, _, err := runCLI(t, "validate", "--in", refWorkbook, "--report", dir); err == nil || !strings.Contains(err.Error(), "--report") {
		t.Errorf("report into a directory: err = %v", err)
	}
}
