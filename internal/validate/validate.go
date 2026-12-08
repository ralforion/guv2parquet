package validate

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/ralforion/guv2parquet/internal/flatten"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
	"github.com/ralforion/guv2parquet/internal/model"
)

// Severity of a finding.
type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

// Check names (report column "check").
const (
	CheckUniqueKey     = "unique_key"
	CheckGrouping      = "grouping"
	CheckHierarchy     = "hierarchy" // parent gaps, footers, calc definitions … (tree warnings)
	CheckCalcTotal     = "calc_total"
	CheckCalcInRollup  = "calc_in_rollup"
	CheckRollup        = "rollup"
	CheckCellValue     = "cell_value"
	CheckEntityHeader  = "entity_header"
	CheckRowCount      = "row_count"
	CheckCalcComponent = "calc_component"
	CheckNetZero       = "net_zero"
	CheckColumnTotal   = "column_total" // consolidated / sum column ≈ Σ of the other columns
)

// Finding is one row of the validation report.
type Finding struct {
	Severity Severity
	Check    string
	Cell     string // source cell, if any
	Position string // lvl label of the position, if any
	Entity   string // entity_code, if any
	Expected string // e.g. Σ children; "" if not applicable
	Actual   string // e.g. sheet value
	Message  string
}

func (f Finding) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s [%s]", f.Severity, f.Check)
	for _, p := range []string{f.Cell, f.Position, f.Entity} {
		if p != "" {
			b.WriteString(" " + p)
		}
	}
	b.WriteString(": " + f.Message)
	return b.String()
}

// Report is the result of Validate.
type Report struct {
	Findings []Finding
}

// Count returns the number of findings of a severity ("" = all) and check ("" = all).
func (r *Report) Count(sev Severity, check string) int {
	n := 0
	for _, f := range r.Findings {
		if (sev == "" || f.Severity == sev) && (check == "" || f.Check == check) {
			n++
		}
	}
	return n
}

// Errors and Warnings count findings by severity.
func (r *Report) Errors() int   { return r.Count(Error, "") }
func (r *Report) Warnings() int { return r.Count(Warning, "") }

// DefaultNetZeroPattern matches allocation positions that should net to 0 in
// the group (PLAN §2.3 #8: "Konzernumlagen").
const DefaultNetZeroPattern = `(?i)umlage|allocation`

// Options control validation.
type Options struct {
	Tolerance model.Decimal  // absolute, in displayed units (0.5 × unit)
	NetZero   *regexp.Regexp // positions that must net to 0 in the group; nil = off
}

// DefaultOptions: tolerance 0.5, net-zero check for allocations.
func DefaultOptions() Options {
	return Options{Tolerance: model.MustParseDecimal("0.5"), NetZero: regexp.MustCompile(DefaultNetZeroPattern)}
}

// Input is everything validation looks at.
type Input struct {
	Layout  *layout.Layout
	Tree    *hierarchy.Tree
	Records []model.Record
	Issues  []flatten.CellIssue
}

// Validate runs all checks of PLAN §6 on the flattened records. Values are
// compared exactly (DECIMAL) with opts.Tolerance; thereof rows never take
// part in rollup or calc-total checks.
func Validate(in Input, opts Options) *Report {
	v := &validator{in: in, opts: opts, rep: &Report{}}
	v.index()
	v.entityHeaders()
	v.uniqueKeys()
	v.grouping()
	v.rowCounts()
	v.treeWarnings()
	v.cellValues()
	v.calcInRollup()
	v.rollups()
	v.columnTotals()
	v.calcComponents()
	v.netZero()
	return v.rep
}

type validator struct {
	in   Input
	opts Options
	rep  *Report
	// value records by path key + entity
	values map[string]*model.Record
}

func (v *validator) add(f Finding) { v.rep.Findings = append(v.rep.Findings, f) }

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// pathKey identifies a position by its statement and four level labels.
func pathKey(statement, l1, l2, l3, l4 *string) string {
	return strings.Join([]string{str(statement), str(l1), str(l2), str(l3), str(l4)}, "\x1f")
}

