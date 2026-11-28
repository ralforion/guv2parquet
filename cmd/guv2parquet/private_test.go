package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parquet-go/parquet-go"

	"github.com/ralforion/guv2parquet/internal/model"
)

// privateDir holds real workbooks for local smoke tests (PLAN §11). It is
// gitignored; GUV2PARQUET_PRIVATE_DIR points elsewhere.
func privateDir() string {
	if d := os.Getenv("GUV2PARQUET_PRIVATE_DIR"); d != "" {
		return d
	}
	return filepath.Join("..", "..", "testdata", "private")
}

// TestPrivateWorkbooks converts every .xlsx below the private directory
// (an optional <name>.yaml next to it is used as --config). Conversion must
// succeed and the output must read back (and pass scripts/duckdb-check.sql
// when DuckDB is installed). Validation findings of real sheets are data
// issues, logged as counts only. Subtests are numbered, so names and
// contents of the files do not show up in passing output.
func TestPrivateWorkbooks(t *testing.T) {
	var files []string
	_ = filepath.WalkDir(privateDir(), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.EqualFold(filepath.Ext(p), ".xlsx") && !strings.HasPrefix(d.Name(), "~$") {
			files = append(files, p)
		}
		return nil
	})
	if len(files) == 0 {
		t.Skipf("no workbooks in %s (put real files there for a local smoke test; it is gitignored)", privateDir())
	}
	duck, _ := exec.LookPath("duckdb")
	for i, in := range files {
		t.Run(fmt.Sprintf("private-%d", i+1), func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.parquet")
			args := []string{"convert", "--in", in, "--out", out}
			if cfg := strings.TrimSuffix(in, filepath.Ext(in)) + ".yaml"; fileExists(cfg) {
				args = append(args, "--config", cfg)
			}
			stdout, _, err := runCLI(t, args...)
			if err != nil {
				t.Fatalf("convert failed: %v", err)
			}
			recs, err := parquet.ReadFile[model.Record](out)
			if err != nil || len(recs) == 0 {
				t.Fatalf("output does not read back: %d records, %v", len(recs), err)
			}
			count := map[string]int{}
			for _, r := range recs {
				count[r.RecordType]++
			}
			if count[model.RecordValue] == 0 {
				t.Errorf("no value records")
			}
			if duck != "" {
				script, err := os.Open(filepath.Join("..", "..", "scripts", "duckdb-check.sql"))
				if err != nil {
					t.Fatal(err)
				}
				defer script.Close()
				cmd := exec.Command(duck, "-bail", "-cmd", "CREATE VIEW guv AS SELECT * FROM read_parquet('"+out+"')")
				cmd.Stdin = script
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Errorf("duckdb-check.sql failed: %v\n%s", err, b)
				}
			}
			summary := ""
			for _, l := range strings.Split(stdout, "\n") {
				if strings.HasPrefix(l, "validation:") {
					summary = l
				}
			}
			t.Logf("%d value, %d calc_component, %d thereof records; %s", count[model.RecordValue], count[model.RecordCalcComponent], count[model.RecordThereof], summary)
		})
	}
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// TestPrivateDataNotTracked guards the rule "never commit real customer
// data": git must not track anything below testdata/private.
func TestPrivateDataNotTracked(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	out, err := exec.Command(git, "-C", filepath.Join("..", ".."), "ls-files", "testdata/private").CombinedOutput()
	if err != nil {
		t.Skipf("not a git checkout: %v", err)
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		t.Errorf("customer data is tracked by git — remove it from the index (git rm --cached):\n%s", s)
	}
	if err := exec.Command(git, "-C", filepath.Join("..", ".."), "check-ignore", "-q", "testdata/private/x.xlsx").Run(); err != nil {
		t.Errorf("testdata/private/ is not gitignored: %v", err)
	}
}
