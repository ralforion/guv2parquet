// Command guv2parquet converts a hierarchical GuV (P&L) Excel sheet into a flat,
// hierarchy-aware Parquet file for Dremio. See design/PLAN.md.
package main

import (
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