func recKey(r *model.Record) string { return pathKey(r.Statement, r.Lvl1, r.Lvl2, r.Lvl3, r.Lvl4) }

func nodeKey(n *hierarchy.Node) string {
	var lv [4]*string
	for i, p := range n.Path() {
		lv[i] = model.Str(p.Label)
	}
	return pathKey(model.StrOrNil(n.Statement), lv[0], lv[1], lv[2], lv[3])
}

// level1Key is the key of the level-1 position labelled l1 in a statement.
func level1Key(statement *string, l1 string) string {
	return pathKey(statement, model.Str(l1), nil, nil, nil)
}

// inStatement prefixes a position label with its statement ("GuV / 5 Gesamtleistung").
func inStatement(statement, label string) string {
	if statement == "" {
		return label
	}
	return statement + " / " + label
}

func nodeLabel(n *hierarchy.Node) string { return inStatement(n.Statement, n.Label) }

func (v *validator) index() {
	v.values = map[string]*model.Record{}
	for i := range v.in.Records {
		r := &v.in.Records[i]
		if r.RecordType == model.RecordValue {
			v.values[recKey(r)+"\x1e"+str(r.EntityCode)] = r
		}
	}
}

func label(r *model.Record) string {
	for _, l := range []*string{r.Lvl4, r.Lvl3, r.Lvl2, r.Lvl1} {
		if l != nil {
			return inStatement(str(r.Statement), *l)
		}
	}
	return inStatement(str(r.Statement), r.PositionName)
}

func (v *validator) entityHeaders() {
	for _, w := range v.in.Layout.Warnings {
		v.add(Finding{Severity: Warning, Check: CheckEntityHeader, Cell: w.Cell, Entity: w.Entity, Expected: w.Expected, Actual: w.Actual, Message: w.Message})
	}
	seen := map[string]string{}
	for _, vc := range v.in.Layout.ValueCols {
		switch prev, dup := seen[vc.EntityCode]; {
		case strings.TrimSpace(vc.EntityCode) == "":
			v.add(Finding{Severity: Error, Check: CheckEntityHeader, Cell: fmt.Sprintf("%s%d", vc.Letter, v.in.Layout.HeaderRow),
				Message: fmt.Sprintf("value column %s has no header", vc.Letter)})
		case dup:
			v.add(Finding{Severity: Error, Check: CheckEntityHeader, Cell: fmt.Sprintf("%s%d", vc.Letter, v.in.Layout.HeaderRow), Entity: vc.EntityCode,
				Message: fmt.Sprintf("entity code %q in column %s already used in column %s", vc.EntityCode, vc.Letter, prev)})
		default:
			seen[vc.EntityCode] = vc.Letter
		}
	}
}

func (v *validator) uniqueKeys() {
	seen := map[string]bool{}
	for i := range v.in.Records {
		r := &v.in.Records[i]
		var key string
		switch r.RecordType {
		case model.RecordCalcComponent:
			seq := "NULL"
			if r.CompSeq != nil {
				seq = fmt.Sprint(*r.CompSeq)
			}
			key = r.RecordType + "\x1e" + str(r.Statement) + "\x1e" + str(r.Lvl1) + "\x1e" + seq
		default:
			key = r.RecordType + "\x1e" + str(r.EntityCode) + "\x1e" + recKey(r)
		}
		if seen[key] {
			v.add(Finding{Severity: Error, Check: CheckUniqueKey, Cell: str(r.SourceCell), Position: label(r), Entity: str(r.EntityCode),
				Message: fmt.Sprintf("duplicate key of a %s record", r.RecordType)})
		}
		seen[key] = true
	}
}

