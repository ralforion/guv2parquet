package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

const refWorkbook = "../../testdata/GuV_Beispiel.xlsx"

var update = flag.Bool("update", false, "rewrite golden files")

// updateGolden is true with -update (this package only) or UPDATE_GOLDEN=1
// (works for go test ./... where other packages don't define -update).
func updateGolden() bool { return *update || os.Getenv("UPDATE_GOLDEN") != "" }

func assertGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if updateGolden() {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with UPDATE_GOLDEN=1 to create): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("output differs from %s (UPDATE_GOLDEN=1 to accept):\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

func runInspectArgs(t *testing.T, args ...string) string {
	t.Helper()
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"inspect"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("inspect %v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

func TestInspectReferenceGolden(t *testing.T) {
	out := runInspectArgs(t, "--in", refWorkbook, "--rows", "0")
	assertGolden(t, filepath.Join("testdata", "inspect_GuV_Beispiel.golden"), []byte(out))
}

func TestInspectRowLimit(t *testing.T) {
	tests := []struct {
		rows     string
		wantRows int
		header   string
	}{
		{"20", 20, "Data rows (first 20):"},
		{"3", 3, "Data rows (first 3):"},
		{"0", 27, "Data rows (all):"},
		{"100", 27, "Data rows (first 100):"},
	}
	for _, tt := range tests {
		t.Run(tt.rows, func(t *testing.T) {
			out := runInspectArgs(t, "--in", refWorkbook, "--rows", tt.rows)
			if !strings.Contains(out, tt.header) {
				t.Errorf("missing %q", tt.header)
			}
			_, table, _ := strings.Cut(out, tt.header+"\n")
			lines := strings.Split(strings.TrimRight(table, "\n"), "\n")
			if got := len(lines) - 1; got != tt.wantRows { // minus column header line
				t.Errorf("printed %d rows, want %d:\n%s", got, tt.wantRows, table)
			}
			for _, l := range strings.Split(out, "\n") {
				if strings.HasSuffix(l, " ") {
					t.Errorf("trailing space in %q", l)
				}
			}
		})
	}
}

func TestInspectWarningsAndCombinedLabels(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	const s = "Sheet1"
	set := func(ref string, v any) {
		if err := f.SetCellValue(s, ref, v); err != nil {
			t.Fatal(err)
		}
	}
	set("A1", "Position")
	set("B1", "C100 Alpha")
	set("C1", "C200 Beta")
	set("A2", "1 Umsatz")
	if err := f.SetCellFormula(s, "B2", "B3"); err != nil { // no cached value
		t.Fatal(err)
	}
	set("C2", "#DIV/0!")
	set("A3", "1.1 Inland")
	set("B3", 5)
	set("C3", 7)
	p := filepath.Join(t.TempDir(), "w.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	out := runInspectArgs(t, "--in", p)
	for _, want := range []string{
		"Labels:      combined, column A",
		"ROW  LABEL       B  C        FORMULA (B)",
		"2    1 Umsatz    ?  #DIV/0!  B3",
		"formula cells without cached value (save the file in Excel): 1 (B2)",
		"cells with Excel error values: 1 (C2)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestRefList(t *testing.T) {
	refs := []string{"A1", "A2", "A3", "A4", "A5", "A6", "A7", "A8", "A9", "A10", "A11", "A12"}
	tests := []struct {
		in   []string
		want string
	}{
		{refs[:2], "A1, A2"},
		{refs[:10], "A1, A2, A3, A4, A5, A6, A7, A8, A9, A10"},
		{refs, "A1, A2, A3, A4, A5, A6, A7, A8, A9, A10, ... 2 more"},
	}
	for _, tt := range tests {
		if got := refList(tt.in); got != tt.want {
			t.Errorf("refList(%d) = %q, want %q", len(tt.in), got, tt.want)
		}
	}
}
