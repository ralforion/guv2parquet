package validate

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
)

func TestWriteReportCSV(t *testing.T) {
	rep := &Report{Findings: []Finding{
		{Severity: Warning, Check: CheckRollup, Cell: "D2", Position: "1 Umsatz", Entity: "C200", Expected: "50.0000", Actual: "55.0000", Message: `aggregate ≠ Σ, "quoted", comma`},
		{Severity: Error, Check: CheckCellValue, Cell: "C6", Message: "Excel error value #REF!"},
	}}
	var buf bytes.Buffer
	if err := WriteReportCSV(&buf, rep); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		ReportHeader,
		{"error", "cell_value", "C6", "", "", "", "", "Excel error value #REF!"},
		{"warning", "rollup", "D2", "1 Umsatz", "C200", "50.0000", "55.0000", `aggregate ≠ Σ, "quoted", comma`},
	}
	for i := range want {
		if strings.Join(rows[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("row %d = %v, want %v", i, rows[i], want[i])
		}
	}
	var empty bytes.Buffer
	if err := WriteReportCSV(&empty, &Report{}); err != nil || strings.TrimSpace(empty.String()) != strings.Join(ReportHeader, ",") {
		t.Errorf("empty report = %q, %v", empty.String(), err)
	}
}
