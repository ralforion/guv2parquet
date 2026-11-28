package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantErr    error  // checked with errors.Is when set
		wantErrMsg string // substring of the error when set
		wantOut    string // substring of stdout when set
	}{
		{name: "convert missing file", args: []string{"convert", "--in", "a.xlsx", "--out", "a.parquet"}, wantErrMsg: "open workbook"},
		{name: "convert all flags", args: []string{"convert", "--in", "a.xlsx", "--out", "a.parquet", "--config", "c.yaml",
			"--sheet", "GuV", "--period", "2026-10-31", "--scenario", "PLAN", "--report", "r.csv", "--csv", "d.csv", "--strict"},
			wantErr: errNotImplemented},
		{name: "convert missing out", args: []string{"convert", "--in", "a.xlsx"}, wantErrMsg: `required flag(s) "out" not set`},
		{name: "convert missing in", args: []string{"convert", "--out", "a.parquet"}, wantErrMsg: `required flag(s) "in" not set`},
		{name: "convert positional arg", args: []string{"convert", "--in", "a.xlsx", "--out", "a.parquet", "extra"}, wantErrMsg: "unknown command"},
		{name: "inspect missing file", args: []string{"inspect", "--in", "does-not-exist.xlsx"}, wantErrMsg: "open workbook"},
		{name: "inspect config (M7)", args: []string{"inspect", "--in", refWorkbook, "--config", "c.yaml"}, wantErr: errNotImplemented},
		{name: "inspect write-config (M7)", args: []string{"inspect", "--in", refWorkbook, "--write-config", "l.yaml"}, wantErr: errNotImplemented},
		{name: "inspect negative rows", args: []string{"inspect", "--in", refWorkbook, "--rows", "-1"}, wantErrMsg: "--rows must be >= 0"},
		{name: "inspect unknown sheet", args: []string{"inspect", "--in", refWorkbook, "--sheet", "Nope"}, wantErrMsg: "sheet not found"},
		{name: "inspect reference", args: []string{"inspect", "--in", refWorkbook}, wantOut: "Header row:  1"},
		{name: "inspect missing in", args: []string{"inspect"}, wantErrMsg: `required flag(s) "in" not set`},
		{name: "validate missing file", args: []string{"validate", "--in", "a.xlsx", "--strict", "--report", "r.csv"}, wantErrMsg: "open workbook"},
		{name: "validate config (M7)", args: []string{"validate", "--in", refWorkbook, "--config", "c.yaml"}, wantErr: errNotImplemented},
		{name: "validate missing in", args: []string{"validate"}, wantErrMsg: `required flag(s) "in" not set`},
		{name: "unknown command", args: []string{"frobnicate"}, wantErrMsg: "unknown command"},
		{name: "unknown flag", args: []string{"inspect", "--in", "a.xlsx", "--nope"}, wantErrMsg: "unknown flag"},
		{name: "help", args: []string{"--help"}, wantOut: "convert"},
		{name: "convert help", args: []string{"convert", "--help"}, wantOut: "--period"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := newRootCmd()
			var out bytes.Buffer
			root.SetArgs(tt.args)
			root.SetOut(&out)
			root.SetErr(&out)
			err := root.Execute()
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
			case tt.wantErrMsg != "":
				if err == nil || !strings.Contains(err.Error(), tt.wantErrMsg) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErrMsg)
				}
			default:
				if err != nil {
					t.Fatalf("unexpected err: %v", err)
				}
			}
			if tt.wantOut != "" && !strings.Contains(out.String(), tt.wantOut) {
				t.Fatalf("output %q does not contain %q", out.String(), tt.wantOut)
			}
		})
	}
}

func TestRunExitCode(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{name: "help", args: []string{"--help"}, wantCode: 0},
		{name: "not implemented", args: []string{"convert", "--in", "a.xlsx", "--out", "x", "--config", "c.yaml"}, wantCode: 1, wantErr: "error: convert --config: not implemented"},
		{name: "inspect ok", args: []string{"inspect", "--in", refWorkbook, "--rows", "1"}, wantCode: 0},
		{name: "bad flag", args: []string{"convert"}, wantCode: 1, wantErr: "required flag"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tt.args, &stdout, &stderr)
			if code != tt.wantCode {
				t.Fatalf("code = %d, want %d (stderr %q)", code, tt.wantCode, stderr.String())
			}
			if tt.wantErr != "" && !strings.Contains(stderr.String(), tt.wantErr) {
				t.Fatalf("stderr %q does not contain %q", stderr.String(), tt.wantErr)
			}
		})
	}
}
