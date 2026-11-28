package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/model"
)

// TestWriteConfigThenConvert: inspect --write-config freezes the detected
// layout; converting with it reproduces the auto-detected output, only with
// calc_source = config.
func TestWriteConfigThenConvert(t *testing.T) {
	fixClock(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	dir := t.TempDir()
	cfg := filepath.Join(dir, "cfg", "layout.yaml")
	stdout, _, err := runCLI(t, "inspect", "--in", refWorkbook, "--rows", "1", "--write-config", cfg)
	if err != nil || !strings.Contains(stdout, "wrote "+cfg) {
		t.Fatalf("write-config: %v\n%s", err, stdout)
	}
	auto, withCfg := filepath.Join(dir, "auto.csv"), filepath.Join(dir, "cfg.csv")
	if _, _, err := runCLI(t, "convert", "--in", refWorkbook, "--out", filepath.Join(dir, "a.parquet"), "--csv", auto, "--period", "2026-10-31"); err != nil {
		t.Fatal(err)
	}
	out, _, err := runCLI(t, "convert", "--in", refWorkbook, "--config", cfg, "--out", filepath.Join(dir, "c.parquet"), "--csv", withCfg, "--period", "2026-10-31")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "validation: 0 errors, 1 warnings") {
		t.Errorf("summary = %q", out)
	}
	a, _ := os.ReadFile(auto)
	c, _ := os.ReadFile(withCfg)
	ga, gc := readCSV(t, a), readCSV(t, c)
	srcCol := -1
	for i, h := range ga[0] {
		if h == "calc_source" {
			srcCol = i
		}
	}
	configured := 0
	for i := range ga {
		if gc[i][srcCol] == "config" {
			configured++
			if ga[i][srcCol] != "formula" {
				t.Fatalf("line %d: calc_source %q → %q", i+1, ga[i][srcCol], gc[i][srcCol])
			}
			ga[i][srcCol], gc[i][srcCol] = "", ""
		}
		if strings.Join(ga[i], ",") != strings.Join(gc[i], ",") {
			t.Fatalf("line %d differs:\nauto   %v\nconfig %v", i+1, ga[i], gc[i])
		}
	}
	if configured != 6*6+14 { // 6 calc totals × 6 columns + 14 components
		t.Errorf("%d records with calc_source = config, want 50", configured)
	}

	// the frozen config is a contract: a renamed column header fails
	data, _ := os.ReadFile(cfg)
	broken := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(broken, []byte(strings.Replace(string(data), "header: Gesamt", "header: Total Konzern", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, "convert", "--in", refWorkbook, "--config", broken, "--out", filepath.Join(dir, "x.parquet")); err == nil ||
		!strings.Contains(err.Error(), `sheet does not match the config: column H header is "Gesamt", config expects "Total Konzern"`) {
		t.Errorf("contract: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.parquet")); !os.IsNotExist(err) {
		t.Error("no output on contract violation")
	}
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestConfigOverridesPastedValues: a sheet without formulas where 3. is a
// calc total only the config knows; meta from the config, flags win.
func TestConfigOverridesPastedValues(t *testing.T) {
	in := writeWorkbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta", "Kommentar", "Konzern"},
		{"1.", "Umsatz", 100, 50, "ok", 150},
		{"2.", "Material", "(30)", -20, nil, -50},
		{"3.", "Rohergebnis", 70, 30, nil, 100},
	})
	cfg := writeFile(t, "c.yaml", `
columns:
  skip: [Kommentar]
hierarchy:
  calc_total_definitions:
    "3. Rohergebnis": ["+1", "+2"]
meta:
  unit_factor: 1000
  currency: EUR
  period: 2026-09-30
  scenario: FC
values:
  locale: de
`)
	out := filepath.Join(t.TempDir(), "o.parquet")
	if _, stderr, err := runCLI(t, "convert", "--in", in, "--config", cfg, "--out", out); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	recs, err := parquet.ReadFile[model.Record](out)
	if err != nil {
		t.Fatal(err)
	}
	var calcSource, mat string
	comps := 0
	for _, r := range recs {
		if r.UnitFactor != 1000 || r.Currency == nil || *r.Currency != "EUR" || r.Scenario != "FC" ||
			r.Period == nil || model.DateFromDays(*r.Period).Format(time.DateOnly) != "2026-09-30" {
			t.Fatalf("meta = %+v", r)
		}
		if r.RecordType == model.RecordCalcComponent {
			comps++
		}
		if r.RecordType == model.RecordValue && *r.Lvl1 == "3. Rohergebnis" {
			calcSource = *r.CalcSource
		}
		if r.RecordType == model.RecordValue && *r.Lvl1 == "2. Material" && *r.EntityCode == "C100" {
			mat = model.DecimalFromBytes16(*r.Value).String()
		}
	}
	if len(recs) != 3*3+2 || comps != 2 || calcSource != "config" || mat != "-30.0000" {
		t.Errorf("records %d, components %d, calc_source %q, Material C100 %s", len(recs), comps, calcSource, mat)
	}
	// command-line flags win over meta.period / meta.scenario
	if _, _, err := runCLI(t, "convert", "--in", in, "--config", cfg, "--out", out, "--period", "2026-12-31", "--scenario", "ACT"); err != nil {
		t.Fatal(err)
	}
	recs, _ = parquet.ReadFile[model.Record](out)
	if recs[0].Scenario != "ACT" || model.DateFromDays(*recs[0].Period).Format(time.DateOnly) != "2026-12-31" {
		t.Errorf("flags did not win: scenario %s period %d", recs[0].Scenario, *recs[0].Period)
	}
	// validate and inspect honour the config too
	if stdout, _, err := runCLI(t, "validate", "--in", in, "--config", cfg); err != nil || !strings.Contains(stdout, "3 positions × 3 value columns") {
		t.Errorf("validate: %v\n%s", err, stdout)
	}
	if stdout, _, err := runCLI(t, "inspect", "--in", in, "--config", cfg); err != nil || !strings.Contains(squeeze(stdout), "4 3. Rohergebnis config [1] + [2]") {
		t.Errorf("inspect: %v\n%s", err, stdout)
	}
}

func TestConfigErrorsInCommands(t *testing.T) {
	bad := writeFile(t, "bad.yaml", "data:\n  label:\n    mode: both\n")
	for _, cmd := range []string{"inspect", "validate"} {
		if _, _, err := runCLI(t, cmd, "--in", refWorkbook, "--config", bad); err == nil || !strings.Contains(err.Error(), "invalid config") {
			t.Errorf("%s: err = %v", cmd, err)
		}
	}
	idx := writeFile(t, "idx.yaml", "sheet_index: 1\n")
	if stdout, _, err := runCLI(t, "inspect", "--in", refWorkbook, "--config", idx); err == nil || !strings.Contains(err.Error(), `sheet "Info"`) {
		t.Errorf("sheet_index 1 selects the Info sheet: %v\n%s", err, stdout)
	}
	if _, _, err := runCLI(t, "inspect", "--in", refWorkbook, "--sheet", "GuV", "--config", idx); err != nil {
		t.Errorf("--sheet wins over sheet_index: %v", err)
	}
	dir := t.TempDir()
	if _, _, err := runCLI(t, "inspect", "--in", refWorkbook, "--write-config", dir); err == nil || !strings.Contains(err.Error(), "--write-config") {
		t.Errorf("write-config into a directory: %v", err)
	}
}

func TestConvertWithCodeRegex(t *testing.T) {
	in := writeWorkbook(t, [][]any{
		{"Position", "C100 Alpha", "C200 Beta"},
		{"K10 Umsatz", 100, 50},
		{"K10-1 Inland", 60, 30},
		{"K10-2 Ausland", 40, 20},
		{"K20 Material", -30, -20},
	})
	// K codes are no built-in code shape; code_regex also drives the layout detection
	cfg := writeFile(t, "codes.yaml", "hierarchy:\n  code_regex: '^(K\\d+)(?:-(\\d+))?\\s+(.+)$'\n")
	out := filepath.Join(t.TempDir(), "k.parquet")
	if _, _, err := runCLI(t, "convert", "--in", in, "--out", out); err == nil {
		t.Error("without config the K codes are not found (want an error)")
	}
	stdout, stderr, err := runCLI(t, "convert", "--in", in, "--config", cfg, "--out", out)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "8 records (8 value") || !strings.Contains(stdout, "validation: 0 errors, 0 warnings") {
		t.Errorf("stdout = %q", stdout)
	}
	recs, err := parquet.ReadFile[model.Record](out)
	if err != nil {
		t.Fatal(err)
	}
	if r := recs[2]; *r.Lvl1 != "K10 Umsatz" || *r.Lvl2 != "K10-1 Inland" || *r.Lvl2Code != "K10.1" || r.GroupingID != 0 {
		t.Errorf("K10-1 record = lvl1 %s lvl2 %s code %s grouping %d", *r.Lvl1, *r.Lvl2, *r.Lvl2Code, r.GroupingID)
	}
}

