# CLAUDE.md — guv2parquet

Go CLI: hierarchical GuV Excel → flat Parquet for Dremio. Spec: `design/PLAN.md`. Task list: `fix_plan.md`.

## Commands
- Build: `go build ./...`
- Check: `go vet ./...`
- Test: `go test ./...` (update golden files: `UPDATE_GOLDEN=1 go test ./...`, or `go test ./<pkg> -update` for one package)
- Run: `go run ./cmd/guv2parquet convert --in testdata/GuV_Beispiel.xlsx --out out/guv.parquet`

## Conventions
- Go ≥ 1.24, stdlib `log/slog`, errors wrapped with `%w`, no panics in library code.
- Libraries: `github.com/xuri/excelize/v2`, `github.com/parquet-go/parquet-go`, `gopkg.in/yaml.v3`, `github.com/spf13/cobra`. Ask (via fix_plan "Open questions") before adding others.
- Packages under `internal/` as in PLAN §3. Table-driven tests next to the code.
- Synthetic test workbooks are generated in Go tests with excelize — never commit real customer data.
- Read cached cell values; analyse formulas only in entity columns, never in the `Gesamt` column.

## Learnings
- `go vet`/`go test ./...` exit 1 when no package exists → every `internal/*` keeps a `doc.go`.
- GNU make predefines `LINT`; Makefile uses `GOLANGCI`. golangci-lint is pinned to v2.15.0 and run via `go run` (Makefile + CI) — old builds (1.57/go1.22) cannot load go1.26 export data. Config: `.golangci.yml` (v2, std-error-handling preset).
- `go mod tidy` drops unimported deps; re-add with the cached versions: `go get github.com/xuri/excelize/v2@v2.11.1 github.com/parquet-go/parquet-go@v0.32.1 gopkg.in/yaml.v3@v3.0.1`.
- excelize fixtures: `SetCellValue` drops a formula → set the cached value first, then `SetCellFormula` (stores `t="str"`; `excel.kindOf` treats numeric text as number).
- `excel.Style.FontColor` of default cells is the resolved theme colour `000000`, not ""; the reference file fills calc-total rows `FFF2CC`, inputs have font `0000FF`.
- `layout` counts only string cells as position codes (numeric-typed codes would collide with values); test fixtures via `buildSheet(t, [][]any{...})` with `fx{v, f}` for formula cells.
- `go test ./... -update` fails in packages that don't define `-update` → golden helpers also honour `UPDATE_GOLDEN=1` (see `cmd/guv2parquet/inspect_test.go`).
- `hierarchy.BuildRows([]Row, opts)` is the testable core of `Build`; in tests `rows("2.1;Text", "EBIT")` makes split (`code;text`) or combined rows from A2 down.
- hierarchy tests with real cells: `loadGrid(t, [][]any{...})` (formula_test.go) returns sheet + detected layout; `Build` = `BuildRows` + `analyzeFormulas`.
- `Row.Ref` (warnings, decisions) is the *code* cell (`A7`) even when the label text sits in column B; footer values come from `Node.ValueRow()`.
- parquet-go v0.32: `decimal(4:38)` on `*[16]byte` = optional FIXED_LEN_BYTE_ARRAY(16); `LogicalType` is a union → type-switch `lt.Value` on `*format.DecimalType` etc.; `parquet.SchemaOf` panics on bad tags (`model.TestSchema` catches it).
- DuckDB is the independent reader: `make check-parquet FILE=…` (scripts/duckdb-check.sql, `-bail` → exit 1 on a failed check); `TestDuckDBIndependentReader` skips without the CLI unless `DUCKDB_REQUIRED=1` (set in CI).
- parquet-go v0.32.1 writes `time.Time` fields tagged `date` wrongly (2026-10-31 → -361037824 days) → `Record.Period` is `*int32` days via `model.Date`; always check new logical types with DuckDB/pyarrow, a parquet-go round trip alone can hide such bugs.
- `cmd/guv2parquet`: `now` is the load_ts clock (tests use `fixClock`); `convert --csv` output equals the golden CSV except `currency`.
- Release: goreleaser v2.20.3 via `go run` (`make release-check`, `make release-snapshot` → `dist/`); its module needs go ≥ 1.27.4, the go command switches toolchains automatically (GOTOOLCHAIN=auto). Archive version has no `v` (`{{ .Version }}` = 0.1.0); `go install …@v0.1.0` reports `v0.1.0` from build info. `go run` embeds no VCS info → `--version` = `dev`; check with `make build`.
- Config schema: `internal/config/schema.go` generates it from the structs; every YAML path needs an entry in `fields` (build fails otherwise), new types with `UnmarshalYAML` need `customSchemas`. `Parse` runs `CheckSchema` first, so schema-level errors read `line N: path: …`, not yaml.v3's `field x not found`. Refresh `configs/guv2parquet.schema.json` with `UPDATE_GOLDEN=1 go test ./internal/config`. JSON Schema patterns must be valid in both Go RE2 and ECMA-262 (no `(?P<…>)`, no `(?i)`).
- excelize `GetRows` includes formula cells without cached value (`val != "" || F != nil`), so the sheet extent never needs `<dimension>` (which can claim A1:Z1000 for 4 cells); `Sheet.cells` rows are ragged, `Cell()` returns empty cells beyond them.
- "Is this text an amount" lives in `model` (`NormalizeNumber`, `LooksNumeric`, `IsDash`), shared by `layout` detection and the `flatten` value parser — keep them in step. The hierarchy's value heuristics (value search, footer value checks) still use `Cell.Number()` only.
- `Decimal.Add` can leave DECIMAL(38,4): check `InRange` before encoding computed values; `Bytes16` returns ok=false, `Ptr16` nil out of range.
- `config.FromDetected(base, …)` starts from the config in use; definitions come from `Component.SheetSign` (sheet terms) — `Sign` is output terms after `applySigns`.
- CLI paths: `batchNames` (path below the inputs' common folder) for source_file / outputs / reports; every command calls `checkPaths(reads, writes)` before reading anything. End-to-end regressions of the 2026-11-29 review: `cmd/guv2parquet/regression_test.go`.
- Hierarchy heuristics read amounts via `opts.Amounts.of(cell)` (cached number, text amount, dash = 0 with dash_as_zero — as the output), never `Cell.Number()` alone; `Build` passes the sheet to the row builder (`buildRows`), `BuildRows` (tests) has none.
- Code references (config definitions, signs, footer texts) go through `resolveCode`: exact match wins, case-insensitive only when unique, else `ErrAmbiguousCode`. Always resolve against the whole tree (then check membership), never a sub-list: the case-insensitive fallback would match there.
- Config lists where `[]` differs from unset (`calc_totals`, `fill_colors`) are `config.OptionalList` (`IsZero` = nil, so yaml omitempty keeps `[]`).
- Paths: on POSIX never `filepath.Abs`/`Clean`/`Join` before resolving symlinks — they cancel `link/..` lexically, the OS climbs from the link target (`resolvePath` walks every component, also past missing ones). Windows is the opposite: Win32 normalises `..` lexically and `\x` / `C:x` are root-/drive-relative, so `absPath` uses `filepath.Abs` there (`paths_windows_test.go`, CI job `windows`). In tests build such paths by string, not `filepath.Join`.