func (v *validator) grouping() {
	for i := range v.in.Records {
		r := &v.in.Records[i]
		flags := [4]int32{r.GroupingLvl1, r.GroupingLvl2, r.GroupingLvl3, r.GroupingLvl4}
		lvls := [4]*string{r.Lvl1, r.Lvl2, r.Lvl3, r.Lvl4}
		var problems []string
		for n := range 4 {
			if flags[n] != 0 && flags[n] != 1 {
				problems = append(problems, fmt.Sprintf("grouping_lvl%d = %d", n+1, flags[n]))
			}
			if n > 0 && flags[n-1] == 1 && flags[n] != 1 {
				problems = append(problems, fmt.Sprintf("flags not monotonic at level %d", n+1))
			}
			if flags[n] == 1 && lvls[n] != nil {
				problems = append(problems, fmt.Sprintf("grouping_lvl%d = 1 but lvl%d is set", n+1, n+1))
			}
		}
		if id := flags[0]*8 + flags[1]*4 + flags[2]*2 + flags[3]; id != r.GroupingID {
			problems = append(problems, fmt.Sprintf("grouping_id %d is not the bitmask %d", r.GroupingID, id))
		}
		if (r.GroupingID == 0) != r.IsLeaf {
			problems = append(problems, fmt.Sprintf("grouping_id %d but is_leaf %v", r.GroupingID, r.IsLeaf))
		}
		if len(problems) > 0 {
			v.add(Finding{Severity: Error, Check: CheckGrouping, Cell: str(r.SourceCell), Position: label(r), Entity: str(r.EntityCode),
				Message: strings.Join(problems, "; ")})
		}
	}
}

func (v *validator) rowCounts() {
	nodes, thereofs, ratios := 0, 0, 0
	for _, n := range v.in.Tree.Nodes {
		switch n.Type {
		case hierarchy.Thereof:
			thereofs++
		case hierarchy.Ratio:
			ratios++
		default:
			nodes++
		}
	}
	cols := len(v.in.Layout.ValueCols)
	count := map[string]int{}
	for _, r := range v.in.Records {
		count[r.RecordType]++
	}
	for _, c := range []struct {
		typ       string
		want      int
		explained string
	}{
		{model.RecordValue, nodes * cols, fmt.Sprintf("%d positions × %d value columns", nodes, cols)},
		{model.RecordThereof, thereofs * cols, fmt.Sprintf("%d thereof rows × %d value columns", thereofs, cols)},
		{model.RecordRatio, ratios * cols, fmt.Sprintf("%d ratio rows × %d value columns", ratios, cols)},
		{model.RecordCalcComponent, v.in.Tree.ComponentCount(), "Σ components of all calc totals"},
	} {
		if count[c.typ] != c.want {
			v.add(Finding{Severity: Error, Check: CheckRowCount, Expected: fmt.Sprint(c.want), Actual: fmt.Sprint(count[c.typ]),
				Message: fmt.Sprintf("%d %s records, expected %d (%s)", count[c.typ], c.typ, c.want, c.explained)})
		}
	}
	if known := count[model.RecordValue] + count[model.RecordThereof] + count[model.RecordRatio] + count[model.RecordCalcComponent]; known != len(v.in.Records) {
		v.add(Finding{Severity: Error, Check: CheckRowCount, Message: fmt.Sprintf("%d records with an unknown record_type", len(v.in.Records)-known)})
	}
}

func (v *validator) treeWarnings() {
	for _, w := range v.in.Tree.Warnings {
		v.add(Finding{Severity: Warning, Check: CheckHierarchy, Cell: w.Ref, Message: w.Message})
	}
}

func (v *validator) cellValues() {
	for _, is := range v.in.Issues {
		f := Finding{Check: CheckCellValue, Cell: is.Ref, Position: is.Node.Label, Entity: is.Column.EntityCode, Actual: is.Raw}
		switch is.Status {
		case flatten.StatusError:
			f.Severity, f.Message = Error, fmt.Sprintf("Excel error value %s", is.Raw)
		case flatten.StatusOverflow:
			f.Severity, f.Message = Error, fmt.Sprintf("%s exceeds DECIMAL(38,4)", is.Raw)
		case flatten.StatusMissingCache:
			f.Severity, f.Message = Warning, "formula without cached value (open and save the file in Excel); value NULL"
		default:
			f.Severity, f.Message = Warning, fmt.Sprintf("text %q is not a number; value NULL", is.Raw)
		}
		v.add(f)
	}
}

