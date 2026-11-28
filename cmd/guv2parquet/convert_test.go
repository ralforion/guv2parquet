package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/ralforion/guv2parquet/internal/model"
)

const goldenCSV = "../../testdata/golden/GuV_Beispiel.csv"

func runCLI(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := newRootCmd()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), errb.String(), err
}

func fixClock(t *testing.T, ts time.Time) {
	t.Helper()
	old := now
	now = func() time.Time { return ts }
	t.Cleanup(func() { now = old })
}

// readCSV returns the CSV rows with the given columns blanked.
func readCSV(t *testing.T, data []byte, blank ...string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range blank {
		for i, h := range rows[0] {
			if h == name {
				for _, r := range rows[1:] {
					r[i] = ""
				}
			}
		}
	}
	return rows
}

// TestConvertEndToEnd: convert on the reference workbook writes a Parquet file
// with the golden facts, and its --csv output equals the golden CSV (except
// currency, which only a config can set yet).
func TestConvertEndToEnd(t *testing.T) {
	fixClock(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	dir := t.TempDir()
	out, dbg := filepath.Join(dir, "out", "guv.parquet"), filepath.Join(dir, "debug", "guv.csv")
	stdout, stderr, err := runCLI(t, "convert", "--in", refWorkbook, "--out", out, "--period", "2026-10-31", "--scenario", "ACT", "--csv", dbg)
	if err != nil {
		t.Fatalf("convert: %v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "176 records (162 value, 14 calc_component, 0 thereof) from GuV_Beispiel.xlsx, sheet GuV") ||
		!strings.Contains(stdout, "validation: 0 errors, 1 warnings (rollup 0, column_total 0, calc_total 0)") {
		t.Errorf("summary = %q", stdout)
	}
	// the only finding: Konzernumlagen do not net to 0 (PLAN §2.3 #8)
	if lines := strings.Split(strings.TrimSpace(stderr), "\n"); len(lines) != 1 ||
		!strings.Contains(lines[0], "level=WARN") || !strings.Contains(lines[0], "check=net_zero") || !strings.Contains(lines[0], "cell=H23") {
		t.Errorf("stderr = %q, want the Konzernumlagen warning only", stderr)
	}
	recs, err := parquet.ReadFile[model.Record](out)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 176 {
		t.Fatalf("parquet rows = %d, want 176", len(recs))
	}
	var jue string
	for _, r := range recs {
		if r.RecordType == model.RecordValue && r.Lvl1 != nil && *r.Lvl1 == "15. Jahresueberschuss" && *r.EntityCode == "Gesamt" {
			jue = model.DecimalFromBytes16(*r.Value).String()
		}
		if r.Period == nil || *r.Period != 20757 || r.Scenario != "ACT" || r.SourceFile != "GuV_Beispiel.xlsx" {
			t.Fatalf("meta = period %v scenario %s file %s", r.Period, r.Scenario, r.SourceFile)
		}
	}
	if jue != "1396500.0000" {
		t.Errorf("Jahresueberschuss Gesamt = %s", jue)
	}
	got, err := os.ReadFile(dbg)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(goldenCSV)
	if err != nil {
		t.Fatal(err)
	}
	g, w := readCSV(t, got, "currency"), readCSV(t, want, "currency")
	if len(g) != len(w) {
		t.Fatalf("csv rows = %d, golden %d", len(g), len(w))
	}
	for i := range w {
		if strings.Join(g[i], ",") != strings.Join(w[i], ",") {
			t.Fatalf("csv line %d differs from golden:\ngot  %v\nwant %v", i+1, g[i], w[i])
		}
	}
}

// TestConvertInconsistentSheet: findings (errors too) are only logged; the
// file is written anyway.
func TestConvertInconsistentSheet(t *testing.T) {
	p := writeWorkbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta", "Gesamt"},
		{"1", "Umsatz", 100, 50, 151}, // Gesamt off by 1
		{"1.1", "Inland", 60, 30, 90},
		{"1.2", "Ausland", 30, 20, 50}, // C2 100 ≠ 60 + 30
		{"2.1.1", "Tief", "#REF!", 1, 1},
	})
	out := filepath.Join(t.TempDir(), "w.parquet")
	stdout, stderr, err := runCLI(t, "convert", "--in", p, "--out", out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`level=ERROR msg="Excel error value #REF!" check=cell_value cell=C5`,
		"level=WARN msg=\"parent gap: position 2.1 has no parent row 2; virtual parent created\" check=hierarchy cell=A5",
		"check=rollup cell=C2", "expected=90.0000 actual=100.0000",
		"check=column_total cell=E2", "expected=150.0000 actual=151.0000",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if !strings.Contains(stdout, "validation: 1 errors, ") || !strings.Contains(stdout, "rollup 2, column_total 1") {
		t.Errorf("summary = %q", stdout)
	}
	recs, err := parquet.ReadFile[model.Record](out)
	if err != nil || len(recs) != 18 || recs[0].Period != nil || recs[0].Scenario != "ACT" {
		t.Errorf("records = %d, %v", len(recs), err)
	}
}

func TestConvertErrors(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "x.parquet")
	dup := writeWorkbook(t, [][]any{{"Nr", "Text", "C100"}, {"1", "A", 1}, {"1", "B", 2}})
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"bad period", []string{"--period", "31.10.2026"}, `invalid --period "31.10.2026": want YYYY-MM-DD`},
		{"bad scenario", []string{"--scenario", "ACT 2"}, `invalid --scenario "ACT 2"`},
		{"config (M7)", []string{"--config", "c.yaml"}, "convert --config: not implemented"},
		{"report (M5)", []string{"--report", "r.csv"}, "convert --report: not implemented"},
		{"strict (M5)", []string{"--strict"}, "convert --strict: not implemented"},
		{"unknown sheet", []string{"--sheet", "Nope"}, "sheet not found"},
		{"output is a directory", []string{"--out", dir}, "move output into place"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"convert", "--in", refWorkbook, "--out", out}, tt.args...)
			if _, _, err := runCLI(t, args...); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
	if _, _, err := runCLI(t, "convert", "--in", dup, "--out", out); err == nil || !strings.Contains(err.Error(), "hierarchy: A3: duplicate position") {
		t.Errorf("duplicate: err = %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("failed runs must not leave %s behind (stat err %v)", out, err)
	}
}
