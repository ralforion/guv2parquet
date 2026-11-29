package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ralforion/guv2parquet/internal/config"
)

func TestConfigCheck(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("good.yaml", "sheet: GuV\ndata:\n  first_row: 2\n")
	typo := write("typo.yaml", "data:\n  frist_row: 2\n  label:\n    mode: both\n")
	rule := write("rule.yaml", "sheet: GuV\nsheet_index: 1\n") // schema-valid, refused by Validate
	tests := []struct {
		name    string
		args    []string
		wantErr string
		wantOut []string
	}{
		{name: "example config", args: []string{"../../configs/example-layout.yaml"}, wantOut: []string{"ok   ../../configs/example-layout.yaml"}},
		{name: "good", args: []string{good}, wantOut: []string{"ok   " + good}},
		{name: "typo with lines", args: []string{good, typo}, wantErr: "1 of 2 files invalid", wantOut: []string{
			"ok   " + good,
			"FAIL " + typo + ": invalid config: 2 problems:\n  line 2: data.frist_row: unknown key (did you mean first_row?)\n" +
				`  line 4: data.label.mode: "both" is not one of combined, split`,
		}},
		{name: "config rules", args: []string{rule}, wantErr: "1 of 1 files invalid", wantOut: []string{"sheet and sheet_index are mutually exclusive"}},
		{name: "missing file", args: []string{filepath.Join(dir, "nope.yaml")}, wantErr: "1 of 1 files invalid", wantOut: []string{"FAIL read config: open "}},
		{name: "no file", args: nil, wantErr: "requires at least 1 arg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, _, err := runCLI(t, append([]string{"config", "check"}, tt.args...)...)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("unexpected err: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			for _, w := range tt.wantOut {
				if !strings.Contains(stdout, w) {
					t.Errorf("output lacks %q:\n%s", w, stdout)
				}
			}
		})
	}
	if _, _, err := runCLI(t, "config", "check", typo); !errors.Is(err, errConfigCheck) {
		t.Errorf("err = %v, want errConfigCheck", err)
	}
}

func TestConfigSchemaCmd(t *testing.T) {
	want, err := config.SchemaJSON()
	if err != nil {
		t.Fatal(err)
	}
	stdout, _, err := runCLI(t, "config", "schema")
	if err != nil || stdout != string(want) {
		t.Fatalf("config schema printed %d bytes (err %v), want the %d bytes of config.SchemaJSON", len(stdout), err, len(want))
	}
	out := filepath.Join(t.TempDir(), "sub", "guv2parquet.schema.json")
	if stdout, _, err = runCLI(t, "config", "schema", "--out", out); err != nil || !strings.Contains(stdout, "wrote "+out) {
		t.Fatalf("config schema --out: %v %q", err, stdout)
	}
	if got, err := os.ReadFile(out); err != nil || !bytes.Equal(got, want) {
		t.Errorf("written schema differs: %v", err)
	}
}

// TestConvertRefusesInvalidConfig: the schema check runs before anything is read.
func TestConvertRefusesInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "c.yaml")
	if err := os.WriteFile(cfg, []byte("columns:\n  skip: Kommentar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "guv.parquet")
	_, _, err := runCLI(t, "convert", "--in", refWorkbook, "--config", cfg, "--out", out)
	if err == nil || !strings.Contains(err.Error(), `line 2: columns.skip: must be a list, got "Kommentar"`) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("output written despite an invalid config: %v", err)
	}
}
