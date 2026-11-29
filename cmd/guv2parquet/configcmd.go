package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/ralforion/guv2parquet/internal/config"
	"github.com/ralforion/guv2parquet/internal/writer"
)

// errConfigCheck reports that config check found invalid files (already printed).
var errConfigCheck = errors.New("config check failed")

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Check layout configs, print the config JSON Schema",
	}
	cmd.AddCommand(newConfigCheckCmd(), newConfigSchemaCmd())
	return cmd
}

func newConfigCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check FILE...",
		Short: "Check config files against the schema and the config rules, without a workbook",
		Long: "Check config files against the schema and the config rules, without a workbook.\n" +
			"convert, inspect and validate run the same check on --config before they read anything.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigCheck(cmd.OutOrStdout(), args)
		},
	}
}

// runConfigCheck prints "ok" or the problems of every file.
func runConfigCheck(out io.Writer, paths []string) error {
	failed := 0
	for _, p := range paths {
		if _, err := config.Load(p); err != nil {
			failed++
			fmt.Fprintf(out, "FAIL %v\n", err)
			continue
		}
		fmt.Fprintf(out, "ok   %s\n", p)
	}
	if failed > 0 {
		return fmt.Errorf("%w: %d of %d files invalid", errConfigCheck, failed, len(paths))
	}
	return nil
}

func newConfigSchemaCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema of the config (for editor validation and completion)",
		Long: "Print the JSON Schema (draft-07) of the layout config, or write it with --out.\n" +
			"Editors with YAML language support (e.g. VS Code + Red Hat YAML) validate and complete a config\n" +
			"whose first line is:  # yaml-language-server: $schema=guv2parquet.schema.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := config.SchemaJSON()
			if err != nil {
				return err
			}
			if out == "" {
				_, err := cmd.OutOrStdout().Write(data)
				return err
			}
			if err := writer.WriteFileAtomic(out, func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
				return fmt.Errorf("config schema: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", out)
			return nil
		},
	}
	cmd.Flags().StringVar(&out, "out", "", "write the schema to this file instead of stdout")
	return cmd
}
