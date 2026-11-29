package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	// an 8.3 short name ("RUNNER~1") is the same directory as its long name
	if short := shortPath(t, dir); short != dir {
		if err := checkPaths(nil, []namedPath{{"--out", short + `\x.parquet`}, {"--csv", dir + `\x.parquet`}}); err == nil {
			t.Errorf("short name %s vs %s: no collision found", short, dir)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err == nil {
		err := checkPaths(nil, []namedPath{{"--out", shortPath(t, dir) + `\link\r.parquet`}, {"--csv", dir + `\real\r.parquet`}})
		if err == nil || !strings.Contains(err.Error(), "are the same file") {
			t.Errorf("directory symlink: %v", err)
		}
	}
}

func shortPath(t *testing.T, p string) string {
	t.Helper()
	u, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 1024)
	n, err := syscall.GetShortPathName(u, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) > len(buf) {
		return p // no short names on this volume
	}
	return syscall.UTF16ToString(buf[:n])
}
