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
- [x] `hierarchy.code_regex` (PLAN §4.1, §9.1): custom code pattern — groups = code segments, last group = text; replaces the built-in code parser when set
- [x] `data.skip_hidden` (PLAN §4.4): hidden rows / columns are skipped (default: included)
- [x] README with usage + Dremio views/queries from PLAN §8 (incl. `guv_thereof`) — queries verified with DuckDB; README config example parsed by a test

## Spec gaps found while writing the README (PLAN items no task covered yet)
- [x] `configs/example-layout.yaml` (PLAN §3, M0): commented example config, parsed by a test — converting the reference file with it reproduces the golden CSV byte for byte
- [x] CI (PLAN M0): GitHub Actions workflow running `go build`, `go vet`, `go test` (+ golangci-lint with a Go-1.26-capable version) — `.github/workflows/ci.yml`: gofmt, build, vet, test, golangci-lint v2.15.0, cross-compile 5 targets, smoke test
- [x] DuckDB (user request): README section with views + queries; `scripts/duckdb-check.sql` / `make check-parquet` checks any output file independently; Go test with golden facts via the DuckDB CLI (CI installs v1.5.6, `DUCKDB_REQUIRED=1`)
- [x] `data.last_row` marker text (PLAN §4.1 "stop at marker text"): e.g. `last_row_marker: '^Quelle'` ends the data area
- [x] Depth from indent / leading spaces for sheets without numbering (PLAN §4.2 fallback, `label.depth_from: code | indent | spaces`)
- [x] Footer options (PLAN §4.3 steps 3, 6): `sort_order` at the footer row (configurable), and Σ children for captions without values and without footer (behind an option)
- [x] Per-node `sign` override in the config (PLAN §6 "sign conventions", §9.5): expenses shown positive but subtracted
- [x] Batch (PLAN §7): `--in` glob, one Parquet per file, or `--merge` into one file
- [x] Real-file smoke test (PLAN §11): `go test` converts and validates every workbook in the gitignored `testdata/private/` when present (skipped otherwise); never commits or prints customer data
- [x] Config JSON Schema (PLAN §4.1, M7): generated from the config structs without a new library, `configs/guv2parquet.schema.json` for editors, every config checked against it before use (all problems with line, typo suggestions); `config check`, `config schema`

## Code review 2026-11-29 (at 5d03ee6, v0.2.0)
- [x] #1 Amounts stored as text count as values in layout detection (`model.LooksNumeric`, shared with the value parser) — a text column or a text final total was dropped with 0 warnings
- [x] #2 `inspect --config … --write-config` keeps the config's options (signs, unit_factor, locale, …) and writes definitions in sheet terms (`Component.SheetSign`)
- [x] #3 Batch inputs are named by their path below the common folder (`oct/GuV.xlsx`) in `source_file`, outputs and reports — `--merge` of same-named files was indistinguishable
- [x] #4 SQL (check script, README, PLAN §8) keeps keys and joins inside a report (`source_file, source_sheet, period, scenario`; `report_key` in the views)
- [x] #5 Value search: running-total branch shares the 3^MaxSections budget, candidates generated lazily (`eachCombo`) — 2^n were materialised
- [x] #6 Computed sums beyond DECIMAL(38,4) are an overflow error (NULL), never wrapped or a panic (`Decimal.InRange`, `Bytes16` ok)
- [x] #7 Config definitions and sign overrides match custom (`code_regex`) codes directly (`codeMatches`)
- [x] #8 Outputs never overwrite each other, the workbook or the config (`checkPaths`, before anything is read or written)
- [x] #9 A SUM range over an unlabelled, non-empty cell is no plain sum (no silently incomplete formula definition)
- [x] #10 Sheet storage follows the stored cells, not `<dimension>` (sparse rows)

## Follow-up review 2026-11-29 (at 94686b0)
- [x] R1 The frozen config selects the sheet that was inspected (`sheet_index` only while it still selects it; `--sheet` wins)
- [x] R2 Hierarchy heuristics (footer value check, value search) read text amounts like the output (`hierarchy.amount`, `Options.Locale` from `values.locale`)
- [x] R3 `calc_totals: []` / `fill_colors: []` survive a frozen config (`config.OptionalList`: unset = defaults, `[]` = none)
- [x] R4 Code references: exact match first, case-insensitive only when unique, else an error (`resolveCode`; `A.` and `a.` are two positions)
- [x] R5 Output collision check resolves symlinks in existing parent directories (`resolvePath`)
- [x] R6 Footer formula evidence only skips verified-empty rows of a SUM range (sheet passed to the builder)

## Third review 2026-11-29 (at ae3f032)
- [x] S1 Output paths resolve symlinks component by component, before ".." applies (`resolvePath`): base/link/../x is the link target's parent
- [x] S2 Hierarchy heuristics read dashes as the output does (`hierarchy.Amounts`: locale + dash_as_zero); a labelled row of dashes is a data row in layout detection
- [x] S3 Configured definition targets resolve against the whole tree when typing components (`refIsConfigured`); footer text codes likewise (`findSection`)

## Fourth review 2026-11-29 (at 55f8cf8)
- [x] U1 `resolvePath` walks on past missing components (to be created as plain directories), so a later ".." back into existing directories still resolves their symlinks
- [x] U2 Windows: paths made absolute with GetFullPathName (`absPath`: root-relative `\x`, drive-relative `C:x`, lexical `..` as Win32 does); `TestWindowsPaths` + a windows-latest CI job

## Open questions
Decided 2026-11-29: JSON Schema for the config — yes, without a new library (generated from the structs, checked before every use; PLAN §4.1).
Decided 2026-11-29: release via goreleaser + tag `v0.1.0` — yes (`.goreleaser.yaml`, `.github/workflows/release.yml`, `--version`).
Decided 2026-11-28 (see PLAN §9): value DECIMAL(38,4) · "davon" rows kept as `record_type = thereof` · Roman/letter codes supported · one sheet per run.

RALPH_DONE
