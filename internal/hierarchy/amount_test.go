package hierarchy

import (
	"fmt"
	"testing"

	"github.com/ralforion/guv2parquet/internal/excel"
)

func TestAmounts(t *testing.T) {
	num := func(v string) excel.Cell { return excel.Cell{Kind: excel.KindNumber, Value: v} }
	txt := func(v string) excel.Cell { return excel.Cell{Kind: excel.KindString, Value: v} }
	tests := []struct {
		name string
		a    Amounts
		c    excel.Cell
		want string // "v" or "-" for no amount
	}{
		{"number", Amounts{Locale: "de"}, num("12.5"), "12.5"},
		{"text de", Amounts{Locale: "de"}, txt("1.234,5"), "1234.5"},
		{"text de thousands", Amounts{Locale: "de"}, txt("1.234"), "1234"},
		{"text en", Amounts{Locale: "en"}, txt("1.234"), "1.234"},
		{"negative in brackets", Amounts{Locale: "de"}, txt("(500)"), "-500"},
		{"dash is no amount", Amounts{Locale: "de"}, txt("-"), "-"},
		{"dash as zero", Amounts{Locale: "de", DashAsZero: true}, txt(" – "), "0"},
		{"text", Amounts{Locale: "de", DashAsZero: true}, txt("n/a"), "-"},
		{"empty", Amounts{Locale: "de", DashAsZero: true}, excel.Cell{}, "-"},
		{"bool", Amounts{Locale: "de"}, excel.Cell{Kind: excel.KindBool, Value: "1"}, "-"},
	}
	for _, tt := range tests {
		v, ok := tt.a.of(tt.c)
		got := "-"
		if ok {
			got = fmt.Sprint(v)
		}
		if got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}

// TestFooterTextResolvesCodeExactly: "Summe A" names section "A."; while
// only "a." is open, it must not fall back to it ignoring case.
func TestFooterTextResolvesCodeExactly(t *testing.T) {
	tree, err := BuildRows(rows("A. Revenue", "A.1 Part", "a. Cost", "a.1 Material", "Summe A", "B. Tax"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range tree.Decisions {
		if d.Label == "Summe A" && d.Outcome == "footer" && slicesContains(d.Signals, "text") {
			t.Errorf("decision %s: the text named closed section A, not open a", d)
		}
	}
	found := false
	for _, w := range tree.Warnings {
		found = found || w.Message == `footer text "Summe A" refers to "A", which is no open section`
	}
	if !found {
		t.Errorf("warnings = %v", tree.Warnings)
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
