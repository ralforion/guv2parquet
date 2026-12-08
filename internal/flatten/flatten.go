package flatten

import (
	"strconv"
	"strings"
	"time"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
	"github.com/ralforion/guv2parquet/internal/model"
)

// Meta holds the per-run metadata columns (PLAN §2.2).
type Meta struct {
	SourceFile  string
	SourceSheet string
	Period      *time.Time // reporting date; nil = NULL
	Scenario    string     // ACT, PLAN, FC
	Currency    string     // "" = NULL
	UnitFactor  int32      // 1, 1000 (TEUR); 0 is treated as 1
	LoadTS      time.Time  // stored in UTC, millisecond precision
	Values      ValueOptions
	Manual      ManualOptions // zero value: detection off; use DefaultManualOptions
}

// CellIssue is a value cell that validation has to report (PLAN §6).
type CellIssue struct {
	Ref    string
	Status ValueStatus // error, missing_cache, overflow or text
	Raw    string
	Node   *hierarchy.Node
	Column layout.ValueColumn
}

// Result is the flattened sheet.
type Result struct {
	Records []model.Record // sheet order: per node its value/thereof rows, then calc_component rows
	Issues  []CellIssue
	Manual  []ManualCell // cells with is_manual = true (PLAN §5)
}

// Flatten turns the tree × value columns into records (PLAN §2): one value
// (or thereof) row per node and value column, plus one calc_component row per
// component of every calc-total definition (§4.5). Values come from the
// node's value row (the footer row for total_position = footer).
func Flatten(sh *excel.Sheet, l *layout.Layout, t *hierarchy.Tree, m Meta) Result {
	if m.UnitFactor == 0 {
		m.UnitFactor = 1
	}
	m.LoadTS = m.LoadTS.UTC().Truncate(time.Millisecond)
	var res Result
	cells := make([]excel.Cell, len(l.ValueCols))
	for _, n := range t.Nodes {
		base := nodeRecord(n, m)
		row := n.ValueRow()
		for i, vc := range l.ValueCols {
			if row != 0 {
				cells[i] = sh.Cell(row, vc.Col)
			}
		}
		for i, vc := range l.ValueCols {
			r := base
			r.EntityCode, r.EntityName, r.ColumnType = model.Str(vc.EntityCode), model.StrOrNil(vc.EntityName), model.Str(string(vc.Type))
			r.EntityGroups = model.StrOrNil(strings.Join(vc.Groups, ";"))
			if n.TotalPosition == hierarchy.TotalComputed {
				if sum, ok := childSum(sh, n, vc.Col, m.Values); ok {
					if sum.InRange() {
						r.Value = sum.Ptr16()
					} else { // NULL and a validation error, never a wrapped number
						res.Issues = append(res.Issues, CellIssue{Ref: excel.ColumnName(vc.Col) + strconv.Itoa(n.Row), Status: StatusOverflow,
							Raw: "computed sum of the children " + sum.String(), Node: n, Column: vc})
					}
				}
			}
			if row != 0 {
				c := cells[i]
				cv := ParseCell(c, m.Values)
				r.Value, r.ValueRaw = ptr16(signed(cv.Value, n.Sign)), cv.Raw // value_raw keeps the sheet's text
				r.IsFormula, r.Formula = c.IsFormula(), model.StrOrNil(c.Formula)
				r.SourceCell = model.Str(c.Ref)
				if issue(cv.Status) {
					res.Issues = append(res.Issues, CellIssue{Ref: c.Ref, Status: cv.Status, Raw: c.Value, Node: n, Column: vc})
				}
				if reasons := manualReasons(m.Manual, l.ValueCols, cells, i); len(reasons) > 0 {
					r.IsManual = true
					res.Manual = append(res.Manual, ManualCell{Ref: c.Ref, Reasons: reasons, Comment: c.Comment, Node: n, Column: vc})
				}
			}
			res.Records = append(res.Records, r)
		}
		if n.Calc != nil {
			for _, comp := range n.Calc.Components {
				r := base
				r.RecordType = model.RecordCalcComponent
				r.CompSeq, r.CompType = model.I32(int32(comp.Seq)), model.Str(string(comp.Type))
				r.CompCode, r.CompSign = model.Str(comp.Code), model.I32(int32(comp.Sign))
				res.Records = append(res.Records, r)
			}
		}
	}
	return res
}

