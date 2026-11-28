package flatten

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ralforion/guv2parquet/internal/writer"
)

var update = flag.Bool("update", false, "rewrite golden files")

const goldenCSV = "../../testdata/golden/GuV_Beispiel.csv"

// TestGoldenCSV runs excel → layout → hierarchy → flatten on the reference
// workbook and compares the CSV with testdata/golden/GuV_Beispiel.csv
// (refresh: go test ./internal/flatten -update, or UPDATE_GOLDEN=1 go test ./...).
func TestGoldenCSV(t *testing.T) {
	period := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	res := flattenFile(t, refWorkbook, Meta{
		SourceFile: "GuV_Beispiel.xlsx", Period: &period, Scenario: "ACT", Currency: "EUR", UnitFactor: 1,
		LoadTS: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC), Values: DefaultValueOptions(), Manual: DefaultManualOptions(),
	})
	var buf bytes.Buffer
	if err := writer.WriteCSV(&buf, res.Records); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(buf.String(), "\n"); lines != 177 {
		t.Errorf("csv has %d lines, want header + 162 value + 14 calc_component = 177", lines)
	}
	if *update || os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll(filepath.Dir(goldenCSV), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(goldenCSV, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(goldenCSV)
	if err != nil {
		t.Fatalf("read golden (UPDATE_GOLDEN=1 to create): %v", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		gotLines, wantLines := strings.Split(buf.String(), "\n"), strings.Split(string(want), "\n")
		for i := range min(len(gotLines), len(wantLines)) {
			if gotLines[i] != wantLines[i] {
				t.Fatalf("golden mismatch at line %d (UPDATE_GOLDEN=1 to accept):\ngot:  %s\nwant: %s", i+1, gotLines[i], wantLines[i])
			}
		}
		t.Fatalf("golden mismatch: %d lines, want %d", len(gotLines), len(wantLines))
	}
}