// calcInRollup: calc totals are level-1 nodes without parent and children,
// and no aggregate counts one as a child (PLAN §4.5).
func (v *validator) calcInRollup() {
	for _, n := range v.in.Tree.Nodes {
		if n.Type == hierarchy.CalcTotal && (n.Depth != 1 || n.Parent != nil || len(n.Children) > 0) {
			v.add(Finding{Severity: Error, Check: CheckCalcInRollup, Cell: n.Ref, Position: nodeLabel(n),
				Message: "calc total is part of the hierarchy (it must be a level-1 node without parent or children)"})
		}
		for _, ch := range n.Children {
			if ch.Type == hierarchy.CalcTotal {
				v.add(Finding{Severity: Error, Check: CheckCalcInRollup, Cell: ch.Ref, Position: nodeLabel(ch),
					Message: fmt.Sprintf("calc total is a child of %s and would be rolled up", n.Label)})
			}
		}
	}
}

func (v *validator) value(key, entity string) (model.Decimal, bool) {
	r, ok := v.values[key+"\x1e"+entity]
	if !ok || r.Value == nil {
		return model.Decimal{}, false
	}
	return model.DecimalFromBytes16(*r.Value), true
}

func (v *validator) entities() []layout.ValueColumn { return v.in.Layout.ValueCols }

// rollups: aggregate ≈ Σ children per entity (thereof rows are no children).
// Aggregates without a value (NULL) are skipped; their missing values are a
// hierarchy warning already.
func (v *validator) rollups() {
	for _, n := range v.in.Tree.Nodes {
		if n.Type != hierarchy.Aggregate {
			continue
		}
		key := nodeKey(n)
		for _, vc := range v.entities() {
			got, ok := v.value(key, vc.EntityCode)
			if !ok {
				continue
			}
			sum, any := model.Decimal{}, false
			for _, ch := range n.Children {
				if x, ok := v.value(nodeKey(ch), vc.EntityCode); ok {
					sum, any = sum.Add(x), true
				}
			}
			if !any {
				continue
			}
			if got.Sub(sum).Abs().Cmp(v.opts.Tolerance) > 0 {
				r := v.values[key+"\x1e"+vc.EntityCode]
				v.add(Finding{Severity: Warning, Check: CheckRollup, Cell: str(r.SourceCell), Position: nodeLabel(n), Entity: vc.EntityCode,
					Expected: sum.String(), Actual: got.String(),
					Message: fmt.Sprintf("aggregate %s ≠ Σ children %s (difference %s) — manual correction?", got, sum, got.Sub(sum))})
			}
		}
	}
}

// columnTotals is the horizontal sum check: per position, a consolidated
// column ≈ Σ entity + elimination columns and a sum column ≈ Σ entity
// columns. Like rollups it only warns — inconsistent sheets still convert.
// flatten writes each position's records in value-column order, so records
// map to columns by position (robust against duplicate entity codes).
func (v *validator) columnTotals() {
	cols := v.entities()
	groups := map[string][]*model.Record{}
	var order []string
	for i := range v.in.Records {
		r := &v.in.Records[i]
		if r.RecordType == model.RecordCalcComponent || r.RecordType == model.RecordRatio { // percentages do not add up
			continue
		}
		key := r.RecordType + "\x1e" + recKey(r)
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], r)
	}
	for _, key := range order {
		recs := groups[key]
		if len(recs) != len(cols) {
			continue // row count error reported elsewhere
		}
		for ti, total := range cols {
			var parts []layout.ColumnType
			switch total.Type {
			case layout.Consolidated:
				parts = []layout.ColumnType{layout.Entity, layout.Elimination}
			case layout.Sum:
				parts = []layout.ColumnType{layout.Entity}
			default:
				continue
			}
			if recs[ti].Value == nil {
				continue
			}
			got := model.DecimalFromBytes16(*recs[ti].Value)
			sum, any := model.Decimal{}, false
			for ci, vc := range cols {
				if recs[ci].Value != nil && slicesContains(parts, vc.Type) {
					sum, any = sum.Add(model.DecimalFromBytes16(*recs[ci].Value)), true
				}
			}
			if !any || got.Sub(sum).Abs().Cmp(v.opts.Tolerance) <= 0 {
				continue
			}
			v.add(Finding{Severity: Warning, Check: CheckColumnTotal, Cell: str(recs[ti].SourceCell), Position: label(recs[ti]), Entity: total.EntityCode,
				Expected: sum.String(), Actual: got.String(),
				Message: fmt.Sprintf("%s column %s ≠ Σ of the %s columns %s (difference %s)", total.Type, got, joinTypes(parts), sum, got.Sub(sum))})
		}
	}
}

