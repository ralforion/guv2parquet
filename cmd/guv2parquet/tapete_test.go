package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/ralforion/guv2parquet/internal/model"
)

// tapeteWorkbook writes a small consolidation column report ("Tapete",
// Spaltenreport) with values: balance sheet, P&L with KPIs and a breakdown
// stacked in one sheet, totals below their children, two companies, the
// holding sum, three consolidation columns, the group, and a prior-year
// column. Every total adds up: rollups, calc totals and column totals hold.
func tapeteWorkbook(t *testing.T) string {
	t.Helper()
	// columns: C, D companies · E spacer · F SUMME · G KapKo · H SchuKo · I A und E · J Gesamt-Konzern · K prior year
	type vec = [5]int // C, D, G, H, I
	row := func(code, text string, v vec) []any {
		sum := v[0] + v[1]
		return []any{code, text, v[0], v[1], nil, sum, v[2], v[3], v[4], sum + v[2] + v[3] + v[4], 999}
	}
	add := func(vs ...vec) (s vec) {
		for _, v := range vs {
			for i := range s {
				s[i] += v[i]
			}
		}
		return s
	}
	neg := func(v vec) vec { return vec{-v[0], -v[1], -v[2], -v[3], -v[4]} }
	kasse, bank, ford := vec{10, 5, 0, 0, 0}, vec{100, 50, 0, -20, 0}, vec{200, 80, 0, -30, 0}
	liquide := add(kasse, bank)
	kapital, ruecklagen, verb := vec{150, 60, -100, 0, 0}, vec{60, 25, 100, 0, 0}, vec{100, 50, 0, -50, 0}
	ek := add(kapital, ruecklagen)
	u1, u2 := vec{1000, 400, 0, 0, 0}, vec{200, 100, 0, 0, -300}
	umsatz := add(u1, u2)
	material, afa := vec{-600, -250, 0, 0, 300}, vec{-100, -50, -20, 0, 0}
	zwischen := add(umsatz, material, afa)
	ebitda := add(zwischen, neg(afa))
	bereinigungen := vec{10, 0, 0, 0, 0}
	lizenzen, it := vec{-30, -20, 0, 0, 0}, vec{-20, 0, 0, 0, 0}

	grid := [][]any{
		{nil, "Buchungskreis", 100, 200, " "},
		{nil, "Teilkonzern Nord = 1", 1, 0},
		{nil, nil, 100, 201}, // codes again; 201 ≠ 200 is a warning
		{nil, nil, "Muster Nord GmbH", "Muster Süd AG", nil, "SUMME", "KapKo", "Schuko", "A und E", "Gesamt-Konzern", "12/31/2025"},
		{},
		// Bilanz: rows 6-16
		row("1.1.", "Kasse", kasse),
		row("1.2.", "Bank", bank),
		row("1", "Liquide Mittel", liquide),
		row("2", "Forderungen", ford),
		row("3", "A K T I V A", add(liquide, ford)),
		{},
		row("4.1.", "Gezeichnetes Kapital", kapital),
		row("4.2.", "Rücklagen", ruecklagen),
		row("4", "Eigenkapital", ek),
		row("5", "Verbindlichkeiten", verb),
		row("6", "P A S S I V A", add(ek, verb)),
		{}, {}, {},
		// GuV with KPIs: rows 20-30
		row("1.1", "Umsatzerlöse Dritte", u1),
		row("1.2", "Umsatzerlöse verbundene Unternehmen", u2),
		row("1", "Umsatzerlöse", umsatz),
		row("2", "Materialaufwand", material),
		{nil, "in %", 0.5, 0.625, nil, 0.5294, nil, nil, nil, 0.4, 0.5},
		row("3", "Abschreibungen", afa),
		row("4", "Zwischensumme (1+2+3)", zwischen),
		row("5", "EBITDA", ebitda),
		{nil, "in % vom Umsatz", 0.5, 0.5, nil, 0.5, nil, nil, nil, 0.4286, 0.4},
		row("", "Bereinigungen", bereinigungen),
		row("", "bereinigtes EBITDA", add(ebitda, bereinigungen)),
		{}, {}, {},
		// breakdown: rows 34-36, its own numbering
		row("G2.", "Materialaufwand verbundene Unternehmen", add(lizenzen, it)),
		row("1", "Lizenzen", lizenzen),
		row("2", "IT-Leistungen", it),
	}
	return writeWorkbook(t, grid)
}

