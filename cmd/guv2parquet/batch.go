package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ralforion/guv2parquet/internal/config"
	"github.com/ralforion/guv2parquet/internal/flatten"
	"github.com/ralforion/guv2parquet/internal/model"
)

// expandInputs resolves --in: a file path, or a glob (PLAN §7, batch) —
// sorted, directories and Excel lock files ("~$GuV.xlsx") skipped. batch is
// true for a glob, even with a single match.
func expandInputs(pattern string) (files []string, batch bool, err error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, false, nil
	}
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil, true, fmt.Errorf("--in %q: %w", pattern, err)
	}
	for _, m := range matches {
		if strings.HasPrefix(filepath.Base(m), "~$") {
			continue
		}
		if fi, err := os.Stat(m); err == nil && !fi.IsDir() {
			files = append(files, m)
		}
	}
	if len(files) == 0 {
		return nil, true, fmt.Errorf("--in %q matches no files", pattern)
	}
	sort.Strings(files)
	return files, true, nil
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// errBatch is returned when some files of a batch failed.
var errBatch = errors.New("batch incomplete")

// runConvertBatch converts several inputs: one Parquet (and CSV) per input
// into the --out (--csv) directory, or with --merge all records into one
// file. Reports go into the --report directory, one per input. Without
// --merge a failing file does not stop the others; with --merge any failure
// (or a --strict error) writes nothing.
func runConvertBatch(cmd *cobra.Command, o *convertOptions, cfg *config.Config, files []string, meta flatten.Meta) error {
	dirFlag := func(flag, v string) error {
		if v != "" && (strings.EqualFold(filepath.Ext(v), ".parquet") || strings.EqualFold(filepath.Ext(v), ".csv")) && !isDir(v) {
			return fmt.Errorf("convert: %s %s looks like a file, but --in matches several files: give a directory or use --merge", flag, v)
		}
		return nil
	}
	switch {
	case o.merge && isDir(o.out):
		return fmt.Errorf("convert: --merge writes one file, but --out %s is a directory", o.out)
	case !o.merge:
		if err := errors.Join(dirFlag("--out", o.out), dirFlag("--csv", o.csv)); err != nil {
			return err
		}
	}
	if o.report != "" && strings.EqualFold(filepath.Ext(o.report), ".csv") && !isDir(o.report) {
		return fmt.Errorf("convert: --report must be a directory when --in matches several files (one report per input)")
	}
	// every input by its path below the inputs' common folder: source_file
	// and the per-input file names, so oct/GuV.xlsx and nov/GuV.xlsx stay apart
	names := batchNames(files)
	reads := []namedPath{{"--config", o.config}}
	var writes []namedPath
	if o.merge {
		writes = append(writes, namedPath{"--out", o.out}, namedPath{"--csv", o.csv})
	}
	for i, in := range files {
		reads = append(reads, namedPath{"--in", in})
		if !o.merge {
			writes = append(writes, namedPath{"--out", outName(o.out, names[i], ".parquet")})
			if o.csv != "" {
				writes = append(writes, namedPath{"--csv", outName(o.csv, names[i], ".csv")})
			}
		}
		if o.report != "" {
			writes = append(writes, namedPath{"--report", outName(o.report, names[i], ".report.csv")})
		}
	}
	if err := checkPaths(reads, writes); err != nil {
		return fmt.Errorf("convert: %w", err)
	}

	base := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
	var (
		merged         []model.Record
		failed         []string
		written, nRecs int
		errs, warns    int
	)
	for i, in := range files {
		file := names[i]
		log := base.With("file", file)
		report := ""
		if o.report != "" {
			report = outName(o.report, file, ".report.csv")
		}
		a, err := analyze(log, in, file, o.sheet, report, cfg, meta)
		if err != nil {
			if o.merge {
				return fmt.Errorf("convert --merge: %s: %w; nothing written", file, err)
			}
			log.Error(err.Error())
			failed = append(failed, file)
			continue
		}
		errs, warns = errs+a.report.Errors(), warns+a.report.Warnings()
		if o.strict && a.report.Errors() > 0 {
			if o.merge {
				return fmt.Errorf("convert --merge: %s: %w; nothing written", file, strictError(a.report))
			}
			log.Error(fmt.Sprintf("%v; not written", strictError(a.report)))
			failed = append(failed, file)
			continue
		}
		if o.merge {
			merged = append(merged, a.result.Records...)
			continue
		}
		out, csv := outName(o.out, file, ".parquet"), ""
		if o.csv != "" {
			csv = outName(o.csv, file, ".csv")
		}
		if err := writeOutputs(out, csv, a.result.Records); err != nil {
			log.Error(err.Error())
			failed = append(failed, file)
			continue
		}
		printWritten(cmd, out, csv, a.result.Records, file, a.sheet.Name)
		written, nRecs = written+1, nRecs+len(a.result.Records)
	}
	if o.merge {
		if err := writeOutputs(o.out, o.csv, merged); err != nil {
			return fmt.Errorf("convert --merge: %w", err)
		}
		printWritten(cmd, o.out, o.csv, merged, fmt.Sprintf("%d files (merged)", len(files)), "")
		written, nRecs = len(files), len(merged)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "batch: %d of %d files converted, %d records; validation: %d errors, %d warnings\n",
		written, len(files), nRecs, errs, warns)
	if len(failed) > 0 {
		return fmt.Errorf("convert: %w: %d of %d files failed: %s", errBatch, len(failed), len(files), strings.Join(failed, ", "))
	}
	return nil
}
