package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// errNotImplemented is returned by commands whose pipeline is not built yet.
var errNotImplemented = errors.New("not implemented")

// commonOptions are the flags shared by all commands that read a workbook.
type commonOptions struct {
	in     string
	config string
	sheet  string
}

func (o *commonOptions) register(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&o.in, "in", "", "input .xlsx file (required)")
	f.StringVar(&o.config, "config", "", "optional YAML layout config (overrides auto-detection)")
	f.StringVar(&o.sheet, "sheet", "", "sheet name (default: first sheet or config)")
	_ = cmd.MarkFlagRequired("in")
}

type convertOptions struct {
	commonOptions
	out      string
	period   string
	scenario string
	report   string
	csv      string
	strict   bool
}

type inspectOptions struct {
	commonOptions
	writeConfig string
}

type validateOptions struct {
	commonOptions
	report string
	strict bool
}

// run executes the CLI with args and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	root := newRootCmd()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.Execute(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "guv2parquet",
		Short:         "Convert a hierarchical GuV Excel sheet into flat Parquet for Dremio",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newConvertCmd(), newInspectCmd(), newValidateCmd())
	return root
}

func newConvertCmd() *cobra.Command {
	var o convertOptions
	cmd := &cobra.Command{
		Use:   "convert",
		Short: "Convert a GuV workbook to Parquet",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runConvert(cmd, &o)
		},
	}
	o.register(cmd)
	f := cmd.Flags()
	f.StringVar(&o.out, "out", "", "output .parquet file (required)")
	f.StringVar(&o.period, "period", "", "reporting period date, e.g. 2026-10-31")
	f.StringVar(&o.scenario, "scenario", "ACT", "scenario: ACT, PLAN, FC")
	f.StringVar(&o.report, "report", "", "write validation report CSV to this path")
	f.StringVar(&o.csv, "csv", "", "also write records as CSV (debugging)")
	f.BoolVar(&o.strict, "strict", false, "exit non-zero on validation errors")
	_ = cmd.MarkFlagRequired("out")
	return cmd
}

func newInspectCmd() *cobra.Command {
	var o inspectOptions
	cmd := &cobra.Command{
		Use:   "inspect",
		Short: "Print the detected layout and the first parsed rows",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runInspect(cmd, &o)
		},
	}
	o.register(cmd)
	cmd.Flags().StringVar(&o.writeConfig, "write-config", "", "write the detected layout as YAML config to this path")
	return cmd
}

func newValidateCmd() *cobra.Command {
	var o validateOptions
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Run the validation checks only, without writing output",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runValidate(cmd, &o)
		},
	}
	o.register(cmd)
	f := cmd.Flags()
	f.StringVar(&o.report, "report", "", "write validation report CSV to this path")
	f.BoolVar(&o.strict, "strict", false, "exit non-zero on validation errors")
	return cmd
}

func runConvert(_ *cobra.Command, _ *convertOptions) error {
	return fmt.Errorf("convert: %w", errNotImplemented)
}

func runInspect(_ *cobra.Command, _ *inspectOptions) error {
	return fmt.Errorf("inspect: %w", errNotImplemented)
}

func runValidate(_ *cobra.Command, _ *validateOptions) error {
	return fmt.Errorf("validate: %w", errNotImplemented)
}