// nodeRecord fills the columns shared by all records of node n.
func nodeRecord(n *hierarchy.Node, m Meta) model.Record {
	var labels, codes []string
	for _, p := range n.Path() {
		labels, codes = append(labels, p.Label), append(codes, p.Code)
	}
	r := model.Record{
		Statement:    model.StrOrNil(n.Statement),
		PositionCode: model.StrOrNil(n.Code),
		PositionName: n.Name,
		Depth:        int32(n.Depth),
		NodeType:     string(n.Type),
		IsLeaf:       n.Type == hierarchy.Leaf || n.Attached(),
		SortOrder:    int32(sortRow(n)),
		RecordType:   model.RecordValue,
		UnitFactor:   m.UnitFactor,
		Currency:     model.StrOrNil(m.Currency),
		Period:       model.Date(m.Period),
		Scenario:     m.Scenario,
		SourceFile:   m.SourceFile,
		SourceSheet:  m.SourceSheet,
		LoadTS:       m.LoadTS,
	}
	if r.PositionName == "" {
		r.PositionName = n.Label // virtual parent: code only
	}
	r.SetLevels(labels, codes)
	rolledUp := n.Type == hierarchy.Aggregate || n.Type == hierarchy.CalcTotal || n.Type == hierarchy.GrandTotal
	r.SetGrouping(n.Depth, rolledUp)
	switch n.Type {
	case hierarchy.Thereof:
		r.RecordType = model.RecordThereof
	case hierarchy.Ratio: // a percentage as displayed: no unit to scale
		r.RecordType, r.UnitFactor = model.RecordRatio, 1
	}
	if n.TotalPosition != "" {
		r.TotalPosition = model.Str(string(n.TotalPosition))
	}
	if n.Calc != nil {
		r.CalcFormula, r.CalcSource = model.StrOrNil(n.Calc.Formula()), model.Str(string(n.Calc.Source)) // no components: NULL
	}
	return r
}

func sortRow(n *hierarchy.Node) int {
	if n.SortRow != 0 {
		return n.SortRow
	}
	return n.Row
}

// childSum is Σ of the children's values in column col, for aggregates with
// total_position = computed (computed children recursively); ok is false
// when no child has a value.
func childSum(sh *excel.Sheet, n *hierarchy.Node, col int, o ValueOptions) (model.Decimal, bool) {
	var sum model.Decimal
	any := false
	for _, ch := range n.Children {
		var v model.Decimal
		ok := false
		switch row := ch.ValueRow(); {
		case ch.TotalPosition == hierarchy.TotalComputed:
			v, ok = childSum(sh, ch, col, o)
		case row != 0:
			if cv := ParseCell(sh.Cell(row, col), o); cv.Value != nil {
				v, ok = *signed(cv.Value, ch.Sign), true // Σ of output values
			}
		}
		if ok {
			sum, any = sum.Add(v), true
		}
	}
	return sum, any
}

func issue(s ValueStatus) bool {
	switch s {
	case StatusError, StatusMissingCache, StatusOverflow, StatusText:
		return true
	}
	return false
}

// signed applies a node's output sign (hierarchy.signs).
func signed(d *model.Decimal, sign int) *model.Decimal {
	if d == nil || sign >= 0 {
		return d
	}
	neg := d.Neg()
	return &neg
}

func ptr16(d *model.Decimal) *[16]byte {
	if d == nil {
		return nil
	}
	return d.Ptr16()
}
