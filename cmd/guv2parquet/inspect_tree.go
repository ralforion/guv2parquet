package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/ralforion/guv2parquet/internal/hierarchy"
)

// printHierarchy writes the parsed tree (first maxRows nodes, 0 = all), the
// decision for every unnumbered row (PLAN §4.3 step 7), the calc-total
// definitions with their source (§4.5) and the hierarchy warnings.
func printHierarchy(out io.Writer, t *hierarchy.Tree, maxRows int) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	p := func(format string, args ...any) { fmt.Fprintf(tw, format, args...) }

	if maxRows == 0 || maxRows >= len(t.Nodes) {
		p("\nHierarchy (%d positions):\n", len(t.Nodes))
	} else {
		p("\nHierarchy (first %d of %d positions):\n", maxRows, len(t.Nodes))
	}
	p("  ROW\tLVL\tCODE\tLABEL\tTYPE\tTOTAL\tFORMULA\n")
	for i, n := range t.Nodes {
		if maxRows > 0 && i >= maxRows {
			break
		}
		row := fmt.Sprint(n.Row)
		typ := string(n.Type)
		if n.Virtual {
			row, typ = "-", typ+" (virtual)"
		}
		total := string(n.TotalPosition)
		switch {
		case n.TotalPosition == hierarchy.TotalFooter:
			total += " " + n.FooterRef
		case n.FooterRow != 0:
			total += " (footer " + n.FooterRef + ")"
		}
		indent := strings.Repeat("  ", max(n.Depth-1, 0))
		p("  %s\t%d\t%s\t%s%s\t%s\t%s\t%s\n", row, n.Depth, n.Code, indent, n.Label, typ, total, n.FormulaClass)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	p("\nUnnumbered rows (%d):\n", len(t.Decisions))
	if len(t.Decisions) > 0 {
		p("  CELL\tLABEL\tDECISION\tSIGNALS\n")
	}
	for _, d := range t.Decisions {
		decision := d.Outcome
		if d.Target != "" {
			decision += " of " + d.Target
		}
		p("  %s\t%s\t%s\t%s\n", d.Ref, d.Label, decision, strings.Join(d.Signals, ", "))
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	var calcs []*hierarchy.Node
	for _, n := range t.Nodes {
		if n.Type == hierarchy.CalcTotal {
			calcs = append(calcs, n)
		}
	}
	p("\nCalc-total definitions (%d calc totals, %d components):\n", len(calcs), t.ComponentCount())
	if len(calcs) > 0 {
		p("  ROW\tCALC TOTAL\tSOURCE\tDEFINITION\n")
	}
	for _, n := range calcs {
		source, def := "-", "(none)"
		if n.Calc != nil {
			source, def = string(n.Calc.Source), n.Calc.Formula()
		}
		p("  %d\t%s\t%s\t%s\n", n.Row, n.Label, source, def)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	if len(t.Warnings) > 0 {
		p("\nHierarchy warnings (%d):\n", len(t.Warnings))
		for _, w := range t.Warnings {
			p("  %s\n", w)
		}
	}
	return tw.Flush()
}
