package writer

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"

	"github.com/ralforion/guv2parquet/internal/model"
)

func sampleRecords() []model.Record {
	period := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	ts := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	leaf := model.Record{PositionName: "Inland", Depth: 2, NodeType: model.NodeLeaf, IsLeaf: true, SortOrder: 3,
		RecordType: model.RecordValue, EntityCode: model.Str("C100"), ColumnType: model.Str("entity"),
		Value: model.MustParseDecimal("-1234.5678").Ptr16(), UnitFactor: 1, Period: model.Date(&period), Scenario: "ACT",
		SourceFile: "x.xlsx", SourceSheet: "GuV", SourceCell: model.Str("C3"), LoadTS: ts}
	leaf.SetLevels([]string{"1 Umsatz", "1.1 Inland"}, []string{"1", "1.1"})
	agg := leaf
	agg.PositionName, agg.Depth, agg.NodeType, agg.IsLeaf, agg.Value = "Umsatz", 1, model.NodeAggregate, false, nil
	agg.SetLevels([]string{"1 Umsatz"}, []string{"1"})
	agg.SetGrouping(1, true)
	comp := model.Record{PositionName: "EBIT", RecordType: model.RecordCalcComponent, CompSeq: model.I32(1),
		CompSign: model.I32(-1), Scenario: "ACT", SourceFile: "x.xlsx", SourceSheet: "GuV", LoadTS: ts}
	return []model.Record{agg, leaf, comp}
}

func openParquet(t *testing.T, data []byte) *parquet.File {
	t.Helper()
	f, err := parquet.OpenFile(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestWriteParquetFormat(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteParquet(&buf, sampleRecords()); err != nil {
		t.Fatal(err)
	}
	f := openParquet(t, buf.Bytes())
	md := f.Metadata()
	if f.NumRows() != 3 || len(md.RowGroups) != 1 {
		t.Fatalf("rows %d, row groups %d; want 3, 1", f.NumRows(), len(md.RowGroups))
	}
	if !strings.HasPrefix(md.CreatedBy, CreatedBy) {
		t.Errorf("created_by = %q", md.CreatedBy)
	}
	cols := md.RowGroups[0].Columns
	if len(cols) != 45 {
		t.Fatalf("%d column chunks, want 45", len(cols))
	}
	for i, c := range cols {
		if c.MetaData.Codec != format.Snappy {
			t.Errorf("column %d codec = %v, want SNAPPY", i, c.MetaData.Codec)
		}
	}
	for _, field := range f.Schema().Fields() {
		if !field.Leaf() || field.Repeated() {
			t.Errorf("column %s is nested or repeated; the schema must be flat", field.Name())
		}
		lt := field.Type().LogicalType()
		if lt == nil {
			continue
		}
		switch v := lt.Value.(type) {
		case *format.IntType:
			if !v.IsSigned {
				t.Errorf("column %s is unsigned", field.Name())
			}
		case *format.DecimalType:
			if field.Name() != "value" || v.Precision != 38 || v.Scale != model.Scale || field.Type().Kind() != parquet.FixedLenByteArray || field.Type().Length() != 16 {
				t.Errorf("decimal column %s = %v", field.Name(), field.Type())
			}
		case *format.TimestampType:
			if _, ms := v.Unit.Value.(*format.MilliSeconds); !ms || !v.IsAdjustedToUTC || field.Name() != "load_ts" {
				t.Errorf("timestamp column %s = %v, want MILLIS UTC", field.Name(), field.Type())
			}
		}
	}
}

func TestWriteParquetEmpty(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteParquet(&buf, nil); err != nil {
		t.Fatal(err)
	}
	if f := openParquet(t, buf.Bytes()); f.NumRows() != 0 || len(f.Schema().Fields()) != 45 {
		t.Errorf("empty file: rows %d, columns %d", f.NumRows(), len(f.Schema().Fields()))
	}
}

func TestWriteParquetFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out", "nested", "guv.parquet")
	if err := WriteParquetFile(path, sampleRecords()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if f := openParquet(t, data); f.NumRows() != 3 {
		t.Errorf("rows = %d", f.NumRows())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("output dir holds %v, want only guv.parquet (no temp files)", entries)
	}
	// overwrite in place
	if err := WriteParquetFile(path, sampleRecords()[:1]); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if f := openParquet(t, data); f.NumRows() != 1 {
		t.Errorf("rows after overwrite = %d", f.NumRows())
	}
}

func TestWriteParquetFileErrors(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteParquetFile(filepath.Join(blocker, "guv.parquet"), sampleRecords()); err == nil {
		t.Error("want error when the output directory is a file")
	}
	target := filepath.Join(dir, "isdir")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteParquetFile(target, sampleRecords()); err == nil {
		t.Error("want error when the output path is a directory")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temporary file left behind: %s", e.Name())
		}
	}
}

type brokenWriter struct{ n int }

func (b *brokenWriter) Write(p []byte) (int, error) {
	if b.n += len(p); b.n > 64 {
		return 0, errors.New("disk full")
	}
	return len(p), nil
}

func TestWriteParquetWriterError(t *testing.T) {
	if err := WriteParquet(&brokenWriter{}, sampleRecords()); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("err = %v, want disk full", err)
	}
}
