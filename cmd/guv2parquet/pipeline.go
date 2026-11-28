package main

import (
	"fmt"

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

// buildTree builds the hierarchy with the config's options.
func (p *parsed) buildTree() error {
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
