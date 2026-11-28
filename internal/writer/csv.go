package writer

import (
	"encoding/csv"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/ralforion/guv2parquet/internal/model"
)

// csvColumn is one Record field, named and ordered as in the Parquet schema.
type csvColumn struct {
	name  string
	index int
	date  bool // "date" tag: YYYY-MM-DD
}

var csvColumns = func() []csvColumn {
	t := reflect.TypeFor[model.Record]()
	var cols []csvColumn
	for i := range t.NumField() {
		tag := strings.Split(t.Field(i).Tag.Get("parquet"), ",")
		col := csvColumn{name: tag[0], index: i}
		for _, opt := range tag[1:] {
			col.date = col.date || opt == "date"
		}
		cols = append(cols, col)
	}
	return cols
}()

// CSVHeader returns the column names (= Parquet column names, in order).
func CSVHeader() []string {
	names := make([]string, len(csvColumns))
	for i, c := range csvColumns {
		names[i] = c.name
	}
	return names
}

// WriteCSV writes records as CSV with a header row, for debugging and golden
// files (PLAN §3, §11). NULL is an empty field; value is the DECIMAL(38,4)
// text ("-1234.5600"); period (days) is YYYY-MM-DD; load_ts is RFC 3339 in UTC with
// milliseconds.
func WriteCSV(w io.Writer, recs []model.Record) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(CSVHeader()); err != nil {
		return fmt.Errorf("write csv header: %w", err)
	}
	row := make([]string, len(csvColumns))
	for i := range recs {
		v := reflect.ValueOf(recs[i])
		for j, c := range csvColumns {
			s, err := csvField(v.Field(c.index), c)
			if err != nil {
				return fmt.Errorf("record %d, column %s: %w", i, c.name, err)
			}
			row[j] = s
		}
		if err := cw.Write(row); err != nil {
			return fmt.Errorf("write csv record %d: %w", i, err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("write csv: %w", err)
	}
	return nil
}

func csvField(f reflect.Value, c csvColumn) (string, error) {
	if f.Kind() == reflect.Pointer {
		if f.IsNil() {
			return "", nil
		}
		f = f.Elem()
	}
	switch x := f.Interface().(type) {
	case string:
		return x, nil
	case int32:
		if c.date {
			return model.DateFromDays(x).Format(time.DateOnly), nil
		}
		return strconv.FormatInt(int64(x), 10), nil
	case bool:
		return strconv.FormatBool(x), nil
	case [16]byte:
		return model.DecimalFromBytes16(x).String(), nil
	case time.Time:
		return x.UTC().Format("2006-01-02T15:04:05.000Z07:00"), nil
	}
	return "", fmt.Errorf("unsupported field type %s", f.Type())
}
