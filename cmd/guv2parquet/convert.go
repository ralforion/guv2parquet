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

	"github.com/ralforion/guv2parquet/internal/config"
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
// stderr and writes the report CSV if requested. The config supplies the
// layout, hierarchy, value, manual-detection, validation and meta options;
// source is the records' source_file (the file name, or the batch name).
func analyze(log *slog.Logger, in, source, sheet, report string, cfg *config.Config, meta flatten.Meta) (*analysis, error) {
	p, err := loadAndParse(in, sheet, cfg)
	if err != nil {
		return nil, err
	}
	vopts, err := cfg.ValidateOptions()
	if err != nil {
		return nil, err
	}
	meta.SourceFile, meta.SourceSheet = source, p.sheet.Name
	meta.Values, meta.Manual = cfg.ValueOptions(), cfg.ManualOptions()
	meta.UnitFactor, meta.Currency = cfg.Meta.UnitFactor, cfg.Meta.Currency
	res := flatten.Flatten(p.sheet, p.layout, p.tree, meta)
	rep := validate.Validate(validate.Input{Layout: p.layout, Tree: p.tree, Records: res.Records, Issues: res.Issues}, vopts)
	logFindings(log, rep)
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
	if !scenarioRe.MatchString(o.scenario) {
		return fmt.Errorf("convert: invalid --scenario %q (letters, digits, _ and - only, e.g. ACT, PLAN, FC)", o.scenario)
	}
	cfg, err := loadConfig(o.config)
	if err != nil {
		return err
	}
	// --period / --scenario win over meta.period / meta.scenario of the config
	period := cfg.Period()
	if o.period != "" {
		p, err := time.Parse(time.DateOnly, o.period)
		if err != nil {
			return fmt.Errorf("convert: invalid --period %q: want YYYY-MM-DD", o.period)
		}
		period = &p
	}
	scenario := o.scenario
	if !cmd.Flags().Changed("scenario") && cfg.Meta.Scenario != "" {
		scenario = cfg.Meta.Scenario
	}
	meta := flatten.Meta{Period: period, Scenario: scenario, LoadTS: now()} // one load_ts for the whole run
	files, batch, err := expandInputs(o.in)
	if err != nil {
		return fmt.Errorf("convert: %w", err)
	}
	if batch {
		return runConvertBatch(cmd, o, cfg, files, meta)
	}
	if o.merge {
		return fmt.Errorf("convert: --merge needs several inputs (a glob for --in)")
	}
	out := o.out
	if isDir(out) { // an existing directory: <dir>/<input name>.parquet
		out = outName(out, filepath.Base(o.in), ".parquet")
	}
	if err := checkPaths([]namedPath{{"--in", o.in}, {"--config", o.config}},
		[]namedPath{{"--out", out}, {"--csv", o.csv}, {"--report", o.report}}); err != nil {
		return fmt.Errorf("convert: %w", err)
	}
	log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
	a, err := analyze(log, o.in, filepath.Base(o.in), o.sheet, o.report, cfg, meta)
	if err != nil {
		return err
	}
	// Inconsistent sums are warnings and never stop the conversion; with
	// --strict, errors do: then no output file is written (PLAN §6).
	if o.strict && a.report.Errors() > 0 {
		printValidationSummary(cmd, a.report, o.report)
		return fmt.Errorf("convert: %w; %s not written", strictError(a.report), out)
	}
	if err := writeOutputs(out, o.csv, a.result.Records); err != nil {
		return fmt.Errorf("convert: %w", err)
	}
	printWritten(cmd, out, o.csv, a.result.Records, filepath.Base(o.in), a.sheet.Name)
	printManualSummary(cmd, a.result.Manual)
	printValidationSummary(cmd, a.report, o.report)
	return nil
}

// writeOutputs writes the Parquet file and, if requested, the CSV.
func writeOutputs(out, csv string, recs []model.Record) error {
	if err := writer.WriteParquetFile(out, recs); err != nil {
		return err
	}
	if csv != "" {
		if err := writer.WriteCSVFile(csv, recs); err != nil {
			return fmt.Errorf("--csv: %w", err)
		}
	}
	return nil
}

func printWritten(cmd *cobra.Command, out, csv string, recs []model.Record, file, sheet string) {
	count := map[string]int{}
	for _, r := range recs {
		count[r.RecordType]++
	}
	from := file
	if sheet != "" {
		from += ", sheet " + sheet
	}
	ratio := ""
	if count[model.RecordRatio] > 0 {
		ratio = fmt.Sprintf(", %d ratio", count[model.RecordRatio])
	}
	fmt.Fprintf(cmd.OutOrStdout(), "wrote %s: %d records (%d value, %d calc_component, %d thereof%s) from %s\n",
		out, len(recs), count[model.RecordValue], count[model.RecordCalcComponent], count[model.RecordThereof], ratio, from)
	if csv != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (CSV)\n", csv)
	}
}

// runValidate runs the pipeline and the checks without writing output; --in
// may be a glob (one report per input in the --report directory).
func runValidate(cmd *cobra.Command, o *validateOptions) error {
	cfg, err := loadConfig(o.config)
	if err != nil {
		return err
	}
	scenario := "ACT"
	if cfg.Meta.Scenario != "" {
		scenario = cfg.Meta.Scenario
	}
	files, batch, err := expandInputs(o.in)
	if err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	if batch && o.report != "" && strings.EqualFold(filepath.Ext(o.report), ".csv") {
		return fmt.Errorf("validate: --report must be a directory when --in matches several files")
	}
	names := []string{filepath.Base(o.in)}
	if batch {
		names = batchNames(files)
	}
	reports := make([]string, len(files))
	reads, writes := []namedPath{{"--config", o.config}}, []namedPath{}
	for i, in := range files {
		reports[i] = o.report
		if batch && o.report != "" {
			reports[i] = outName(o.report, names[i], ".report.csv")
		}
		reads, writes = append(reads, namedPath{"--in", in}), append(writes, namedPath{"--report", reports[i]})
	}
	if err := checkPaths(reads, writes); err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	var failed []string
	for i, in := range files {
		log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
		report := reports[i]
		if batch {
			log = log.With("file", names[i])
		}
		a, err := analyze(log, in, names[i], o.sheet, report, cfg, flatten.Meta{Period: cfg.Period(), Scenario: scenario, LoadTS: now()})
		if err != nil {
			if !batch {
				return err
			}
			log.Error(err.Error())
			failed = append(failed, names[i])
			continue
		}
		fmt.Fprintf(cmd.OutOrStdout(), "validated %s, sheet %s: %d positions × %d value columns\n",
			names[i], a.sheet.Name, len(a.tree.Nodes), len(a.layout.ValueCols))
		printManualSummary(cmd, a.result.Manual)
		printValidationSummary(cmd, a.report, report)
		if o.strict && a.report.Errors() > 0 {
			if !batch {
				return fmt.Errorf("validate: %w", strictError(a.report))
			}
			failed = append(failed, names[i])
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("validate: %d of %d files failed: %s", len(failed), len(files), strings.Join(failed, ", "))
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