func slicesContains(list []layout.ColumnType, t layout.ColumnType) bool {
	for _, x := range list {
		if x == t {
			return true
		}
	}
	return false
}

func joinTypes(ts []layout.ColumnType) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = string(t)
	}
	return strings.Join(parts, " + ")
}

// calcComponents checks the calc_component rows: every component references
// an existing level-1 section or calc total, the definitions have no cycles,
// and the recomputed value matches the sheet per entity (PLAN §6, §8 query).
func (v *validator) calcComponents() {
	type comp struct {
		typ, code string
		sign      int32
	}
	// keys: statement + "\x1e" + label; definitions resolve within their statement
	type total struct{ statement, label string }
	key := func(st, l string) string { return st + "\x1e" + l }
	defs := map[string][]comp{}
	var order []total
	for i := range v.in.Records {
		r := &v.in.Records[i]
		if r.RecordType != model.RecordCalcComponent {
			continue
		}
		t := total{str(r.Statement), str(r.Lvl1)}
		if _, ok := defs[key(t.statement, t.label)]; !ok {
			order = append(order, t)
		}
		c := comp{typ: str(r.CompType), code: str(r.CompCode)}
		if r.CompSign != nil {
			c.sign = *r.CompSign
		}
		defs[key(t.statement, t.label)] = append(defs[key(t.statement, t.label)], c)
	}
	// level-1 rows by lvl1_code (sections) and lvl1 (calc totals)
	sections, calcs := map[string]string{}, map[string]bool{}
	for _, n := range v.in.Tree.Nodes {
		if n.Depth != 1 {
			continue
		}
		switch {
		case n.Type == hierarchy.CalcTotal:
			calcs[key(n.Statement, n.Label)] = true
		case !n.Attached() && n.Code != "":
			sections[key(n.Statement, n.Code)] = n.Label
		}
	}
	valid := map[string]bool{}
	for _, t := range order {
		ok := true
		for _, c := range defs[key(t.statement, t.label)] {
			bad := ""
			switch {
			case c.sign != 1 && c.sign != -1:
				bad = fmt.Sprintf("sign %d (must be +1 or -1)", c.sign)
			case c.typ == string(hierarchy.CompSection) && sections[key(t.statement, c.code)] == "":
				bad = fmt.Sprintf("unknown level-1 section %q", c.code)
			case c.typ == string(hierarchy.CompCalcTotal) && !calcs[key(t.statement, c.code)]:
				bad = fmt.Sprintf("unknown calc total %q", c.code)
			case c.typ != string(hierarchy.CompSection) && c.typ != string(hierarchy.CompCalcTotal):
				bad = fmt.Sprintf("unknown comp_type %q", c.typ)
			}
			if bad != "" {
				ok = false
				v.add(Finding{Severity: Error, Check: CheckCalcComponent, Position: inStatement(t.statement, t.label), Message: "component " + bad})
			}
		}
		valid[key(t.statement, t.label)] = ok
	}
	// cycles among calc totals
	state := map[string]int{} // 0 new, 1 visiting, 2 done
	var visit func(string, string, []string) bool
	visit = func(st, t string, path []string) bool {
		switch state[key(st, t)] {
		case 1:
			v.add(Finding{Severity: Error, Check: CheckCalcComponent, Position: inStatement(st, t),
				Message: "calc-total definitions form a cycle: " + strings.Join(append(path, t), " → ")})
			return false
		case 2:
			return true
		}
		state[key(st, t)] = 1
		ok := true
		for _, c := range defs[key(st, t)] {
			if c.typ == string(hierarchy.CompCalcTotal) && !visit(st, c.code, append(path, t)) {
				ok = false
				break
			}
		}
		state[key(st, t)] = 2
		return ok
	}
	for _, t := range order {
		if state[key(t.statement, t.label)] == 0 && !visit(t.statement, t.label, nil) {
			valid[key(t.statement, t.label)] = false
		}
	}
	// recompute per entity
	for _, t := range order {
		if !valid[key(t.statement, t.label)] {
			continue
		}
		st := model.StrOrNil(t.statement)
		tkey := level1Key(st, t.label)
		for _, vc := range v.entities() {
			got, ok := v.value(tkey, vc.EntityCode)
			if !ok {
				continue
			}
			sum := model.Decimal{}
			for _, c := range defs[key(t.statement, t.label)] {
				target := c.code
				if c.typ == string(hierarchy.CompSection) {
					target = sections[key(t.statement, c.code)]
				}
				x, _ := v.value(level1Key(st, target), vc.EntityCode)
				if c.sign < 0 {
					x = x.Neg()
				}
				sum = sum.Add(x)
			}
			if got.Sub(sum).Abs().Cmp(v.opts.Tolerance) > 0 {
				r := v.values[tkey+"\x1e"+vc.EntityCode]
				v.add(Finding{Severity: Warning, Check: CheckCalcTotal, Cell: str(r.SourceCell), Position: inStatement(t.statement, t.label), Entity: vc.EntityCode,
					Expected: sum.String(), Actual: got.String(),
					Message: fmt.Sprintf("calc total %s ≠ recomputed %s from its definition (difference %s)", got, sum, got.Sub(sum))})
			}
		}
	}
}

