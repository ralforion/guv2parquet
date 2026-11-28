package main

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"time"

	"github.com/spf13/cobra"

	"github.com/ralforion/guv2parquet/internal/flatten"
	"github.com/ralforion/guv2parquet/internal/model"
	"github.com/ralforion/guv2parquet/internal/validate"
	"github.com/ralforion/guv2parquet/internal/writer"
)

// now is the load timestamp source; tests replace it.
var now = time.Now

var scenarioRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func runConvert(cmd *cobra.Command, o *convertOptions) error {
	switch {
	case o.config != "":
		return fmt.Errorf("convert --config: %w", errNotImplemented)
	case o.report != "":
		return fmt.Errorf("convert --report: %w", errNotImplemented)
	case o.strict:
		return fmt.Errorf("convert --strict: %w", errNotImplemented)
	case !scenarioRe.MatchString(o.scenario):
		return fmt.Errorf("convert: invalid --scenario %q (letters, digits, _ and - only, e.g. ACT, PLAN, FC)", o.scenario)
	}
	var period *time.Time
	if o.period != "" {
		p, err := time.Parse(time.DateOnly, o.period)
		if err != nil {
			return fmt.Errorf("convert: invalid --period %q: want YYYY-MM-DD", o.period)
		}
		period = &p
	}
	p, err := loadAndParse(o.in, o.sheet)
	if err != nil {
		return err
	}
	res := flatten.Flatten(p.sheet, p.layout, p.tree, flatten.Meta{
		SourceFile:  filepath.Base(o.in),
		SourceSheet: p.sheet.Name,
		Period:      period,
		Scenario:    o.scenario,
		LoadTS:      now(),
		Values:      flatten.DefaultValueOptions(),
	})

	// Validation only logs: inconsistent sheets (rollups, calc totals, column
	// totals that don't add up) are still converted.
	rep := validate.Validate(validate.Input{Layout: p.layout, Tree: p.tree, Records: res.Records, Issues: res.Issues}, validate.DefaultOptions())
	logFindings(slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil)), rep)

	if err := writer.WriteParquetFile(o.out, res.Records); err != nil {
		return fmt.Errorf("convert: %w", err)
	}
	if o.csv != "" {
		if err := writer.WriteCSVFile(o.csv, res.Records); err != nil {
			return fmt.Errorf("convert --csv: %w", err)
		}
	}
	count := map[string]int{}
	for _, r := range res.Records {
		count[r.RecordType]++
	}
	fmt.Fprintf(cmd.OutOrStdout(), "wrote %s: %d records (%d value, %d calc_component, %d thereof) from %s, sheet %s\n",
		o.out, len(res.Records), count[model.RecordValue], count[model.RecordCalcComponent], count[model.RecordThereof],
		filepath.Base(o.in), p.sheet.Name)
	fmt.Fprintf(cmd.OutOrStdout(), "validation: %d errors, %d warnings (rollup %d, column_total %d, calc_total %d)\n",
		rep.Errors(), rep.Warnings(), rep.Count("", validate.CheckRollup), rep.Count("", validate.CheckColumnTotal), rep.Count("", validate.CheckCalcTotal))
	if o.csv != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (CSV)\n", o.csv)
	}
	return nil
}

// logFindings writes every finding as one structured log line (errors first).
func logFindings(log *slog.Logger, rep *validate.Report) {
	for _, f := range rep.Sorted() {
		attrs := []any{"check", f.Check}
		for _, kv := range [][2]string{{"cell", f.Cell}, {"position", f.Position}, {"entity", f.Entity}, {"expected", f.Expected}, {"actual", f.Actual}} {
			if kv[1] != "" {
				attrs = append(attrs, kv[0], kv[1])
			}
		}
		if f.Severity == validate.Error {
			log.Error(f.Message, attrs...)
		} else {
			log.Warn(f.Message, attrs...)
		}
	}
}
