package main

import (
	"fmt"
	"strings"

	"github.com/ralforion/guv2parquet/internal/config"
	"github.com/ralforion/guv2parquet/internal/excel"
	"github.com/ralforion/guv2parquet/internal/hierarchy"
	"github.com/ralforion/guv2parquet/internal/layout"
)

// parsed is a loaded and analysed sheet.
type parsed struct {
	cfg    *config.Config
	sheets []string
	sheet  *excel.Sheet
	layout *layout.Layout
	tree   *hierarchy.Tree
}

// loadConfig reads --config; without one, everything is auto-detected.
func loadConfig(path string) (*config.Config, error) {
	if path == "" {
		return &config.Config{}, nil
	}
	return config.Load(path)
}

// loadLayout opens the workbook, selects the sheet (--sheet wins over the
// config, default: first sheet) and detects the layout with the config's
// overrides.
func loadLayout(path, sheet string, cfg *config.Config) (*parsed, error) {
	wb, err := excel.Open(path)
	if err != nil {
		return nil, err
	}
	defer wb.Close()
	if sheet == "" {
		if sheet, err = cfg.SelectSheet(wb.SheetNames()); err != nil {
			return nil, err
		}
	}
	sh, err := wb.ReadSheet(sheet)
	if err != nil {
		return nil, err
	}
	ov, err := cfg.LayoutOverrides()
	if err != nil {
		return nil, err
	}
	l, err := layout.DetectWith(sh, ov)
	if err != nil {
		return nil, err
	}
	return &parsed{cfg: cfg, sheets: wb.SheetNames(), sheet: sh, layout: l}, nil
}

// buildTree builds the hierarchy with the config's options: one tree, or with
// statements one per statement (its rows, its options), appended in order.
func (p *parsed) buildTree() error {
	specs, err := p.cfg.StatementSpecs()
	if err != nil {
		return err
	}
	if len(specs) == 0 {
		opts, err := p.cfg.HierarchyOptions()
		if err != nil {
			return err
		}
		tree, err := hierarchy.Build(p.sheet, p.layout, opts)
		if err != nil {
			return fmt.Errorf("hierarchy: %w", err)
		}
		p.tree = tree
		return nil
	}
	tree := &hierarchy.Tree{}
	covered := map[int]bool{}
	for _, st := range specs {
		l := *p.layout
		l.FirstDataRow, l.LastDataRow = st.FirstRow, st.LastRow
		if st.LastRow == 0 || st.LastRow > p.layout.LastDataRow {
			l.LastDataRow = p.layout.LastDataRow // the last statement ends with the data
		}
		if l.LastDataRow < l.FirstDataRow {
			return fmt.Errorf("statement %s: starts in row %d, after the end of the data (row %d)", st.Name, st.FirstRow, p.layout.LastDataRow)
		}
		t, err := hierarchy.Build(p.sheet, &l, st.Options)
		if err != nil {
			return fmt.Errorf("hierarchy: statement %s (rows %d-%d): %w", st.Name, l.FirstDataRow, l.LastDataRow, err)
		}
		tree.Append(t, st.Name)
		for r := l.FirstDataRow; r <= l.LastDataRow; r++ {
			covered[r] = true
		}
	}
	// labelled rows between the statements belong to none: reported, not read
	for r := p.layout.FirstDataRow; r <= p.layout.LastDataRow; r++ {
		code, text := p.sheet.Cell(r, p.layout.CodeCol), p.sheet.Cell(r, p.layout.TextCol)
		if !covered[r] && (strings.TrimSpace(code.Value) != "" || strings.TrimSpace(text.Value) != "") {
			tree.Warnings = append(tree.Warnings, hierarchy.Warning{Row: r, Ref: code.Ref,
				Message: fmt.Sprintf("row %d (%q) is in no statement; ignored", r, strings.TrimSpace(code.Value+" "+text.Value))})
		}
	}
	p.tree = tree
	return nil
}

// loadAndParse = loadLayout + buildTree.
func loadAndParse(path, sheet string, cfg *config.Config) (*parsed, error) {
	p, err := loadLayout(path, sheet, cfg)
	if err != nil {
		return nil, err
	}
	if err := p.buildTree(); err != nil {
		return nil, err
	}
	return p, nil
}