// netZero: positions like "Konzernumlagen" must net to 0 in the group — the
// consolidated column, or else Σ of entity and elimination columns.
func (v *validator) netZero() {
	if v.opts.NetZero == nil {
		return
	}
	var consolidated []layout.ValueColumn
	for _, vc := range v.entities() {
		if vc.Type == layout.Consolidated {
			consolidated = append(consolidated, vc)
		}
	}
	for _, n := range v.in.Tree.Nodes {
		if (n.Type != hierarchy.Leaf && n.Type != hierarchy.Aggregate) || !v.opts.NetZero.MatchString(n.Name) {
			continue
		}
		key := nodeKey(n)
		var total model.Decimal
		where := ""
		if len(consolidated) > 0 {
			x, ok := v.value(key, consolidated[0].EntityCode)
			if !ok {
				continue
			}
			total, where = x, consolidated[0].EntityCode
		} else {
			for _, vc := range v.entities() {
				if vc.Type == layout.Entity || vc.Type == layout.Elimination {
					x, _ := v.value(key, vc.EntityCode)
					total = total.Add(x)
				}
			}
			where = "Σ entities + elimination"
		}
		if total.Abs().Cmp(v.opts.Tolerance) > 0 {
			cell := ""
			if r, ok := v.values[key+"\x1e"+where]; ok {
				cell = str(r.SourceCell)
			}
			v.add(Finding{Severity: Warning, Check: CheckNetZero, Cell: cell, Position: nodeLabel(n), Entity: where,
				Expected: model.DecimalFromInt(0).String(), Actual: total.String(),
				Message: fmt.Sprintf("allocations should net to 0 in the group, but %s = %s", where, total)})
		}
	}
}

// Sorted returns the findings ordered errors first, then by check and cell,
// for stable reports.
func (r *Report) Sorted() []Finding {
	out := append([]Finding(nil), r.Findings...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity == Error
		}
		return false
	})
	return out
}
