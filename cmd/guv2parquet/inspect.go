package main

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ralforion/guv2parquet/internal/config"
	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/layout"
	"github.com/ralforion/guv2parquet/internal/writer"
)

// maxListedIssues caps the cell refs listed per warning line.
const maxListedIssues = 10

func runInspect(cmd *cobra.Command, o *inspectOptions) error {
	if o.rows < 0 {
		return fmt.Errorf("inspect: --rows must be >= 0, got %d", o.rows)
	}
	// --write-config never replaces the workbook or the config it was
	// derived from (the config's comments would be lost): write a new file
	if err := checkPaths([]namedPath{{"--in", o.in}, {"--config", o.config}}, []namedPath{{"--write-config", o.writeConfig}}); err != nil {
		return fmt.Errorf("inspect: %w", err)
	}
	cfg, err := loadConfig(o.config)
	if err != nil {
		return err
	}
	p, err := loadLayout(o.in, o.sheet, cfg)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := printInspect(&buf, o.in, p.sheets, p.sheet, p.layout, o.rows, cfg.Data.SkipHidden); err != nil {
		return err
	}
	treeErr := p.buildTree()
	if treeErr == nil {
		if specs, err := cfg.StatementSpecs(); err == nil && len(specs) > 0 {
			if err := printStatements(&buf, specs, p.layout, p.tree); err != nil {
				return err
			}
		}
		if err := printHierarchy(&buf, p.tree, o.rows); err != nil {
			return err
		}
	}
	// the layout is printed even when the hierarchy fails: it helps fix the sheet
	if _, err := io.WriteString(cmd.OutOrStdout(), trimTrailingSpace(buf.String())); err != nil {
		return err
	}
	if treeErr != nil {
		return treeErr
	}
	if o.writeConfig != "" {
		frozen := config.FromDetected(cfg, p.sheets, p.sheet, p.layout, p.tree)
		data, err := frozen.Marshal(fmt.Sprintf("guv2parquet layout config, written by `inspect --write-config` from %s (sheet %s).\n"+
			"Review and adjust; with --config it overrides auto-detection and acts as a contract:\n"+
			"a new export with different column headers fails instead of being read differently.", filepath.Base(o.in), p.sheet.Name))
		if err != nil {
			return err
		}
		if _, err := config.Parse(data); err != nil { // never write a config that would be refused
			return fmt.Errorf("inspect --write-config: the detected config does not pass its own check: %w", err)
		}
		if err := writer.WriteFileAtomic(o.writeConfig, func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
			return fmt.Errorf("inspect --write-config: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "\nwrote %s\n", o.writeConfig)
	}
	return nil
}

// trimTrailingSpace removes the padding tabwriter leaves after empty last cells.
func trimTrailingSpace(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return strings.Join(lines, "\n")
}

// printInspect writes the detected layout and the first maxRows labelled data
// rows (0 = all) in a human-readable form.
func printInspect(out io.Writer, path string, sheets []string, sh *excel.Sheet, l *layout.Layout, maxRows int, skipHidden bool) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	p := func(format string, args ...any) { fmt.Fprintf(tw, format, args...) }

	listed := make([]string, len(sheets))
	for i, s := range sheets {
		listed[i] = s
		if s == sh.Name {
			listed[i] += " (selected)"
		}
	}
	p("File:\t%s\n", path)
	p("Sheets:\t%s\n", strings.Join(listed, ", "))
	p("Used range:\t%d rows x %d columns\n", sh.MaxRow, sh.MaxCol)
	p("Header row:\t%d\n", l.HeaderRow)
	if l.LabelMode == layout.Split {
		p("Labels:\tsplit, code column %s, text column %s\n", colName(l.CodeCol), colName(l.TextCol))
	} else {
		p("Labels:\tcombined, column %s\n", colName(l.CodeCol))
	}
	p("Data rows:\t%d-%d (%d rows, ended by %s)\n", l.FirstDataRow, l.LastDataRow, l.LastDataRow-l.FirstDataRow+1, l.EndedBy)
	if h := hiddenSummary(sh, l, skipHidden); h != "" {
		p("Hidden:\t%s\n", h)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	groups := false
	for _, vc := range l.ValueCols {
		groups = groups || len(vc.Groups) > 0
	}
	p("\nValue columns (%d):\n", len(l.ValueCols))
	if groups {
		p("  COL\tTYPE\tENTITY_CODE\tENTITY_NAME\tHEADER\tGROUPS\n")
	} else {
		p("  COL\tTYPE\tENTITY_CODE\tENTITY_NAME\tHEADER\n")
	}
	for _, vc := range l.ValueCols {
		if groups {
			p("  %s\t%s\t%s\t%s\t%s\t%s\n", vc.Letter, vc.Type, vc.EntityCode, vc.EntityName, vc.Header, strings.Join(vc.Groups, ";"))
		} else {
			p("  %s\t%s\t%s\t%s\t%s\n", vc.Letter, vc.Type, vc.EntityCode, vc.EntityName, vc.Header)
		}
	}
	if l.EndCol > 0 {
		p("  (ends at column %s: columns.end_at)\n", colName(l.EndCol))
	}
	if len(l.EmptyCols) > 0 {
		empty := make([]string, len(l.EmptyCols))
		for i, c := range l.EmptyCols {
			empty[i] = colName(c)
		}
		p("  (empty spacer columns left out: %s)\n", strings.Join(empty, ", "))
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	formulaCol := firstEntityCol(l)
	if maxRows == 0 {
		p("\nData rows (all):\n")
	} else {
		p("\nData rows (first %d):\n", maxRows)
	}
	head := []string{"ROW"}
	if l.LabelMode == layout.Split {
		head = append(head, "CODE", "TEXT")
	} else {
		head = append(head, "LABEL")
	}
	for _, vc := range l.ValueCols {
		head = append(head, vc.Letter)
	}
	if formulaCol != nil {
		head = append(head, "FORMULA ("+formulaCol.Letter+")")
	}
	p("  %s\n", strings.Join(head, "\t"))
	printed := 0
	for row := l.FirstDataRow; row <= l.LastDataRow && (maxRows == 0 || printed < maxRows); row++ {
		code, text := sh.Cell(row, l.CodeCol).Value, sh.Cell(row, l.TextCol).Value
		if strings.TrimSpace(code) == "" && strings.TrimSpace(text) == "" {
			continue
		}
		cells := []string{fmt.Sprint(row)}
		if l.LabelMode == layout.Split {
			cells = append(cells, code, text)
		} else {
			cells = append(cells, code)
		}
		for _, vc := range l.ValueCols {
			cells = append(cells, cellText(sh.Cell(row, vc.Col)))
		}
		if formulaCol != nil {
			cells = append(cells, sh.Cell(row, formulaCol.Col).Formula)
		}
		p("  %s\n", strings.Join(cells, "\t"))
		printed++
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	missing, errs := cellIssues(sh, l)
	if len(missing) > 0 || len(errs) > 0 || len(l.Warnings) > 0 {
		p("\nWarnings:\n")
		for _, w := range l.Warnings {
			p("  %s: %s\n", w.Cell, w.Message)
		}
		if len(missing) > 0 {
			p("  formula cells without cached value (save the file in Excel): %d (%s)\n", len(missing), refList(missing))
		}
		if len(errs) > 0 {
			p("  cells with Excel error values: %d (%s)\n", len(errs), refList(errs))
		}
	}
	return tw.Flush()
}

// hiddenSummary lists hidden data rows and value-area columns (PLAN §4.4).
func hiddenSummary(sh *excel.Sheet, l *layout.Layout, skip bool) string {
	var rows, cols []string
	for r := l.FirstDataRow; r <= l.LastDataRow; r++ {
		if sh.RowHidden(r) {
			rows = append(rows, fmt.Sprint(r))
		}
	}
	for c := max(l.CodeCol, l.TextCol) + 1; c <= sh.MaxCol; c++ {
		if sh.ColHidden(c) {
			cols = append(cols, colName(c))
		}
	}
	if len(rows) == 0 && len(cols) == 0 {
		return ""
	}
	var parts []string
	if len(rows) > 0 {
		parts = append(parts, "rows "+refList(rows))
	}
	if len(cols) > 0 {
		parts = append(parts, "columns "+refList(cols))
	}
	mode := "included (data.skip_hidden: true leaves them out)"
	if skip {
		mode = "skipped (data.skip_hidden)"
	}
	return strings.Join(parts, "; ") + " — " + mode
}

func firstEntityCol(l *layout.Layout) *layout.ValueColumn {
	for i := range l.ValueCols {
		if l.ValueCols[i].Type == layout.Entity {
			return &l.ValueCols[i]
		}
	}
	return nil
}

// cellText is the raw cached value; formula cells without cache show "?".
func cellText(c excel.Cell) string {
	if c.MissingCache() {
		return "?"
	}
	return c.Value
}

// cellIssues lists value cells in data rows with a missing cache or an error value.
func cellIssues(sh *excel.Sheet, l *layout.Layout) (missing, errs []string) {
	for row := l.FirstDataRow; row <= l.LastDataRow; row++ {
		for _, vc := range l.ValueCols {
			switch c := sh.Cell(row, vc.Col); {
			case c.MissingCache():
				missing = append(missing, c.Ref)
			case c.Kind == excel.KindError:
				errs = append(errs, c.Ref)
			}
		}
	}
	return missing, errs
}

func refList(refs []string) string {
	if len(refs) <= maxListedIssues {
		return strings.Join(refs, ", ")
	}
	return strings.Join(refs[:maxListedIssues], ", ") + fmt.Sprintf(", ... %d more", len(refs)-maxListedIssues)
}

func colName(col int) string { return excel.ColumnName(col) }
