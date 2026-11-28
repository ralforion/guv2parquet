package writer

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/ralforion/guv2parquet/internal/model"
)

func TestCSVHeaderMatchesParquetSchema(t *testing.T) {
	var names []string
	for _, f := range parquet.SchemaOf(model.Record{}).Fields() {
		names = append(names, f.Name())
	}
	if got := strings.Join(CSVHeader(), ","); got != strings.Join(names, ",") {
		t.Errorf("csv header\n%s\n!= parquet columns\n%s", got, strings.Join(names, ","))
	}
}

func TestWriteCSV(t *testing.T) {
	period := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	full := model.Record{
		PositionName: `Roh-, Hilfs- "und" Betriebsstoffe`, Depth: 2, NodeType: model.NodeLeaf, IsLeaf: true,
		SortOrder: 10, RecordType: model.RecordValue, EntityCode: model.Str("PC 1000"),
		Value: model.MustParseDecimal("-7250000.5").Ptr16(), ValueRaw: model.Str("(7.250.000,5)"),
		UnitFactor: 1000, Period: model.Date(&period), Scenario: "ACT", IsFormula: true, Formula: model.Str("SUM(C10:G10)"),
		SourceFile: "a,b.xlsx", SourceSheet: "GuV", SourceCell: model.Str("H10"),
		LoadTS: time.Date(2026, 11, 28, 21, 30, 15, 123456789, time.FixedZone("CET", 3600)),
	}
	full.SetLevels([]string{"4. Materialaufwand", "4.1 Roh"}, []string{"4", "4.1"})
	comp := model.Record{PositionName: "EBITDA", RecordType: model.RecordCalcComponent, CompSeq: model.I32(2), CompSign: model.I32(-1), CompCode: model.Str("6")}
	var buf bytes.Buffer
	if err := WriteCSV(&buf, []model.Record{full, comp}); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want header + 2", len(rows))
	}
	col := map[string]int{}
	for i, name := range rows[0] {
		col[name] = i
	}
	want := map[string]string{
		"lvl1": "4. Materialaufwand", "lvl2_code": "4.1", "lvl3": "", "position_code": "",
		"position_name": `Roh-, Hilfs- "und" Betriebsstoffe`, "depth": "2", "is_leaf": "true",
		"grouping_id": "0", "value": "-7250000.5000", "value_raw": "(7.250.000,5)", "unit_factor": "1000",
		"period": "2026-10-31", "is_manual": "false", "source_file": "a,b.xlsx",
		"load_ts": "2026-11-28T20:30:15.123Z", "comp_seq": "",
	}
	for name, w := range want {
		if got := rows[1][col[name]]; got != w {
			t.Errorf("%s = %q, want %q", name, got, w)
		}
	}
	for name, w := range map[string]string{"comp_seq": "2", "comp_sign": "-1", "comp_code": "6", "value": "", "period": "", "load_ts": "0001-01-01T00:00:00.000Z"} {
		if got := rows[2][col[name]]; got != w {
			t.Errorf("component %s = %q, want %q", name, got, w)
		}
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, bytes.ErrTooLarge }

func TestWriteCSVError(t *testing.T) {
	if err := WriteCSV(failWriter{}, []model.Record{{}}); err == nil {
		t.Error("want write error")
	}
}
