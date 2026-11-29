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
// symlink resolved. It walks the path component by component, as the OS
// does, so ".." climbs from where a symlink points (base/link/.. is the
// parent of link's target, not base — filepath.Abs/Clean would cancel the
// two lexically first). From the first component that does not exist yet,
// the rest is joined lexically: it will be created as plain directories.
func resolvePath(p string) string {
	if !filepath.IsAbs(p) {
		wd, err := os.Getwd()
		if err != nil {
			return filepath.Clean(p)
		}
		p = wd + string(filepath.Separator) + p // no Join: it would clean ".." away
	}
	vol := filepath.VolumeName(p)
	parts := strings.Split(filepath.ToSlash(p[len(vol):]), "/")
	cur := vol + string(filepath.Separator)
	for i, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur) // cur is resolved: its parent is the physical one
			continue
		}
		next := filepath.Join(cur, part)
		fi, err := os.Lstat(next)
		if err != nil { // not there yet
			return filepath.Join(append([]string{next}, parts[i+1:]...)...)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			if target, err := filepath.EvalSymlinks(next); err == nil {
				next = target
			}
		}
		cur = next
	}
	return cur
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
