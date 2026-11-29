package main

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// batchNames names every input of a batch by its path relative to the
// inputs' common folder, with forward slashes: "GuV_10.xlsx" for inputs in
// one folder, "oct/GuV.xlsx" and "nov/GuV.xlsx" for inputs in several. The
// name is the records' source_file and the base of the per-input output and
// report files, so inputs with the same file name stay apart.
func batchNames(files []string) []string {
	abs := make([]string, len(files))
	for i, f := range files {
		a, err := filepath.Abs(f)
		if err != nil {
			a = filepath.Clean(f)
		}
		abs[i] = a
	}
	dir := filepath.Dir(abs[0])
	for _, f := range abs[1:] {
		for dir != "" && !within(dir, f) {
			parent := filepath.Dir(dir)
			if parent == dir {
				parent = "" // no common folder (e.g. other drives)
			}
			dir = parent
		}
	}
	names := make([]string, len(abs))
	for i, f := range abs {
		name := f
		if dir != "" {
			if rel, err := filepath.Rel(dir, f); err == nil {
				name = rel
			}
		}
		names[i] = filepath.ToSlash(name)
	}
	return names
}

func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// outName is <dir>/<name without extension><ext>; name is a batch name
// ("oct/GuV.xlsx" → <dir>/oct/GuV<ext>) or a file name.
func outName(dir, name, ext string) string {
	return filepath.Join(dir, filepath.FromSlash(strings.TrimSuffix(name, path.Ext(name))+ext))
}

// resolvePath is the path the OS would write to: absolute, every existing
// symlink resolved, existing components by their real names. It walks the path component by component, as the OS
// does: on POSIX ".." climbs from where a symlink points (base/link/.. is the
// parent of link's target — filepath.Abs/Clean would cancel the two
// lexically first). A component that does not exist yet will be created as a
// plain directory (or is the file itself); the walk goes on past it, since a
// later ".." may return into existing directories and their symlinks
// (base/new/../link/x once base/new exists).
func resolvePath(p string) string {
	p = absPath(p)
	vol := filepath.VolumeName(p)
	parts := strings.Split(filepath.ToSlash(p[len(vol):]), "/")
	cur := vol + string(filepath.Separator)
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur) // cur is resolved: its parent is the physical one
			continue
		}
		next := filepath.Join(cur, part)
		if _, err := os.Lstat(next); err == nil {
			// an existing component by its real name: symlinks resolved, and on
			// Windows the stored spelling of 8.3 short names ("RUNNER~1")
			if real, err := filepath.EvalSymlinks(next); err == nil {
				next = real
			}
		}
		cur = next
	}
	return cur
}

// absPath makes p absolute the way the OS reads it. POSIX: relative to the
// working directory, with ".." kept for resolvePath's walk (no Join, which
// would clean it away). Windows: GetFullPathName (filepath.Abs), which also
// handles root-relative ("\exports\x": the current drive's root) and
// drive-relative ("C:x": that drive's working directory) paths and collapses
// ".." lexically — exactly what Win32 path normalisation does before the
// file system sees the path, so there no symlink is crossed by "..".
func absPath(p string) string {
	if runtime.GOOS == "windows" {
		if a, err := filepath.Abs(p); err == nil {
			return a
		}
		return filepath.Clean(p)
	}
	if filepath.IsAbs(p) {
		return p
	}
	wd, err := os.Getwd()
	if err != nil {
		return filepath.Clean(p)
	}
	return wd + string(filepath.Separator) + p
}

// namedPath is a file a command reads or writes, with the flag that names it.
type namedPath struct {
	flag, path string
}

// foldCase: file names differ only in case on the default macOS and Windows
// file systems, so out.csv and OUT.csv would be one file.
var foldCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// checkPaths refuses — before anything is read or written — a written file
// that is also another written file, an input workbook or the config: the
// later write would silently replace the earlier one (--csv = --out left CSV
// content in the .parquet file). Paths compare with symlinks resolved (also
// in the parent directories of files not yet written), and as the same file
// on disk (hard links) when they exist. Empty paths are ignored.
func checkPaths(reads, writes []namedPath) error {
	type entry struct {
		namedPath
		key  string
		info os.FileInfo
	}
	mk := func(p namedPath) entry {
		key := resolvePath(p.path)
		if foldCase {
			key = strings.ToLower(key)
		}
		e := entry{namedPath: p, key: key}
		if fi, err := os.Stat(p.path); err == nil && !fi.IsDir() {
			e.info = fi
		}
		return e
	}
	same := func(a, b entry) bool {
		return a.key == b.key || (a.info != nil && b.info != nil && os.SameFile(a.info, b.info))
	}
	var ins, outs []entry
	for _, r := range reads {
		if r.path != "" {
			ins = append(ins, mk(r))
		}
	}
	var errs []error
	for _, w := range writes {
		if w.path == "" {
			continue
		}
		e := mk(w)
		for _, r := range ins {
			if same(e, r) {
				errs = append(errs, fmt.Errorf("%s %s is the same file as %s %s; it would be overwritten", w.flag, w.path, r.flag, r.path))
			}
		}
		for _, o := range outs {
			if same(e, o) {
				errs = append(errs, fmt.Errorf("%s %s and %s %s are the same file; one would overwrite the other", o.flag, o.path, w.flag, w.path))
			}
		}
		outs = append(outs, e)
	}
	return errors.Join(errs...)
}