const tapeteConfig = `
header: {entity_code_row: 1, entity_name_row: 4, entity_code_check_row: 3, group_rows: [2]}
data:
  label: {mode: split, code_col: A, text_col: B}
  value_cols: "C:"            # open: up to the group column (end_at), the prior year after it is not read
columns:
  end_at: Gesamt-Konzern
meta: {unit_factor: 1000, currency: EUR}
statements:
  - name: Bilanz
    first_row: 6
    hierarchy:
      calc_total_definitions: {"3": ["+1", "+2"], "6": ["+4", "+5"]}
  - name: GuV
    first_row: 20
    hierarchy:
      calc_total_definitions:
        "4": ["+1", "+2", "+3"]
        "5": ["+4", "-3"]
        Bereinigungen: []
        bereinigtes EBITDA: ["+5", "+Bereinigungen"]
  - name: Aufriss G2
    first_row: 34
    hierarchy:
      calc_total_definitions:
        "G2. Materialaufwand verbundene Unternehmen": ["+1", "+2"]
`

func TestTapeteEndToEnd(t *testing.T) {
	fixClock(t, time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	in := tapeteWorkbook(t)
	cfg := writeFile(t, "tapete.yaml", tapeteConfig)
	recs, out, err := convertStrict(t, in, cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "wrote") || !strings.Contains(out, "154 value, 13 calc_component, 0 thereof, 14 ratio") ||
		!strings.Contains(out, "validation: 0 errors, 1 warnings (rollup 0, column_total 0, calc_total 0)") {
		t.Errorf("output:\n%s", out)
	}
	if !strings.Contains(out, `entity code \"201\" in row 3 differs from \"200\" in header row 1`) {
		t.Errorf("no check-row warning:\n%s", out)
	}

	find := func(statement, label, entity string) model.Record {
		t.Helper()
		for _, r := range recs {
			lbl := ""
			for _, l := range []*string{r.Lvl1, r.Lvl2, r.Lvl3, r.Lvl4} {
				if l != nil {
					lbl = *l
				}
			}
			if deref(r.Statement) == statement && lbl == label && deref(r.EntityCode) == entity {
				return r
			}
		}
		t.Fatalf("no record %s / %s / %s", statement, label, entity)
		return model.Record{}
	}
	// a total below its children: its own row's values, total_position footer
	r := find("Bilanz", "1 Liquide Mittel", "100")
	if valueOf(r) != "110.00" || deref(r.SourceCell) != "C8" || deref(r.TotalPosition) != "footer" || r.NodeType != "aggregate" || r.SortOrder != 8 {
		t.Errorf("Liquide Mittel = %s %v %v %s %d", valueOf(r), deref(r.SourceCell), deref(r.TotalPosition), r.NodeType, r.SortOrder)
	}
	// the same codes in another statement
	if r := find("GuV", "1 Umsatzerlöse", "Gesamt-Konzern"); valueOf(r) != "1400.00" || deref(r.SourceCell) != "J22" {
		t.Errorf("Umsatzerlöse Konzern = %s %v", valueOf(r), deref(r.SourceCell))
	}
	if r := find("Aufriss G2", "1 Lizenzen", "200"); r.Depth != 1 || deref(r.ColumnType) != "entity" {
		t.Errorf("breakdown item = %+v", r)
	}
	// group membership, names as codes of total and consolidation columns
	groups := map[string]any{}
	for _, r := range recs {
		if r.RecordType == model.RecordValue {
			groups[deref(r.EntityCode).(string)+"|"+deref(r.ColumnType).(string)] = deref(r.EntityGroups)
		}
	}
	want := map[string]any{
		"100|entity": "Teilkonzern Nord", "200|entity": nil, "SUMME|sum": nil,
		"KapKo|consolidation": nil, "Schuko|consolidation": nil, "A und E|consolidation": nil, "Gesamt-Konzern|corporate_group": nil,
	}
	if len(groups) != len(want) {
		t.Errorf("columns = %v", groups)
	}
	for k, v := range want {
		if groups[k] != v {
			t.Errorf("entity_groups %s = %v, want %v", k, groups[k], v)
		}
	}
	// percentages: ratio rows of the position above, unit_factor 1
	r = find("GuV", "in % vom Umsatz", "100")
	if r.RecordType != model.RecordRatio || r.NodeType != "ratio" || r.UnitFactor != 1 || deref(r.Lvl1) != "5 EBITDA" || !r.IsLeaf || valueOf(r) != "0.50" {
		t.Errorf("ratio = %+v", r)
	}
	if r := find("GuV", "5 EBITDA", "100"); r.UnitFactor != 1000 || deref(r.CalcFormula) != "[4 Zwischensumme (1+2+3)] - [3]" {
		t.Errorf("EBITDA = %d %v", r.UnitFactor, deref(r.CalcFormula))
	}
	// an input calc total: no formula, no components
	if r := find("GuV", "Bereinigungen", "100"); r.NodeType != "calc_total" || r.CalcFormula != nil || deref(r.CalcSource) != "config" || valueOf(r) != "10.00" {
		t.Errorf("Bereinigungen = %+v", r)
	}
	var stmts []string
	for _, r := range recs {
		if s := deref(r.Statement); s != nil && !slices.Contains(stmts, s.(string)) {
			stmts = append(stmts, s.(string))
		}
	}
	if strings.Join(stmts, ",") != "Bilanz,GuV,Aufriss G2" {
		t.Errorf("statements = %v", stmts)
	}

	// frozen by inspect --write-config, the config converts identically
	frozen := filepath.Join(t.TempDir(), "frozen.yaml")
	if _, stderr, err := runCLI(t, "inspect", "--in", in, "--config", cfg, "--write-config", frozen); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	again, out, err := convertStrict(t, in, frozen)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Join(facts(recs), "\n") != strings.Join(facts(again), "\n") || len(again) != len(recs) {
		b, _ := os.ReadFile(frozen)
		t.Errorf("frozen config converts differently:\n%s", b)
	}
}

func TestTapeteInspect(t *testing.T) {
	in := tapeteWorkbook(t)
	cfg := writeFile(t, "tapete.yaml", tapeteConfig)
	got := runInspectArgs(t, "--in", in, "--config", cfg, "--rows", "0")
	for _, want := range []string{
		"C    entity           100             Muster Nord GmbH  100     Teilkonzern Nord",
		"(empty spacer columns left out: E)",
		"D3: entity code \"201\" in row 3 differs from \"200\" in header row 1",
		"Statements (3):",
		"Bilanz      6-19   10",
		"GuV         20-33  11",
		"Aufriss G2  34-36  3",
		"8    Bilanz      1    1     1 Liquide Mittel",
		"aggregate   footer A8",
		"A24   in %                                        ratio of 2 Materialaufwand",
		"29   GuV         Bereinigungen                               config  (input, no components)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("inspect output lacks %q:\n%s", want, got)
		}
	}
}

func TestTapeteDuckDB(t *testing.T) {
	bin := duckdb(t)
	out := filepath.Join(t.TempDir(), "tapete.parquet")
	if _, stderr, err := runCLI(t, "convert", "--in", tapeteWorkbook(t), "--config", writeFile(t, "tapete.yaml", tapeteConfig), "--out", out); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	script, err := os.Open("../../scripts/duckdb-check.sql")
	if err != nil {
		t.Fatal(err)
	}
	defer script.Close()
	cmd := exec.Command(bin, "-bail", "-cmd", "CREATE VIEW guv AS SELECT * FROM read_parquet('"+out+"')")
	cmd.Stdin = script
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("duckdb-check.sql failed: %v\n%s", err, b)
	}
	if !strings.Contains(string(b), "calc_total_deviations") || !strings.Contains(string(b), "│                     0 │") {
		t.Errorf("deviations:\n%s", b)
	}
	recs, err := parquet.ReadFile[model.Record](out)
	if err != nil || len(recs) != 154+13+14 {
		t.Errorf("read back: %d records, %v", len(recs), err)
	}
}
