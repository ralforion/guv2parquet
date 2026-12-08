package model

import (
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"
)

func TestGrouping(t *testing.T) {
	// PLAN §2.1 table.
	tests := []struct {
		name     string
		depth    int
		rolledUp bool
		flags    [4]int32
		id       int32
	}{
		{"aggregate level 1 (2 Materialaufwand)", 1, true, [4]int32{0, 1, 1, 1}, 7},
		{"aggregate level 2", 2, true, [4]int32{0, 0, 1, 1}, 3},
		{"aggregate level 3", 3, true, [4]int32{0, 0, 0, 1}, 1},
		{"leaf level 4", 4, false, [4]int32{0, 0, 0, 0}, 0},
		{"ragged leaf level 2 (2.2)", 2, false, [4]int32{0, 0, 0, 0}, 0},
		{"leaf level 1 (10. Konzernumlagen)", 1, false, [4]int32{0, 0, 0, 0}, 0},
		{"calc total (EBIT)", 1, true, [4]int32{0, 1, 1, 1}, 7},
		{"grand total", 0, true, [4]int32{1, 1, 1, 1}, 15},
		{"thereof row below a level-2 leaf", 3, false, [4]int32{0, 0, 0, 0}, 0},
	}
	for _, tt := range tests {
		flags, id := Grouping(tt.depth, tt.rolledUp)
		if flags != tt.flags || id != tt.id {
			t.Errorf("%s: Grouping(%d, %v) = %v %d, want %v %d", tt.name, tt.depth, tt.rolledUp, flags, id, tt.flags, tt.id)
		}
		var r Record
		r.SetGrouping(tt.depth, tt.rolledUp)
		if [4]int32{r.GroupingLvl1, r.GroupingLvl2, r.GroupingLvl3, r.GroupingLvl4} != tt.flags || r.GroupingID != tt.id {
			t.Errorf("%s: SetGrouping = %+v", tt.name, r)
		}
	}
}

