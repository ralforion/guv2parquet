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

	log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
	for _, w := range p.tree.Warnings {
		log.Warn(w.Message, "cell", w.Ref)
	}
	for _, is := range res.Issues {
		log.Warn("value cell not usable as a number", "cell", is.Ref, "status", is.Status, "raw", is.Raw, "position", is.Node.Label)
	}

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
	fmt.Fprintf(cmd.OutOrStdout(), "wrote %s: %d records (%d value, %d calc_component, %d thereof) from %s, sheet %s; %d warnings\n",
		o.out, len(res.Records), count[model.RecordValue], count[model.RecordCalcComponent], count[model.RecordThereof],
		filepath.Base(o.in), p.sheet.Name, len(p.tree.Warnings)+len(res.Issues))
	if o.csv != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (CSV)\n", o.csv)
	}
	return nil
}
