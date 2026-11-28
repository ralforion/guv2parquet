// Package hierarchy parses position codes ("2.1.3 Text"), builds the
// stack-based tree of up to four levels and classifies nodes as leaf, aggregate,
// calc_total or grand_total (PLAN §4.2, §4.3, §4.5).
package hierarchy