func TestSetLevels(t *testing.T) {
	var r Record
	r.SetLevels([]string{"2. Material", "2.1 Roh", "davon IC"}, []string{"2", "2.1", ""})
	got := []string{deref(r.Lvl1), deref(r.Lvl2), deref(r.Lvl3), deref(r.Lvl4), deref(r.Lvl1Code), deref(r.Lvl2Code), deref(r.Lvl3Code), deref(r.Lvl4Code)}
	want := []string{"2. Material", "2.1 Roh", "davon IC", "<nil>", "2", "2.1", "<nil>", "<nil>"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("levels = %v, want %v", got, want)
	}
	r.SetLevels(nil, nil) // grand total: everything NULL, also previously set levels
	if r.Lvl1 != nil || r.Lvl1Code != nil || r.Lvl3 != nil {
		t.Errorf("grand total levels not NULL: %+v", r)
	}
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func TestPointerHelpers(t *testing.T) {
	if *Str("") != "" || StrOrNil("") != nil || *StrOrNil("x") != "x" || *I32(-1) != -1 {
		t.Error("pointer helpers")
	}
}

// TestSchema checks the Parquet schema derived from the struct tags: column
// order and names of PLAN §2.2, nullability, DECIMAL(38,2) as
// FIXED_LEN_BYTE_ARRAY(16), DATE, TIMESTAMP(MILLIS, UTC), no unsigned ints.
func TestSchema(t *testing.T) {
	schema := parquet.SchemaOf(Record{})
	want := []string{
		"statement",
		"lvl1", "lvl2", "lvl3", "lvl4", "lvl1_code", "lvl2_code", "lvl3_code", "lvl4_code",
		"position_code", "position_name", "depth", "node_type", "is_leaf",
		"grouping_lvl1", "grouping_lvl2", "grouping_lvl3", "grouping_lvl4", "grouping_id",
		"sort_order", "total_position", "record_type", "calc_formula", "calc_source",
		"comp_seq", "comp_type", "comp_code", "comp_sign",
		"entity_code", "entity_name", "column_type", "entity_groups", "value", "value_raw",
		"unit_factor", "currency", "period", "scenario", "is_formula", "formula", "is_manual",
		"source_file", "source_sheet", "source_cell", "load_ts",
	}
	fields := schema.Fields()
	if len(fields) != len(want) {
		t.Fatalf("%d columns, want %d:\n%s", len(fields), len(want), schema)
	}
	required := map[string]bool{
		"position_name": true, "depth": true, "node_type": true, "is_leaf": true,
		"grouping_lvl1": true, "grouping_lvl2": true, "grouping_lvl3": true, "grouping_lvl4": true, "grouping_id": true,
		"sort_order": true, "record_type": true, "unit_factor": true, "scenario": true,
		"is_formula": true, "is_manual": true, "source_file": true, "source_sheet": true, "load_ts": true,
	}
	for i, f := range fields {
		if f.Name() != want[i] {
			t.Errorf("column %d = %s, want %s", i, f.Name(), want[i])
		}
		if f.Optional() == required[f.Name()] {
			t.Errorf("column %s optional = %v", f.Name(), f.Optional())
		}
		if it, ok := logical(f).(*format.IntType); ok && !it.IsSigned {
			t.Errorf("column %s is unsigned", f.Name())
		}
	}
	byName := map[string]parquet.Field{}
	for _, f := range fields {
		byName[f.Name()] = f
	}
	v := byName["value"].Type()
	if dt, ok := logical(byName["value"]).(*format.DecimalType); !ok || dt.Precision != 38 || dt.Scale != Scale ||
		v.Kind() != parquet.FixedLenByteArray || v.Length() != 16 {
		t.Errorf("value type = %v (len %d), want DECIMAL(38,%d) FIXED_LEN_BYTE_ARRAY(16)", v, v.Length(), Scale)
	}
	if ts, ok := logical(byName["load_ts"]).(*format.TimestampType); !ok {
		t.Errorf("load_ts type = %v, want TIMESTAMP", byName["load_ts"].Type())
	} else if _, millis := ts.Unit.Value.(*format.MilliSeconds); !millis || !ts.IsAdjustedToUTC {
		t.Errorf("load_ts type = %v, want TIMESTAMP(MILLIS, UTC)", byName["load_ts"].Type())
	}
	if _, ok := logical(byName["period"]).(*format.DateType); !ok {
		t.Errorf("period type = %v, want DATE", byName["period"].Type())
	}
	for _, name := range []string{"depth", "grouping_id", "comp_sign", "unit_factor", "period"} {
		if k := byName[name].Type().Kind(); k != parquet.Int32 {
			t.Errorf("%s kind = %v, want INT32", name, k)
		}
	}
}

// logical returns the field's logical type member (nil if none).
func logical(f parquet.Field) format.LogicalTypeValue {
	if lt := f.Type().LogicalType(); lt != nil {
		return lt.Value
	}
	return nil
}

func TestDate(t *testing.T) {
	cet := time.FixedZone("CET", 3600)
	tests := []struct {
		in   time.Time
		days int32
	}{
		{time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), 0},
		{time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC), 20757},
		{time.Date(2026, 10, 31, 0, 30, 0, 0, cet), 20757}, // the calendar date counts, not the UTC instant
		{time.Date(1969, 12, 31, 23, 0, 0, 0, time.UTC), -1},
	}
	for _, tt := range tests {
		d := Date(&tt.in)
		if *d != tt.days || DateFromDays(*d).Format(time.DateOnly) != tt.in.Format(time.DateOnly) {
			t.Errorf("Date(%v) = %d (%s), want %d", tt.in, *d, DateFromDays(*d).Format(time.DateOnly), tt.days)
		}
	}
	if Date(nil) != nil {
		t.Error("Date(nil) must be nil")
	}
}
