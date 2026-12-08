package writer

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/parquet-go/parquet-go"

	"github.com/ralforion/guv2parquet/internal/model"
)

// CreatedBy is written into the Parquet footer (created_by).
const CreatedBy = "guv2parquet"

// WriteParquet writes records as a Snappy-compressed Parquet file with the
// flat schema of model.Record (PLAN §2.2, §8): one row group, value as
// DECIMAL(38,2) in FIXED_LEN_BYTE_ARRAY(16), load_ts as TIMESTAMP(MILLIS,
// UTC), no unsigned ints, no nested types.
func WriteParquet(w io.Writer, recs []model.Record) error {
	pw := parquet.NewGenericWriter[model.Record](w,
		parquet.Compression(&parquet.Snappy),
		parquet.CreatedBy(CreatedBy, "", ""),
		parquet.MaxRowsPerRowGroup(int64(max(len(recs), 1))),
	)
	if _, err := pw.Write(recs); err != nil {
		return fmt.Errorf("write parquet rows: %w", err)
	}
	if err := pw.Close(); err != nil {
		return fmt.Errorf("finish parquet file: %w", err)
	}
	return nil
}

// WriteParquetFile writes records to path atomically (see WriteFileAtomic).
func WriteParquetFile(path string, recs []model.Record) error {
	return WriteFileAtomic(path, func(w io.Writer) error { return WriteParquet(w, recs) })
}

// WriteCSVFile writes records as CSV to path atomically.
func WriteCSVFile(path string, recs []model.Record) error {
	return WriteFileAtomic(path, func(w io.Writer) error { return WriteCSV(w, recs) })
}

// WriteFileAtomic writes into a temporary file in the target directory,
// syncs and renames it, so readers (Dremio) never see a half-written file.
// Missing directories are created; on error nothing is left behind.
func WriteFileAtomic(path string, write func(io.Writer) error) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary output file: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, removeIfExists(tmp.Name()))
		}
	}()
	if err := write(tmp); err != nil {
		return errors.Join(err, tmp.Close())
	}
	if err := tmp.Sync(); err != nil {
		return errors.Join(fmt.Errorf("sync %s: %w", tmp.Name(), err), tmp.Close())
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp.Name(), err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("move output into place: %w", err)
	}
	return nil
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove temporary file: %w", err)
	}
	return nil
}
