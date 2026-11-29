package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestResolvePath: the path the OS writes to — ".." after a symlink climbs
// from its target (POSIX; Windows normalises ".." lexically, see
// paths_windows_test.go); missing components are plain directories to be,
// and the walk resolves symlinks after them.
func TestResolvePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX path semantics; Windows: TestWindowsPaths")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir()) // macOS: /var → /private/var
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"base", "other/sub"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "other", "sub"), filepath.Join(dir, "base", "link")); err != nil {
		t.Skip("no symlinks:", err)
	}
	if err := os.Symlink("../other", filepath.Join(dir, "base", "rel")); err != nil { // relative target
		t.Fatal(err)
	}
	s := string(filepath.Separator)
	tests := []struct{ in, want string }{
		{dir + s + "base" + s + "link" + s + ".." + s + "x.parquet", filepath.Join(dir, "other", "x.parquet")},
		{dir + s + "base" + s + "link" + s + "x.parquet", filepath.Join(dir, "other", "sub", "x.parquet")},
		{dir + s + "base" + s + "rel" + s + "sub" + s + ".." + s + "x", filepath.Join(dir, "other", "x")},
		{dir + s + "base" + s + "." + s + "x", filepath.Join(dir, "base", "x")},
		{dir + s + "base" + s + "new" + s + ".." + s + "x", filepath.Join(dir, "base", "x")}, // "new" will be a plain dir
		{dir + s + "base" + s + "link" + s + "new" + s + "x", filepath.Join(dir, "other", "sub", "new", "x")},
		{dir + s + "other" + s + ".." + s + "base" + s + "x", filepath.Join(dir, "base", "x")},
		// past a missing component, ".." returns to base, and link is resolved again
		{dir + s + "base" + s + "new" + s + ".." + s + "link" + s + "x", filepath.Join(dir, "other", "sub", "x")},
		{dir + s + "base" + s + "new" + s + "deeper" + s + ".." + s + ".." + s + "rel" + s + "x", filepath.Join(dir, "other", "x")},
	}
	for _, tt := range tests {
		if got := resolvePath(tt.in); got != tt.want {
			t.Errorf("resolvePath(%s) = %s, want %s", tt.in, got, tt.want)
		}
	}
	t.Chdir(filepath.Join(dir, "base"))
	if got, want := resolvePath("link"+s+".."+s+"y"), filepath.Join(dir, "other", "y"); got != want { // as typed: not Join, which cleans
		t.Errorf("relative: %s, want %s", got, want)
	}
}
