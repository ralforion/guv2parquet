# fix_plan — guv2parquet

Ordered task list for the Ralph loop. One item per iteration. `[ ]` open, `[x]` done.

## M0 Setup
- [x] Module and directory layout already exist (`go.mod`, `cmd/`, `internal/*`): run `go mod tidy` once code imports the deps; add Makefile (`build`, `test`, `lint`), `.gitignore` (incl. `testdata/private/`, `out/`) — `doc.go` per package; tidy moved to next item (no imports yet)
- [x] `cmd/guv2parquet` with cobra: commands `convert`, `inspect`, `validate` (stubs only allowed here, returning "not implemented" errors with tests); run `go mod tidy` (deps become direct)

## M1 Excel reading
- [x] `internal/excel`: load workbook via excelize; per cell: cached value, formula, type, style (bold, fill colour, borders, indent), comment; merged ranges
- [x] `internal/layout`: auto-detect header row, code column, text column, value columns; parse header `Name (PC 1000)` → entity_code/entity_name; classify column_type (`entity`/`elimination`/`consolidated`)
- [x] `inspect` prints detected layout + first rows; test against `testdata/GuV_Beispiel.xlsx`

## M2 Hierarchy
- [x] `internal/hierarchy`: parse/normalise codes (`1.` → `1`, `1.1`), stack-based tree up to 4 levels, parent gaps (virtual parent + warning), duplicate codes (error)
- [x] Code formats beyond numeric (PLAN §9.1): Roman numerals and letters per segment (`I.`, `A.`, `2.1.a`), letter/Roman ambiguity resolved by previous sibling, warning if unresolved
- [x] "davon" rows (PLAN §9.9): `skip_rows_regex` default `^(davon|nachrichtlich)` → thereof node one level below its position; below level 4 → warning + skip; synthetic fixture
- [x] Formula analysis (entity columns only, never `Gesamt`): parse `+`/`-`/`SUM()` references → classify row as aggregate (refs own children), calc_total (refs other level-1 rows), leaf (constant); numbered calc totals 3,7,9,11,13,15 are level-1 leaves until then (update `TestBuildReferenceWorkbook`)
- [x] Calc-total definitions → components with signs (PLAN §4.5); golden: 14 components for the test file — build from `Node.Formulas[].Terms/Nodes` (consensus across entity columns), `calc_formula` text like `[EBITDA] - [6]`
- [x] Footer-total recognition (PLAN §4.3) with synthetic fixture generated in Go
- [x] Value-search fallback for calc totals without formulas (PLAN §4.5 step 3) with synthetic fixture — runs where `Node.Calc == nil` (today: warning "no definition derivable"), sets `SourceValueSearch`
- [x] `inspect` prints the hierarchy (PLAN §4.3 step 7, §4.5): nodes with type/total_position, `Tree.Decisions` for unnumbered rows with signals, calc definitions with source, tree warnings

## M3 Flatten
- [x] `internal/model.Record` with all columns of PLAN §2.2 incl. `grouping_lvl1..4`, `grouping_id`, `record_type` (`value`/`calc_component`/`thereof`), `comp_*`; `value` DECIMAL(38,4): parse the cached value *text* exactly (no float64 detour), round half away from zero to 4 decimals (PLAN §2.2)
- [x] Cell → `value`/`value_raw` (PLAN §4.4): numbers via `model.ParseDecimal`; formatted text `1.234,56`, `(1.234)` → negative, `-`/`–` → NULL (0 via option), `n/a` text and Excel errors → NULL + `value_raw`; empty → NULL
- [x] `internal/flatten`: tree × entities → `value` rows + `calc_component` rows + `thereof` rows; golden: 162 + 14 rows
- [x] Golden CSV test for the test file (`testdata/golden/GuV_Beispiel.csv`, `-update` flag)

## M4 Parquet
- [x] `internal/writer`: parquet-go, Snappy, flat schema only, timestamps in millis, no unsigned ints, `value` as DECIMAL(38,4) (FIXED_LEN_BYTE_ARRAY(16), scale 4)
- [x] Round-trip test (write → read → compare) and `convert` end-to-end test on the test file

## M5 Validation
- [x] All checks of PLAN §6 (thereof rows excluded from rollup/calc checks); golden: 0 rollup deviations, 0 calc-total deviations, 1 warning (Konzernumlagen not netting to 0); + column-total (horizontal sum) check, warnings only (user request)
- [x] `--report` (CSV of `validate.Report`) and `--strict` exit code (errors only) for `convert` and `validate`; `validate` command runs the pipeline without writing (convert already logs findings) (both reject the flags with "not implemented" until then; `validate` is still a stub)

## M6 Manual corrections
- [x] `is_manual` detection (constant among formulas, fill colour, comment) with synthetic fixture

## M7 Polish
- [x] Optional YAML config (PLAN §4.1): load, override auto-detection; `inspect --write-config`; wire `--config` into inspect/convert/validate
- [ ] `hierarchy.code_regex` (PLAN §4.1, §9.1): custom code pattern — groups = code segments, last group = text; replaces the built-in code parser when set
- [ ] `data.skip_hidden` (PLAN §4.4): hidden rows / columns are skipped (default: included)
- [ ] README with usage + Dremio views/queries from PLAN §8 (incl. `guv_thereof`)

## Open questions
- JSON Schema for the config (PLAN §4.1 mentions `github.com/invopop/jsonschema`, M7): adding that library needs your OK — or skip it?
Decided 2026-11-28 (see PLAN §9): value DECIMAL(38,4) · "davon" rows kept as `record_type = thereof` · Roman/letter codes supported · one sheet per run.