func TestSkipHiddenCommands(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	for r, row := range [][]any{{"Nr", "Text", "C100 Alpha", "C200 Beta"}, {"1", "Umsatz", 100, 50}, {"1.1", "Inland", 60, 30}, {"1.2", "Ausland", 40, 20}} {
		for c, v := range row {
			ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
			if err := f.SetCellValue("Sheet1", ref, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.SetRowVisible("Sheet1", 4, false); err != nil {
		t.Fatal(err)
	}
	if err := f.SetColVisible("Sheet1", "D", false); err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(t.TempDir(), "h.xlsx")
	if err := f.SaveAs(in); err != nil {
		t.Fatal(err)
	}
	cfg := writeFile(t, "skip.yaml", "data:\n  skip_hidden: true\n")
	out := filepath.Join(t.TempDir(), "h.parquet")

	stdout, _, err := runCLI(t, "inspect", "--in", in)
	if err != nil || !strings.Contains(stdout, "Hidden:      rows 4; columns D — included (data.skip_hidden: true leaves them out)") {
		t.Errorf("inspect default: %v\n%s", err, stdout)
	}
	stdout, _, err = runCLI(t, "inspect", "--in", in, "--config", cfg)
	if err != nil || !strings.Contains(stdout, "rows 4; columns D — skipped (data.skip_hidden)") {
		t.Errorf("inspect skip: %v\n%s", err, stdout)
	}
	if stdout, _, err = runCLI(t, "convert", "--in", in, "--out", out); err != nil || !strings.Contains(stdout, "6 records (6 value") {
		t.Errorf("convert default (3 positions × 2 columns): %v\n%s", err, stdout)
	}
	if stdout, _, err = runCLI(t, "convert", "--in", in, "--out", out, "--config", cfg); err != nil || !strings.Contains(stdout, "2 records (2 value") {
		t.Errorf("convert skip (2 positions × 1 column): %v\n%s", err, stdout)
	}
}

// TestExampleConfig: configs/example-layout.yaml describes the reference
// workbook; converting with it reproduces the golden CSV byte for byte
// (incl. currency EUR, which only a config can set).
func TestExampleConfig(t *testing.T) {
	fixClock(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	dir := t.TempDir()
	csvOut := filepath.Join(dir, "guv.csv")
	stdout, stderr, err := runCLI(t, "convert", "--in", refWorkbook, "--config", "../../configs/example-layout.yaml",
		"--out", filepath.Join(dir, "guv.parquet"), "--csv", csvOut, "--period", "2026-10-31")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "validation: 0 errors, 1 warnings") {
		t.Errorf("summary = %q", stdout)
	}
	got, err := os.ReadFile(csvOut)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(goldenCSV)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		g, w := readCSV(t, got), readCSV(t, want)
		for i := range min(len(g), len(w)) {
			if strings.Join(g[i], ",") != strings.Join(w[i], ",") {
				t.Fatalf("line %d differs from the golden CSV:\ngot  %v\nwant %v", i+1, g[i], w[i])
			}
		}
		t.Fatalf("%d lines, golden %d", len(g), len(w))
	}
}

func TestConvertDepthFromSpaces(t *testing.T) {
	in := writeWorkbook(t, [][]any{
		{"Position", "C100 Alpha"},
		{"Umsatzerlöse", 100},
		{"   Inland", 60},
		{"   Ausland", 40},
		{"Materialaufwand", -30},
	})
	cfg := writeFile(t, "spaces.yaml", "header:\n  entity_code_row: 1\ndata:\n  label:\n    code_col: A\n    depth_from: spaces\n")
	out := filepath.Join(t.TempDir(), "s.parquet")
	stdout, stderr, err := runCLI(t, "convert", "--in", in, "--config", cfg, "--out", out)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "4 records (4 value") || !strings.Contains(stdout, "validation: 0 errors, 0 warnings") {
		t.Errorf("stdout = %q\nstderr = %q", stdout, stderr)
	}
	recs, err := parquet.ReadFile[model.Record](out)
	if err != nil {
		t.Fatal(err)
	}
	r := recs[1] // Inland
	if *r.Lvl1 != "Umsatzerlöse" || *r.Lvl2 != "Inland" || *r.Lvl1Code != "1" || *r.Lvl2Code != "1.1" || r.PositionName != "Inland" || r.GroupingID != 0 || recs[0].GroupingID != 7 {
		t.Errorf("Inland = lvl1 %s lvl2 %s codes %s/%s grouping %d; Umsatz grouping %d", *r.Lvl1, *r.Lvl2, *r.Lvl1Code, *r.Lvl2Code, r.GroupingID, recs[0].GroupingID)
	}
}
