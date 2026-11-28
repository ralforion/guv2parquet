package writer

import (
	"bytes"
	"reflect"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/flatten"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
	"github.com/ralforion/guv2parquet/internal/model"
)

func referenceRecords(t *testing.T) []model.Record {
	t.Helper()
	sh, err := excel.Load("../../testdata/GuV_Beispiel.xlsx", "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := layout.Detect(sh)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := hierarchy.Build(sh, l, hierarchy.DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	period := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	return flatten.Flatten(sh, l, tree, flatten.Meta{
		SourceFile: "GuV_Beispiel.xlsx", SourceSheet: sh.Name, Period: &period, Scenario: "ACT", Currency: "EUR",
		LoadTS: time.Date(2026, 11, 28, 21, 30, 15, 123000000, time.UTC), Values: flatten.DefaultValueOptions(),
	}).Records
}

// normalize makes times comparable with reflect.DeepEqual (location pointers).
func normalize(r model.Record) model.Record {
	r.LoadTS = r.LoadTS.UTC()
	return r
}

// TestRoundTrip writes the reference records to Parquet, reads them back with
// parquet-go and compares every field, plus the CSV rendering byte for byte.
func TestRoundTrip(t *testing.T) {
	want := append(referenceRecords(t), sampleRecords()...)
	var buf bytes.Buffer
	if err := WriteParquet(&buf, want); err != nil {
		t.Fatal(err)
	}
	got, err := parquet.Read[model.Record](bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("read %d records, wrote %d", len(got), len(want))
	}
	for i := range want {
		if g, w := normalize(got[i]), normalize(want[i]); !reflect.DeepEqual(g, w) {
			t.Fatalf("record %d differs after round trip:\ngot  %+v\nwant %+v", i, g, w)
		}
	}
	var a, b bytes.Buffer
	if err := WriteCSV(&a, want); err != nil {
		t.Fatal(err)
	}
	if err := WriteCSV(&b, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("CSV rendering differs after round trip")
	}
	// spot checks on decoded values; period must be stored as DATE days 20757
	// (parquet-go v0.32.1 writes time.Time dates as -361037824, see model.Date)
	var neg, ebitda bool
	for _, r := range got {
		if r.Period != nil && *r.Period != 20757 {
			t.Fatalf("period stored as %d days, want 20757 (2026-10-31)", *r.Period)
		}
		if r.Value != nil && model.DecimalFromBytes16(*r.Value).String() == "-1234.5678" {
			neg = true
		}
		if r.Lvl1 != nil && *r.Lvl1 == "7. EBITDA" && r.EntityCode != nil && *r.EntityCode == "Gesamt" && r.Value != nil &&
			model.DecimalFromBytes16(*r.Value).String() == "6855000.0000" {
			ebitda = true
		}
	}
	if !neg || !ebitda {
		t.Errorf("decoded values: negative decimal %v, EBITDA Gesamt %v", neg, ebitda)
	}
}
