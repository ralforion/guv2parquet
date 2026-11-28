package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"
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

// errStrict is returned with --strict when validation found errors.
var errStrict = errors.New("validation failed (--strict)")

// analysis is a parsed, flattened and validated sheet.
type analysis struct {
	*parsed
	result flatten.Result
	report *validate.Report
}

// analyze runs the whole pipeline except writing, logs every finding on
// stderr and writes the report CSV if requested.
func analyze(cmd *cobra.Command, in, sheet, report string, meta flatten.Meta) (*analysis, error) {
	p, err := loadAndParse(in, sheet)
	if err != nil {
		return nil, err
	}
	meta.SourceFile, meta.SourceSheet = filepath.Base(in), p.sheet.Name
	res := flatten.Flatten(p.sheet, p.layout, p.tree, meta)
	rep := validate.Validate(validate.Input{Layout: p.layout, Tree: p.tree, Records: res.Records, Issues: res.Issues}, validate.DefaultOptions())
	logFindings(slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil)), rep)
	if report != "" {
		if err := writer.WriteFileAtomic(report, func(w io.Writer) error { return validate.WriteReportCSV(w, rep) }); err != nil {
			return nil, fmt.Errorf("--report: %w", err)
		}
	}
	return &analysis{parsed: p, result: res, report: rep}, nil
}

func printManualSummary(cmd *cobra.Command, cells []flatten.ManualCell) {
	if len(cells) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "manual corrections: none detected")
		return
	}
	refs := make([]string, 0, len(cells))
	for _, c := range cells {
		refs = append(refs, c.Ref+" ("+strings.Join(c.Reasons, "+")+")")
	}
	fmt.Fprintf(cmd.OutOrStdout(), "manual corrections: %d cells with is_manual = true: %s\n", len(cells), refList(refs))
}

func printValidationSummary(cmd *cobra.Command, rep *validate.Report, report string) {
	fmt.Fprintf(cmd.OutOrStdout(), "validation: %d errors, %d warnings (rollup %d, column_total %d, calc_total %d)\n",
		rep.Errors(), rep.Warnings(), rep.Count("", validate.CheckRollup), rep.Count("", validate.CheckColumnTotal), rep.Count("", validate.CheckCalcTotal))
	if report != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (validation report, %d findings)\n", report, len(rep.Findings))
	}
}

func strictError(rep *validate.Report) error {
	return fmt.Errorf("%w: %d errors", errStrict, rep.Errors())
}

func runConvert(cmd *cobra.Command, o *convertOptions) error {
	switch {
	case o.config != "":
		return fmt.Errorf("convert --config: %w", errNotImplemented)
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
	a, err := analyze(cmd, o.in, o.sheet, o.report, flatten.Meta{
		Period: period, Scenario: o.scenario, LoadTS: now(), Values: flatten.DefaultValueOptions(), Manual: flatten.DefaultManualOptions(),
	})
	if err != nil {
		return err
	}
	// Inconsistent sums are warnings and never stop the conversion; with
	// --strict, errors do: then no output file is written (PLAN §6).
	if o.strict && a.report.Errors() > 0 {
		printValidationSummary(cmd, a.report, o.report)
		return fmt.Errorf("convert: %w; %s not written", strictError(a.report), o.out)
	}
	if err := writer.WriteParquetFile(o.out, a.result.Records); err != nil {
		return fmt.Errorf("convert: %w", err)
	}
	if o.csv != "" {
		if err := writer.WriteCSVFile(o.csv, a.result.Records); err != nil {
			return fmt.Errorf("convert --csv: %w", err)
		}
	}
	count := map[string]int{}
	for _, r := range a.result.Records {
		count[r.RecordType]++
	}
	fmt.Fprintf(cmd.OutOrStdout(), "wrote %s: %d records (%d value, %d calc_component, %d thereof) from %s, sheet %s\n",
		o.out, len(a.result.Records), count[model.RecordValue], count[model.RecordCalcComponent], count[model.RecordThereof],
		filepath.Base(o.in), a.sheet.Name)
	if o.csv != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (CSV)\n", o.csv)
	}
	printManualSummary(cmd, a.result.Manual)
	printValidationSummary(cmd, a.report, o.report)
	return nil
}

// runValidate runs the pipeline and the checks without writing output.
func runValidate(cmd *cobra.Command, o *validateOptions) error {
	if o.config != "" {
		return fmt.Errorf("validate --config: %w", errNotImplemented)
	}
	a, err := analyze(cmd, o.in, o.sheet, o.report, flatten.Meta{Scenario: "ACT", LoadTS: now(), Values: flatten.DefaultValueOptions(), Manual: flatten.DefaultManualOptions()})
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "validated %s, sheet %s: %d positions × %d value columns\n",
		filepath.Base(o.in), a.sheet.Name, len(a.tree.Nodes), len(a.layout.ValueCols))
	printManualSummary(cmd, a.result.Manual)
	printValidationSummary(cmd, a.report, o.report)
	if o.strict && a.report.Errors() > 0 {
		return fmt.Errorf("validate: %w", strictError(a.report))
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
