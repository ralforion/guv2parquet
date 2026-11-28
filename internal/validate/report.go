package validate

import (
	"encoding/csv"
	"fmt"
	"io"
)

// ReportHeader is the column list of the report CSV.
var ReportHeader = []string{"severity", "check", "cell", "position", "entity", "expected", "actual", "message"}

// WriteReportCSV writes the findings (errors first) as CSV (--report, PLAN §6).
func WriteReportCSV(w io.Writer, rep *Report) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(ReportHeader); err != nil {
		return fmt.Errorf("write report header: %w", err)
	}
	for _, f := range rep.Sorted() {
		if err := cw.Write([]string{string(f.Severity), f.Check, f.Cell, f.Position, f.Entity, f.Expected, f.Actual, f.Message}); err != nil {
			return fmt.Errorf("write report: %w", err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}
