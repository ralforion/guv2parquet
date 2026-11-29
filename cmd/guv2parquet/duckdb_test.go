package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// duckdb returns the DuckDB CLI, or skips — unless DUCKDB_REQUIRED is set (CI).
func duckdb(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("duckdb")
	if err != nil {
		if os.Getenv("DUCKDB_REQUIRED") != "" {
			t.Fatal("DUCKDB_REQUIRED is set but the duckdb CLI is not in PATH")
		}
		t.Skip("duckdb CLI not installed")
	}
	return p
}

// TestDuckDBIndependentReader converts the reference workbook and reads the
// Parquet file with DuckDB — an independent implementation, which is how
// encoding bugs a parquet-go round trip cannot see are caught (the DATE bug).
func TestDuckDBIndependentReader(t *testing.T) {
	bin := duckdb(t)
	fixClock(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	out := filepath.Join(t.TempDir(), "guv.parquet")
	if _, stderr, err := runCLI(t, "convert", "--in", refWorkbook, "--out", out, "--period", "2026-10-31"); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	view := "CREATE VIEW guv AS SELECT * FROM read_parquet('" + out + "')"

	// the generic checks of scripts/duckdb-check.sql must pass
	script, err := os.Open("../../scripts/duckdb-check.sql")
	if err != nil {
		t.Fatal(err)
	}
	defer script.Close()
	cmd := exec.Command(bin, "-bail", "-cmd", view)
	cmd.Stdin = script
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("duckdb-check.sql failed: %v\n%s", err, b)
	}

	// golden facts (PLAN §2.3), as DuckDB sees them
	queries := map[string]string{
		"value rows":          "SELECT count(*)::VARCHAR FROM guv WHERE record_type = 'value'",
		"component rows":      "SELECT count(*)::VARCHAR FROM guv WHERE record_type = 'calc_component'",
		"Umsatzerloese":       "SELECT value::VARCHAR FROM guv WHERE record_type = 'value' AND lvl1 = '1. Umsatzerloese' AND lvl2 IS NULL AND entity_code = 'Gesamt'",
		"EBITDA":              "SELECT value::VARCHAR FROM guv WHERE record_type = 'value' AND lvl1 = '7. EBITDA' AND entity_code = 'Gesamt'",
		"Jahresueberschuss":   "SELECT value::VARCHAR FROM guv WHERE record_type = 'value' AND lvl1 = '15. Jahresueberschuss' AND entity_code = 'Gesamt'",
		"EBITDA IC-Elim":      "SELECT value::VARCHAR FROM guv WHERE record_type = 'value' AND lvl1 = '7. EBITDA' AND entity_code = 'PC 9999'",
		"details sum Gesamt":  "SELECT sum(value)::VARCHAR FROM guv WHERE record_type = 'value' AND grouping_id = 0 AND entity_code = 'Gesamt'",
		"period":              "SELECT DISTINCT period::VARCHAR FROM guv",
		"load_ts":             "SELECT DISTINCT strftime(load_ts AT TIME ZONE 'UTC', '%Y-%m-%dT%H:%M:%S') FROM guv",
		"EBITDA definition":   "SELECT string_agg(comp_code || ':' || comp_sign, ' ' ORDER BY comp_seq) FROM guv WHERE record_type = 'calc_component' AND lvl1 = '7. EBITDA'",
		"aggregates level 1":  "SELECT string_agg(DISTINCT lvl1_code, ',' ORDER BY lvl1_code) FROM guv WHERE node_type = 'aggregate'",
		"calc totals grouped": "SELECT string_agg(DISTINCT grouping_id::VARCHAR, ',') FROM guv WHERE node_type = 'calc_total'",
	}
	want := map[string]string{
		"value rows": "162", "component rows": "14",
		"Umsatzerloese": "23705000.0000", "EBITDA": "6855000.0000", "Jahresueberschuss": "1396500.0000",
		"EBITDA IC-Elim": "0.0000", "details sum Gesamt": "1396500.0000",
		"period": "2026-10-31", "load_ts": "2026-11-28T12:00:00",
		"EBITDA definition":   "3. Gesamtleistung:1 4:1 5:1 6:1",
		"aggregates level 1":  "1,2,4,5,6,8",
		"calc totals grouped": "7",
	}
	for name, q := range queries {
		b, err := exec.Command(bin, "-json", "-cmd", view, "-c", q).CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v\n%s", name, err, b)
			continue
		}
		var rows []map[string]any
		if err := json.Unmarshal(b, &rows); err != nil || len(rows) != 1 || len(rows[0]) != 1 {
			t.Errorf("%s: unexpected output %s (%v)", name, strings.TrimSpace(string(b)), err)
			continue
		}
		for _, v := range rows[0] {
			if got, _ := v.(string); got != want[name] {
				t.Errorf("%s = %v, want %s", name, v, want[name])
			}
		}
	}
}

