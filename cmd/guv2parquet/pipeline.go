package main

import (
	"fmt"

	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// parsed is a loaded and analysed sheet.
type parsed struct {
	sheets []string
	sheet  *excel.Sheet
	layout *layout.Layout
	tree   *hierarchy.Tree
}

// loadAndParse reads one sheet ("" = first) and detects layout and hierarchy.
func loadAndParse(path, sheet string) (*parsed, error) {
	wb, err := excel.Open(path)
	if err != nil {
		return nil, err
	}
	defer wb.Close()
	sh, err := wb.ReadSheet(sheet)
	if err != nil {
		return nil, err
	}
	l, err := layout.Detect(sh)
	if err != nil {
		return nil, err
	}
	tree, err := hierarchy.Build(sh, l, hierarchy.DefaultOptions())
	if err != nil {
		return nil, fmt.Errorf("hierarchy: %w", err)
	}
	return &parsed{sheets: wb.SheetNames(), sheet: sh, layout: l, tree: tree}, nil
}
