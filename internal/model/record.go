package model

import "time"

// record_type values (PLAN §2.2, §4.5, §9.9).
const (
	RecordValue         = "value"          // fact row: position × value column
	RecordCalcComponent = "calc_component" // one component of a calc-total definition
	RecordThereof       = "thereof"        // "davon" row × value column
	RecordRatio         = "ratio"          // percentage row ("in %") × value column: no amount, never summed
)

// node_type values (PLAN §2.2).
const (
	NodeLeaf       = "leaf"
	NodeAggregate  = "aggregate"
	NodeCalcTotal  = "calc_total"
	NodeGrandTotal = "grand_total"
	NodeThereof    = "thereof"
	NodeRatio      = "ratio"
)

// Record is one row of the flat output (PLAN §2.2), in column order. Pointer
// fields are nullable; every column is flat (no nested types), there are no
// unsigned ints, the timestamp is in milliseconds (Dremio-friendly), and
// value is DECIMAL(38,2) as FIXED_LEN_BYTE_ARRAY(16) (use Decimal.Ptr16).
type Record struct {
	Statement *string `parquet:"statement,optional"` // block of the sheet (config statements: Bilanz, GuV, …); NULL without statements

	Lvl1 *string `parquet:"lvl1,optional"`
	Lvl2 *string `parquet:"lvl2,optional"`
	Lvl3 *string `parquet:"lvl3,optional"`
	Lvl4 *string `parquet:"lvl4,optional"`

	Lvl1Code *string `parquet:"lvl1_code,optional"`
	Lvl2Code *string `parquet:"lvl2_code,optional"`
	Lvl3Code *string `parquet:"lvl3_code,optional"`
	Lvl4Code *string `parquet:"lvl4_code,optional"`

	PositionCode *string `parquet:"position_code,optional"`
	PositionName string  `parquet:"position_name"`
	Depth        int32   `parquet:"depth"`
	NodeType     string  `parquet:"node_type"`
	IsLeaf       bool    `parquet:"is_leaf"`

	GroupingLvl1 int32 `parquet:"grouping_lvl1"`
	GroupingLvl2 int32 `parquet:"grouping_lvl2"`
	GroupingLvl3 int32 `parquet:"grouping_lvl3"`
	GroupingLvl4 int32 `parquet:"grouping_lvl4"`
	GroupingID   int32 `parquet:"grouping_id"`

	SortOrder     int32   `parquet:"sort_order"`
	TotalPosition *string `parquet:"total_position,optional"`
	RecordType    string  `parquet:"record_type"`
	CalcFormula   *string `parquet:"calc_formula,optional"`
	CalcSource    *string `parquet:"calc_source,optional"`
	CompSeq       *int32  `parquet:"comp_seq,optional"`
	CompType      *string `parquet:"comp_type,optional"`
	CompCode      *string `parquet:"comp_code,optional"`
	CompSign      *int32  `parquet:"comp_sign,optional"`

	EntityCode *string `parquet:"entity_code,optional"` // NULL on calc_component rows
	EntityName *string `parquet:"entity_name,optional"`
	ColumnType *string `parquet:"column_type,optional"` // NULL on calc_component rows
	// EntityGroups lists the groups (header.group_rows, e.g. subgroups of a
	// consolidation) the column's entity belongs to, ";"-separated in row
	// order; NULL for none.
	EntityGroups *string `parquet:"entity_groups,optional"`

	Value    *[16]byte `parquet:"value,decimal(2:38),optional"` // scale = model.Scale (TestSchema)
	ValueRaw *string   `parquet:"value_raw,optional"`

	UnitFactor int32   `parquet:"unit_factor"`
	Currency   *string `parquet:"currency,optional"`
	Period     *int32  `parquet:"period,date,optional"` // days since 1970-01-01 (see Date); parquet-go v0.32.1 mis-encodes time.Time dates
	Scenario   string  `parquet:"scenario"`

	IsFormula bool    `parquet:"is_formula"`
	Formula   *string `parquet:"formula,optional"`
	IsManual  bool    `parquet:"is_manual"`

	SourceFile  string    `parquet:"source_file"`
	SourceSheet string    `parquet:"source_sheet"`
	SourceCell  *string   `parquet:"source_cell,optional"`
	LoadTS      time.Time `parquet:"load_ts,timestamp(millisecond)"`
}

// Grouping returns grouping_lvl1..4 and grouping_id (SQL GROUPING /
// GROUPING_ID semantics, PLAN §2.1) for a node at depth 0..4. rolledUp is
// true for aggregates, calc totals and the grand total: their levels below
// depth are NULL because they are rolled up (flag 1). For leaves — also
// ragged leaves at level 2/3 — and thereof rows it is false: all flags 0.
func Grouping(depth int, rolledUp bool) (flags [4]int32, id int32) {
	for lvl := 1; lvl <= 4; lvl++ {
		if rolledUp && lvl > depth {
			flags[lvl-1] = 1
		}
	}
	id = flags[0]*8 + flags[1]*4 + flags[2]*2 + flags[3]
	return flags, id
}

// SetLevels fills lvl1..lvl4 and lvl1_code..lvl4_code from the path labels
// and codes (level 1 first); levels beyond the path stay NULL, as do empty
// codes (unnumbered calc totals, thereof rows).
func (r *Record) SetLevels(labels, codes []string) {
	lvls := [4]**string{&r.Lvl1, &r.Lvl2, &r.Lvl3, &r.Lvl4}
	lcodes := [4]**string{&r.Lvl1Code, &r.Lvl2Code, &r.Lvl3Code, &r.Lvl4Code}
	for i := range 4 {
		*lvls[i], *lcodes[i] = nil, nil
		if i < len(labels) {
			*lvls[i] = Str(labels[i])
		}
		if i < len(codes) && codes[i] != "" {
			*lcodes[i] = Str(codes[i])
		}
	}
}

// SetGrouping sets the grouping flags and id for a node at depth.
func (r *Record) SetGrouping(depth int, rolledUp bool) {
	flags, id := Grouping(depth, rolledUp)
	r.GroupingLvl1, r.GroupingLvl2, r.GroupingLvl3, r.GroupingLvl4 = flags[0], flags[1], flags[2], flags[3]
	r.GroupingID = id
}

// Date returns d's calendar date (in d's location) as days since 1970-01-01,
// the Parquet DATE encoding; nil for nil.
func Date(d *time.Time) *int32 {
	if d == nil {
		return nil
	}
	y, m, day := d.Date()
	days := int32(time.Date(y, m, day, 0, 0, 0, 0, time.UTC).Unix() / 86400)
	return &days
}

// DateFromDays is the inverse of Date (midnight UTC).
func DateFromDays(days int32) time.Time {
	return time.Unix(int64(days)*86400, 0).UTC()
}

// Str returns a pointer to s.
func Str(s string) *string { return &s }

// StrOrNil returns nil for "", else a pointer to s.
func StrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// I32 returns a pointer to v.
func I32(v int32) *int32 { return &v }
