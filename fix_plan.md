# fix_plan — guv2parquet

Ordered task list for the Ralph loop. One item per iteration. `[ ]` open, `[x]` done.

## M0 Setup
- [x] Module and directory layout already exist (`go.mod`, `cmd/`, `internal/*`): run `go mod tidy` once code imports the deps; add Makefile (`build`, `test`, `lint`), `.gitignore` (incl. `testdata/private/`, `out/`) — `doc.go` per package; tidy moved to next item (no imports yet)
- [x] `cmd/guv2parquet` with cobra: commands `convert`, `inspect`, `validate` (stubs only allowed here, returning "not implemented" errors with tests); run `go mod tidy` (deps become direct)

## M1 Excel reading
- [ ] `internal/excel`: load workbook via excelize; per cell: cached value, formula, type, style (bold, fill colour, borders, indent), comment; merged ranges
- [ ] `internal/layout`: auto-detect header row, code column, text column, value columns; parse header `Name (PC 1000)` → entity_code/entity_name; classify column_type (`entity`/`elimination`/`consolidated`)
- [ ] `inspect` prints detected layout + first rows; test against `testdata/GuV_Beispiel.xlsx`

## M2 Hierarchy
- [ ] `internal/hierarchy`: parse/normalise codes (`1.` → `1`, `1.1`), stack-based tree up to 4 levels, parent gaps (virtual parent + warning), duplicate codes (error)
- [ ] Formula analysis (entity columns only, never `Gesamt`): parse `+`/`-`/`SUM()` references → classify row as aggregate (refs own children), calc_total (refs other level-1 rows), leaf (constant)
- [ ] Calc-total definitions → components with signs (PLAN §4.5); golden: 14 components for the test file
- [ ] Footer-total recognition (PLAN §4.3) with synthetic fixture generated in Go
- [ ] Value-search fallback for calc totals without formulas (PLAN §4.5 step 3) with synthetic fixture

## M3 Flatten
- [ ] `internal/model.Record` with all columns of PLAN §2.2 incl. `grouping_lvl1..4`, `grouping_id`, `record_type`, `comp_*`
- [ ] `internal/flatten`: tree × entities → `value` rows + `calc_component` rows; golden: 162 + 14 rows
- [ ] Golden CSV test for the test file (`testdata/golden/GuV_Beispiel.csv`, `-update` flag)

## M4 Parquet
- [ ] `internal/writer`: parquet-go, Snappy, flat schema only, timestamps in millis, no unsigned ints
- [ ] Round-trip test (write → read → compare) and `convert` end-to-end test on the test file

## M5 Validation
- [ ] All checks of PLAN §6; golden: 0 rollup deviations, 0 calc-total deviations, 1 warning (Konzernumlagen not netting to 0)
- [ ] `--report` (CSV) and `--strict` exit code

## M6 Manual corrections
- [ ] `is_manual` detection (constant among formulas, fill colour, comment) with synthetic fixture

## M7 Polish
- [ ] Optional YAML config (PLAN §4.1): load, override auto-detection; `inspect --write-config`
- [ ] README with usage + Dremio views/queries from PLAN §8

## Open questions
