package main

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// commonOptions are the flags shared by all commands that read a workbook.
type commonOptions struct {
	in     string
	config string
	sheet  string
}

func (o *commonOptions) register(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&o.in, "in", "", "input .xlsx file, or a glob like \"input/*.xlsx\" (convert, validate) (required)")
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
	merge    bool
}

type inspectOptions struct {
	commonOptions
	writeConfig string
	rows        int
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
		Use:           programName,
		Short:         "Convert a hierarchical GuV Excel sheet into flat Parquet for Dremio",
		Version:       versionText(),
		SilenceUsage:  true,
		SilenceErrors: true,
		// every run starts with the banner, on stderr: a log then says which
		// build wrote it, and stdout (inspect, config schema) stays as it was
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			switch cmd.Name() {
			case "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
				return // help shows the banner itself; completion output is read by the shell
			}
			fmt.Fprintln(cmd.ErrOrStderr(), banner())
		},
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.SetHelpTemplate(banner() + "\n\n" + root.HelpTemplate())
	root.AddCommand(newConvertCmd(), newInspectCmd(), newValidateCmd(), newConfigCmd())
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
	f.BoolVar(&o.merge, "merge", false, "with a glob for --in: write all inputs into the one --out file")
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
	cmd.Flags().IntVar(&o.rows, "rows", 20, "number of data rows to print (0 = all)")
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
