package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWindowsPaths: root-relative ("\x") and drive-relative ("C:x") paths
// resolve as Windows does — not below the working directory — and ".." is
// normalised lexically, as Win32 does before the file system sees the path.
func TestWindowsPaths(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	vol := filepath.VolumeName(dir) // "D:"
	rootRel := dir[len(vol):]       // "\a\_temp\…"
	tests := []struct{ in, want string }{
		{rootRel + `\r.parquet`, dir + `\r.parquet`},                        // the current drive's root, not dir + rootRel
		{vol + `sub\r.parquet`, dir + `\sub\r.parquet`},                     // drive-relative: that drive's working directory
		{`sub\..\r.parquet`, dir + `\r.parquet`},                            // lexical ".."
		{strings.ToLower(vol) + rootRel + `\r.parquet`, dir + `\r.parquet`}, // drive letter case (compared folded anyway)
	}
	for _, tt := range tests {
		if got := resolvePath(tt.in); !strings.EqualFold(got, tt.want) {
			t.Errorf("resolvePath(%s) = %s, want %s", tt.in, got, tt.want)
		}
	}
	// the collision check sees through the spelling, for files that do not exist yet
	err = checkPaths(nil, []namedPath{{"--out", rootRel + `\exports\r.parquet`}, {"--csv", dir + `\exports\r.parquet`}})
	if err == nil || !strings.Contains(err.Error(), "are the same file") {
		t.Errorf("root-relative vs absolute: %v", err)
	}
	err = checkPaths(nil, []namedPath{{"--out", vol + `exports\r.parquet`}, {"--csv", dir + `\EXPORTS\R.parquet`}})
	if err == nil || !strings.Contains(err.Error(), "are the same file") {
		t.Errorf("drive-relative vs absolute: %v", err)
	}
	if err := checkPaths(nil, []namedPath{{"--out", rootRel + `\r.parquet`}, {"--csv", dir + `\sub\r.parquet`}}); err != nil {
		t.Errorf("distinct files refused: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
}