// readmeSQL returns the README's DuckDB views (reading file) and its
// calc-total recompute query, so the documented SQL is what the tests run.
func readmeSQL(t *testing.T, file string) (views, recompute string) {
	t.Helper()
	data, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(data)
	section := func(title string) string { // the section's text up to the next heading
		_, after, ok := strings.Cut(readme, "\n## "+title+"\n")
		if !ok {
			t.Fatalf("README has no section %q", title)
		}
		text, _, _ := strings.Cut(after, "\n## ")
		return text
	}
	duck := section("DuckDB")
	start := strings.Index(duck, "CREATE VIEW guv ")
	end := strings.Index(duck, "\n-- every Dremio query")
	if start < 0 || end < start {
		t.Fatal("README DuckDB section: views not found")
	}
	views = strings.ReplaceAll(duck[start:end], "'out/guv.parquet'", "'"+file+"'")
	_, q, ok := strings.Cut(section("Dremio"), "-- Recompute calculated totals from their definition and compare with the sheet\n")
	if !ok {
		t.Fatal("README Dremio section: recompute query not found")
	}
	q, _, _ = strings.Cut(q, ";")
	return views, q
}

// TestDuckDBMergedReports: a merged file (or a folder) holds several
// reports; the check script and the README queries must keep them apart —
// joins on lvl1 alone recomputed EBITDA as 54,840,000 from two copies, and
// the key check flagged 176 valid rows as duplicates.
func TestDuckDBMergedReports(t *testing.T) {
	bin := duckdb(t)
	dir := t.TempDir()
	data, err := os.ReadFile(refWorkbook)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"oct.xlsx", "nov.xlsx"} {
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "merged.parquet")
	if _, stderr, err := runCLI(t, "convert", "--in", filepath.Join(dir, "*.xlsx"), "--merge", "--out", out, "--period", "2026-10-31"); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	view := "CREATE VIEW guv AS SELECT * FROM read_parquet('" + out + "')"
	script, err := os.ReadFile("../../scripts/duckdb-check.sql")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-bail", "-cmd", view)
	cmd.Stdin = strings.NewReader(string(script))
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("duckdb-check.sql rejects a valid merged file: %v\n%s", err, b)
	}

	views, recompute := readmeSQL(t, out)
	query := func(q string) []map[string]any {
		t.Helper()
		b, err := exec.Command(bin, "-json", "-c", views+"\n"+q).CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s\n%s", err, q, b)
		}
		var rows []map[string]any
		if err := json.Unmarshal(b, &rows); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return rows
	}
	rows := query("SELECT source_file, sheet_value::VARCHAR AS sheet, recomputed::VARCHAR AS recomputed FROM (" + recompute + ") " +
		"WHERE calc_total = '7. EBITDA' AND entity_code = 'Gesamt' ORDER BY source_file")
	if got := fmt.Sprint(rows); got != "[map[recomputed:6855000.0000 sheet:6855000.0000 source_file:nov.xlsx] map[recomputed:6855000.0000 sheet:6855000.0000 source_file:oct.xlsx]]" {
		t.Errorf("EBITDA per report = %s", got)
	}
	if rows := query("SELECT count(*) AS n FROM (" + recompute + ") WHERE abs(sheet_value - recomputed) > 0.5"); fmt.Sprint(rows) != "[map[n:0]]" {
		t.Errorf("deviations = %v", rows)
	}
	if rows := query("SELECT count(DISTINCT report_key) AS n FROM guv_rows"); fmt.Sprint(rows) != "[map[n:2]]" {
		t.Errorf("reports = %v", rows)
	}
	// the README's PIVOT keeps the reports apart, too
	pivot := query("SELECT count(*) AS n FROM (PIVOT (SELECT source_file, period, scenario, lvl1, sort_order, entity_code, value FROM guv_values WHERE grouping_id = 7) ON entity_code USING sum(value)) WHERE lvl1 = '7. EBITDA' AND Gesamt = 6855000")
	if fmt.Sprint(pivot) != "[map[n:2]]" {
		t.Errorf("PIVOT EBITDA rows with Gesamt 6,855,000 = %v", pivot)
	}
}
