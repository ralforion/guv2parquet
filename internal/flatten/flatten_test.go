package flatten

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
	"github.com/ralforion/guv2parquet/internal/model"
)

const refWorkbook = "../../testdata/GuV_Beispiel.xlsx"

func flattenFile(t *testing.T, path string, m Meta) Result {
	t.Helper()
	sh, err := excel.Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.Detect(sh)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := hierarchy.Build(sh, l, hierarchy.DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	m.SourceSheet = sh.Name
	return Flatten(sh, l, tree, m)
}

func val(r model.Record) string {
	if r.Value == nil {
		return "NULL"
	}
	return model.DecimalFromBytes16(*r.Value).String()
}

func find(t *testing.T, recs []model.Record, lvl1, entity string) model.Record {
	t.Helper()
	for _, r := range recs {
		if r.RecordType == model.RecordValue && str(r.Lvl1) == lvl1 && r.Lvl2 == nil && str(r.EntityCode) == entity {
			return r
		}
	}
	t.Fatalf("no value record for %s / %s", lvl1, entity)
	return model.Record{}
}

func TestFlattenReferenceGoldenFacts(t *testing.T) {
	period := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	res := flattenFile(t, refWorkbook, Meta{SourceFile: "GuV_Beispiel.xlsx", Period: &period, Scenario: "ACT", Currency: "EUR",
		LoadTS: time.Date(2026, 11, 28, 21, 30, 15, 123456789, time.FixedZone("CET", 3600)), Values: DefaultValueOptions()})
	count := map[string]int{}
	keys := map[string]bool{}
	for _, r := range res.Records {
		count[r.RecordType]++
		key := fmt.Sprint(r.RecordType, str(r.EntityCode), str(r.Lvl1), str(r.Lvl2), str(r.Lvl3), str(r.Lvl4), r.CompSeq)
		if r.CompSeq != nil {
			key += fmt.Sprint(*r.CompSeq)
		}
		if keys[key] {
			t.Errorf("duplicate key %s", key)
		}
		keys[key] = true
	}
	// PLAN §2.3: 27 positions × 6 value columns = 162 value rows; 14 calc_component rows.
	if count[model.RecordValue] != 162 || count[model.RecordCalcComponent] != 14 || len(res.Records) != 176 {
		t.Fatalf("record counts = %v (total %d), want 162 value + 14 calc_component", count, len(res.Records))
	}
	if len(res.Issues) != 0 {
		t.Errorf("issues = %v", res.Issues)
	}
	// golden values, column Gesamt
	for _, g := range []struct{ lvl1, want string }{
		{"1. Umsatzerloese", "23705000.0000"},
		{"3. Gesamtleistung", "24220000.0000"},
		{"7. EBITDA", "6855000.0000"},
		{"9. EBIT", "3265000.0000"},
		{"13. EBT", "1995000.0000"},
		{"15. Jahresueberschuss", "1396500.0000"},
	} {
		if got := val(find(t, res.Records, g.lvl1, "Gesamt")); got != g.want {
			t.Errorf("%s Gesamt = %s, want %s", g.lvl1, got, g.want)
		}
	}
	elim := find(t, res.Records, "7. EBITDA", "PC 9999")
	if val(elim) != "0.0000" || str(elim.ColumnType) != "elimination" {
		t.Errorf("IC-Eliminierung EBITDA = %s (%s), want 0 elimination", val(elim), str(elim.ColumnType))
	}
	e := find(t, res.Records, "7. EBITDA", "PC 1000")
	checks := map[string][2]string{
		"lvl1_code":     {str(e.Lvl1Code), "7"},
		"position_code": {str(e.PositionCode), "7"},
		"position_name": {e.PositionName, "EBITDA"},
		"node_type":     {e.NodeType, "calc_total"},
		"grouping":      {fmt.Sprint(e.GroupingLvl1, e.GroupingLvl2, e.GroupingLvl3, e.GroupingLvl4, e.GroupingID), "0 1 1 1 7"},
		"is_leaf":       {fmt.Sprint(e.IsLeaf), "false"},
		"depth":         {fmt.Sprint(e.Depth), "1"},
		"sort_order":    {fmt.Sprint(e.SortOrder), "18"},
		"calc_formula":  {str(e.CalcFormula), "[3. Gesamtleistung] + [4] + [5] + [6]"},
		"calc_source":   {str(e.CalcSource), "formula"},
		"entity":        {str(e.EntityCode) + "|" + str(e.EntityName), "PC 1000|BU 1 Industrie"},
		"value":         {val(e), "4140000.0000"},
		"formula":       {fmt.Sprint(e.IsFormula, " ", str(e.Formula)), "true C8+C9+C12+C15"},
		"source":        {e.SourceFile + "!" + e.SourceSheet + "!" + str(e.SourceCell), "GuV_Beispiel.xlsx!GuV!C18"},
		"meta":          {fmt.Sprint(e.UnitFactor, str(e.Currency), e.Scenario, model.DateFromDays(*e.Period).Format("2006-01-02")), "1EURACT2026-10-31"},
		"load_ts":       {e.LoadTS.Format(time.RFC3339Nano), "2026-11-28T20:30:15.123Z"},
		"total_pos":     {str(e.TotalPosition), "<nil>"},
	}
	for name, c := range checks {
		if c[0] != c[1] {
			t.Errorf("EBITDA %s = %q, want %q", name, c[0], c[1])
		}
	}
	// a level-2 leaf and a level-1 aggregate
	for _, r := range res.Records {
		if r.RecordType != model.RecordValue || str(r.EntityCode) != "Gesamt" {
			continue
		}
		switch str(r.Lvl2) {
		case "4.1 Roh-, Hilfs- und Betriebsstoffe / Wareneinsatz":
			if r.GroupingID != 0 || !r.IsLeaf || str(r.Lvl1) != "4. Materialaufwand" || str(r.Lvl2Code) != "4.1" || r.Lvl3 != nil || val(r) != "-7250000.0000" {
				t.Errorf("4.1 record = %+v", r)
			}
		case "<nil>":
			if str(r.Lvl1) == "4. Materialaufwand" && (r.GroupingID != 7 || r.IsLeaf || str(r.TotalPosition) != "header" || r.NodeType != "aggregate") {
				t.Errorf("4. record = %+v", r)
			}
		}
	}
	// calc_component rows of EBITDA
	var comps []string
	for _, r := range res.Records {
		if r.RecordType == model.RecordCalcComponent && str(r.Lvl1) == "7. EBITDA" {
			if r.EntityCode != nil || r.Value != nil || r.ColumnType != nil || r.SourceCell != nil || r.GroupingID != 7 || str(r.CalcSource) != "formula" {
				t.Errorf("component row = %+v", r)
			}
			comps = append(comps, fmt.Sprintf("%d:%s:%s:%+d", *r.CompSeq, str(r.CompType), str(r.CompCode), *r.CompSign))
		}
	}
	if got := strings.Join(comps, " "); got != "1:calc_total:3. Gesamtleistung:+1 2:section:4:+1 3:section:5:+1 4:section:6:+1" {
		t.Errorf("EBITDA components = %s", got)
	}
}

func TestFlattenSynthetic(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	grid := [][]any{
		{"Nr", "Text", "C100 Alpha", "Gesamt"},
		{"1", "Umsatz"},
		{"1.1", "Inland", 60, nil}, // D3 gets a formula without cached value below
		{nil, "davon IC", 6, 6},
		{"1.2", "Ausland", "#REF!", 40},
		{nil, "Summe 1", 100, 100},
		{"2.1.1", "Roh", "n/a", "(1.234)"},
		{nil, "Jahresergebnis", 99, 99},
	}
	for r, row := range grid {
		for c, v := range row {
			if v != nil {
				ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
				if err := f.SetCellValue("Sheet1", ref, v); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := f.SetCellFormula("Sheet1", "D3", "C3"); err != nil { // formula without cached value
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "s.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	res := flattenFile(t, p, Meta{SourceFile: "s.xlsx", Scenario: "PLAN", Values: DefaultValueOptions()})
	var got []string
	for _, r := range res.Records {
		got = append(got, fmt.Sprintf("%s|%s|%s|%s|%s|g%d|leaf=%v|%s|%s|%s|raw=%s",
			r.RecordType, r.NodeType, strings.Join(levels(r), ">"), str(r.EntityCode), str(r.TotalPosition),
			r.GroupingID, r.IsLeaf, val(r), str(r.SourceCell), r.PositionName, str(r.ValueRaw)))
	}
	want := []string{
		"value|aggregate|1 Umsatz|C100|footer|g7|leaf=false|100.0000|C6|Umsatz|raw=<nil>",
		"value|aggregate|1 Umsatz|Gesamt|footer|g7|leaf=false|100.0000|D6|Umsatz|raw=<nil>",
		"value|leaf|1 Umsatz>1.1 Inland|C100|<nil>|g0|leaf=true|60.0000|C3|Inland|raw=<nil>",
		"value|leaf|1 Umsatz>1.1 Inland|Gesamt|<nil>|g0|leaf=true|NULL|D3|Inland|raw=<nil>",
		"thereof|thereof|1 Umsatz>1.1 Inland>davon IC|C100|<nil>|g0|leaf=true|6.0000|C4|davon IC|raw=<nil>",
		"thereof|thereof|1 Umsatz>1.1 Inland>davon IC|Gesamt|<nil>|g0|leaf=true|6.0000|D4|davon IC|raw=<nil>",
		"value|leaf|1 Umsatz>1.2 Ausland|C100|<nil>|g0|leaf=true|NULL|C5|Ausland|raw=#REF!",
		"value|leaf|1 Umsatz>1.2 Ausland|Gesamt|<nil>|g0|leaf=true|40.0000|D5|Ausland|raw=<nil>",
		"value|aggregate|2|C100|header|g7|leaf=false|NULL|<nil>|2|raw=<nil>",
		"value|aggregate|2|Gesamt|header|g7|leaf=false|NULL|<nil>|2|raw=<nil>",
		"value|aggregate|2>2.1|C100|header|g3|leaf=false|NULL|<nil>|2.1|raw=<nil>",
		"value|aggregate|2>2.1|Gesamt|header|g3|leaf=false|NULL|<nil>|2.1|raw=<nil>",
		"value|leaf|2>2.1>2.1.1 Roh|C100|<nil>|g0|leaf=true|NULL|C7|Roh|raw=n/a",
		"value|leaf|2>2.1>2.1.1 Roh|Gesamt|<nil>|g0|leaf=true|-1234.0000|D7|Roh|raw=(1.234)",
		"value|grand_total||C100|<nil>|g15|leaf=false|99.0000|C8|Jahresergebnis|raw=<nil>",
		"value|grand_total||Gesamt|<nil>|g15|leaf=false|99.0000|D8|Jahresergebnis|raw=<nil>",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("records:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var issues []string
	for _, is := range res.Issues {
		issues = append(issues, fmt.Sprintf("%s:%s:%s:%s", is.Ref, is.Status, is.Raw, is.Node.Label))
	}
	if got := strings.Join(issues, " "); got != "D3:missing_cache::1.1 Inland C5:error:#REF!:1.2 Ausland C7:text:n/a:2.1.1 Roh" {
		t.Errorf("issues = %s", got)
	}
	r := res.Records[0]
	if r.UnitFactor != 1 || r.Currency != nil || r.Period != nil || r.Scenario != "PLAN" || r.EntityName == nil || *r.EntityName != "Alpha" {
		t.Errorf("meta of first record = %+v", r)
	}
	if res.Records[1].EntityName != nil || str(res.Records[1].ColumnType) != "consolidated" {
		t.Errorf("Gesamt column: name %v type %s", res.Records[1].EntityName, str(res.Records[1].ColumnType))
	}
}

func levels(r model.Record) []string {
	var out []string
	for _, l := range []*string{r.Lvl1, r.Lvl2, r.Lvl3, r.Lvl4} {
		if l != nil {
			out = append(out, *l)
		}
	}
	return out
}

func TestFlattenComputedAndFooterSort(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	grid := [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta"},
		{"1", "Umsatz"},
		{"1.1", "Inland", 60, 30},
		{nil, "Summe 1", 60, 30},
		{"2", "Material"},
		{"2.1", "Roh", -10, nil},
		{"2.2", "Fremd", -5, nil},
		{"3.1.1", "Lücke", 7, 1},
	}
	for r, row := range grid {
		for c, v := range row {
			if v != nil {
				ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
				if err := f.SetCellValue("Sheet1", ref, v); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	p := filepath.Join(t.TempDir(), "c.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	sh, _ := excel.Load(p, "")
	l, _ := layout.Detect(sh)
	opts := hierarchy.DefaultOptions()
	opts.Footer.SortOrder, opts.Footer.MissingValues = "footer", "sum_children"
	tree, err := hierarchy.Build(sh, l, opts)
	if err != nil {
		t.Fatal(err)
	}
	res := Flatten(sh, l, tree, Meta{Scenario: "ACT", Values: DefaultValueOptions()})
	var got []string
	for _, r := range res.Records {
		got = append(got, fmt.Sprintf("%s|%s|%s|sort %d|%s|cell %s", strings.Join(levels(r), ">"), str(r.EntityCode), val(r), r.SortOrder, str(r.TotalPosition), str(r.SourceCell)))
	}
	want := []string{
		"1 Umsatz|C100|60.0000|sort 4|footer|cell C4",
		"1 Umsatz|C200|30.0000|sort 4|footer|cell D4",
		"1 Umsatz>1.1 Inland|C100|60.0000|sort 3|<nil>|cell C3",
		"1 Umsatz>1.1 Inland|C200|30.0000|sort 3|<nil>|cell D3",
		"2 Material|C100|-15.0000|sort 5|computed|cell <nil>",
		"2 Material|C200|NULL|sort 5|computed|cell <nil>",
		"2 Material>2.1 Roh|C100|-10.0000|sort 6|<nil>|cell C6",
		"2 Material>2.1 Roh|C200|NULL|sort 6|<nil>|cell D6",
		"2 Material>2.2 Fremd|C100|-5.0000|sort 7|<nil>|cell C7",
		"2 Material>2.2 Fremd|C200|NULL|sort 7|<nil>|cell D7",
		"3|C100|7.0000|sort 8|computed|cell <nil>",
		"3|C200|1.0000|sort 8|computed|cell <nil>",
		"3>3.1|C100|7.0000|sort 8|computed|cell <nil>",
		"3>3.1|C200|1.0000|sort 8|computed|cell <nil>",
		"3>3.1>3.1.1 Lücke|C100|7.0000|sort 8|<nil>|cell C8",
		"3>3.1>3.1.1 Lücke|C200|1.0000|sort 8|<nil>|cell D8",
	}
	checkRecords(t, got, want)
}

func checkRecords(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("records:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
