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
	// the banner (stderr) opens every run; the rest is what inspect prints
	text, ok := strings.CutPrefix(out.String(), banner()+"\n")
	if !ok {
		t.Fatalf("inspect %v: output does not start with the banner:\n%s", args, out.String())
	}
	return text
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
			table, _, _ = strings.Cut(table, "\n\n") // the data-row table ends at the next blank line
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

func writeWorkbook(t *testing.T, grid [][]any) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	for r, row := range grid {
		for c, v := range row {
			if v == nil {
				continue
			}
			ref, _ := excelize.CoordinatesToCellName(c+1, r+1)
			if err := f.SetCellValue("Sheet1", ref, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	p := filepath.Join(t.TempDir(), "h.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInspectHierarchySections(t *testing.T) {
	p := writeWorkbook(t, [][]any{
		{"Nr", "Text", "C100 Alpha", "C200 Beta"},
		{"1", "Umsatz", 100, 50},
		{"1.1", "Inland", 60, 30},
		{nil, "davon IC", 6, 3},
		{"1.2", "Ausland", 40, 20},
		{nil, "Summe 1", 100, 50},
		{"2", "Material"},
		{"2.1.1", "Roh", -10, -5},
		{"2.1.2", "Fremd", -20, -5},
		{nil, "Rohergebnis", 70, 40},
	})
	out := squeeze(runInspectArgs(t, "--in", p, "--rows", "0"))
	for _, want := range []string{
		"Hierarchy (9 positions):",
		"2 1 1 1 Umsatz aggregate header (footer A6)",
		"4 3 davon IC thereof",
		"- 2 2.1 2.1 aggregate (virtual) header",
		"10 1 Rohergebnis calc_total",
		"Unnumbered rows (3):",
		"A4 davon IC thereof of 1.1 Inland",
		"A6 Summe 1 footer of 1 text, position, value",
		"A10 Rohergebnis calc_total config",
		"Calc-total definitions (1 calc totals, 2 components):",
		"10 Rohergebnis value_search [1] + [2]",
		"Hierarchy warnings (2):",
		"A8: parent gap: position 2.1.1 has no parent row 2.1; virtual parent created",
		"A7: aggregate 2 Material has no values in its caption row and no footer was found",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// squeeze collapses runs of spaces per line, so tests don't depend on column widths.
func squeeze(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}

func TestInspectHierarchyLimitAndError(t *testing.T) {
	out := runInspectArgs(t, "--in", refWorkbook, "--rows", "5")
	if !strings.Contains(out, "Hierarchy (first 5 of 27 positions):") || strings.Contains(out, "  7    1    2.2") {
		t.Errorf("row limit not applied to hierarchy:\n%s", out)
	}
	p := writeWorkbook(t, [][]any{{"Nr", "Text", "C100"}, {"1", "A", 1}, {"1", "B", 2}})
	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs([]string{"inspect", "--in", p})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "hierarchy: A3: duplicate position: code 1 already used in A2") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(buf.String(), "Header row:") || strings.Contains(buf.String(), "Hierarchy (") {
		t.Errorf("want layout printed without hierarchy:\n%s", buf.String())
	}
}
