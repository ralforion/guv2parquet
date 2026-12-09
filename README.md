# guv2parquet

Go CLI that turns a hierarchical **GuV (P&L) Excel sheet** — one column per company or profit center, rows = SAP report positions up to 4 levels, calculated totals, manual corrections — into one **flat, hierarchy-aware Parquet file** for Dremio.

Every position × value column becomes one row with its full path (`lvl1`..`lvl4`) and SQL `GROUPING()` flags, so Dremio can filter details, subtotals and calculated totals without knowing the sheet. The definitions of calculated totals (EBITDA = …) travel in the same file. Specification: [`design/PLAN.md`](design/PLAN.md).

## Install

Static binaries for Linux, macOS and Windows (each amd64 and arm64) are attached to each [GitHub release](https://github.com/ralforion/guv2parquet/releases); each archive also holds this README, `LICENSE`, `THIRD-PARTY-NOTICES.md`, `configs/example-layout.yaml`, `configs/schema-tapete.yaml`, the config schema `configs/guv2parquet.schema.json` and `scripts/duckdb-check.sql`.

```bash
gh release download v0.1.0 -R ralforion/guv2parquet -p '*darwin_arm64.tar.gz'   # or linux_amd64, windows_amd64.zip, …
tar -xzf guv2parquet_*_darwin_arm64.tar.gz && ./guv2parquet --version
```

The repository is private: `gh` needs to be logged in; `go install github.com/ralforion/guv2parquet/cmd/guv2parquet@v0.1.0` works with `GOPRIVATE=github.com/ralforion/*` and git access. On macOS, a binary downloaded with a browser is quarantined by Gatekeeper — `xattr -d com.apple.quarantine guv2parquet` (`gh` downloads are not).

## Build

Go ≥ 1.24, no CGO.

```bash
make build            # → bin/guv2parquet  (CGO_ENABLED=0, static)
make test             # go test ./...
make lint             # gofmt + go vet + golangci-lint (pinned; GOLANGCI=0 skips it)
```

## Quick start

```bash
guv2parquet inspect  --in GuV.xlsx                      # what was detected?
guv2parquet convert  --in GuV.xlsx --out out/guv.parquet --period 2026-10-31 --scenario ACT
guv2parquet validate --in GuV.xlsx --report out/report.csv --strict
```

On the reference file `testdata/GuV_Beispiel.xlsx`:

```
$ guv2parquet convert --in testdata/GuV_Beispiel.xlsx --out out/guv.parquet --period 2026-10-31 --report out/report.csv
guv2parquet 0.4.1  (c) 2026, RALFORION d.o.o.
level=WARN msg="allocations should net to 0 in the group, but Gesamt = -920000.00" check=net_zero cell=H23 position="10. Konzernumlagen (CO)" entity=Gesamt expected=0.00 actual=-920000.00
wrote out/guv.parquet: 176 records (162 value, 14 calc_component, 0 thereof) from GuV_Beispiel.xlsx, sheet GuV
manual corrections: none detected
validation: 0 errors, 1 warnings (rollup 0, column_total 0, calc_total 0)
wrote out/report.csv (validation report, 1 findings)
```

Every run starts with the banner — name, version, copyright, as in qvd2parquet — on stderr, so a log says which build wrote it while stdout (`inspect`, `config schema`) stays the command's output. `--help` starts with it too; `--version` prints it plus the commit and build time.

## Commands

| Command | Flags | What it does |
|---|---|---|
| `convert` | `--in` (req., file or glob), `--out` (req.), `--config`, `--sheet`, `--period YYYY-MM-DD`, `--scenario` (default `ACT`), `--csv`, `--report`, `--strict`, `--merge` | Full pipeline; writes Parquet (Snappy, written atomically), optionally the records as CSV and the validation report |
| `inspect` | `--in` (req.), `--config`, `--sheet`, `--rows N` (default 20, 0 = all), `--write-config` | Prints layout, value columns, first data rows, hierarchy, the decision for every unnumbered row, calc-total definitions and warnings; `--write-config` freezes the detection as YAML, on top of `--config` (its signs, units, locale, … are kept) |
| `validate` | `--in` (req., file or glob), `--config`, `--sheet`, `--report`, `--strict` | Same pipeline and checks, writes nothing but the report |
| `config check FILE…` | | Checks config files against the schema and the config rules, without a workbook; exit code 1 if any is invalid |
| `config schema` | `--out` | Prints (or writes) the JSON Schema of the config, for editors |

**Batch:** `--in "input/*.xlsx"` converts every match (sorted; Excel lock files `~$…` are skipped) with one config and one `load_ts`: one Parquet per input into the `--out` directory (`--csv` likewise), or with `--merge` all records into the one `--out` file (`source_file` tells them apart). `--report` is then a directory with one `<input>.report.csv` each. Each input is named by its path below the inputs' common folder — `GuV_10.xlsx` for files in one folder, `oct/GuV.xlsx` and `nov/GuV.xlsx` for `--in "input/*/GuV.xlsx"` — in `source_file` and in the per-input output and report paths (`out/oct/GuV.parquet`), so files with the same name stay apart. Without `--merge` a broken file does not stop the others (exit code 1 at the end, the failed files listed); with `--merge` any failure — or a `--strict` error — writes nothing. A single `--in` file with an existing directory as `--out` writes `<dir>/<input>.parquet`. Before anything is read, every command checks that no file it writes (`--out`, `--csv`, `--report`, `--write-config`, per-input files) is another one it writes, the workbook or the config — compared resolved, case-insensitively on macOS/Windows, and via links.

```bash
guv2parquet convert --in "input/GuV_2026-*.xlsx" --out out/                          # out/GuV_2026-09.parquet, …
guv2parquet convert --in "input/GuV_2026-*.xlsx" --merge --out out/guv_2026.parquet  # one file
```

Exit code is 0 unless something fails. **Inconsistent sheets still convert**: all findings are logged on stderr (one structured line each) and summarised; with `--strict`, *errors* (not warnings) give exit code 1 and `convert` writes no output file (the `--report` is still written).

## What gets detected

Without a config everything is auto-detected (`inspect` shows it):

- **Layout** — header row, code and text column (one cell `2.1 Text` or two columns), data rows, value columns. Header `BU 1 Industrie (PC 1000)` → `entity_code = PC 1000`, `entity_name = BU 1 Industrie`. Column types: `Eliminierung`/`Konsolidierung`/`KapKo`/`SchuKo`/`A und E` → `consolidation` (consolidation entries), `Gesamt`/`Konzern`/`Total` → `corporate_group` (the group = entities + consolidation), `Summe` → `sum` (Σ entities), else `entity`. A column without code in the header row (`SUMME`, `KapKo`, `Gesamt-Konzern` below a row of company codes) is named — and classified — by its name row; empty spacer columns inside `value_cols` are left out.
- **Codes** — `1.` → `1`, `2.1.3`, Roman numerals and letters (`IV.`, `A.II`, `2.1.a`); a gap (`2.1.3` without `2.1`) creates a virtual parent with a warning; duplicates are errors. Other formats: `hierarchy.code_regex`.
- **Totals below their children** — `2.1`, `2.2`, `2.3`, then `2 Immaterielle Vermögensgegenstände`: the numbered row after its positions is their total (`aggregate`, `total_position = footer`, its own row's values and `sort_order`), no gap.
- **Aggregates vs. calculated totals** by their formulas in the entity columns (never the `Gesamt` column): `=C3+C4` sums its own children → `aggregate`; `=C8+C9+C12+C15` combines other level-1 rows → `calc_total`, whose signed components become `calc_component` rows. Without formulas (pasted values) the definition is found by **value search** across all entity columns (running total or ±combination of sections; ambiguous → warning).
- **Unnumbered rows** — configured calc totals (`Rohergebnis`, `EBITDA`, …), the grand total (`Jahresergebnis`), **totals at the end of a section** (`Summe 2.1`, `Total Materialaufwand`, `** Materialaufwand`, a `SUM()` over the section, or position + value check; the footer's values become the section's values), **"davon" rows** (`davon …`, `nachrichtlich …` → `record_type = thereof`, never part of a rollup) and **percentage rows** (`in %`, `in % vom Umsatz` → `record_type = ratio` below the position above them, `unit_factor` 1, never summed, their formulas not analysed).
- **Values** are read from Excel's cached values and stored as exact `DECIMAL(38,2)` — the cent, as Excel shows amounts (the cached text is parsed without a float detour and rounded half away from zero, like Excel `ROUND`: `1234.5600000000001` → `1234.56`, `2.005` → `2.01`). Cells with a percent format are stored as Excel shows them: `0.4524` formatted `0.00%` → `45.24`. Numbers stored as text (`1.234,56`, `(1.234)`, `1.234-`) are parsed, `-` → NULL, `#REF!` etc. → NULL + `value_raw` + error.
- **Manual corrections** (`is_manual`) — a constant among formulas in the same row (entity columns), a yellow/orange fill, or a cell comment.

## Several statements in one sheet (consolidation column reports)

A consolidation *Spaltenreport* ("Tapete") stacks balance sheet, P&L, KPIs and breakdowns in one sheet, each with its own numbering, and puts the companies, the holding sum, the consolidation columns (KapKo, SchuKo, A und E, Sonstiges) and the group side by side (group = companies + consolidation columns). `statements` in the config names the blocks by their rows; codes, calc-total definitions and keys then resolve within each block, and the `statement` column tells them apart in one Parquet file:

```yaml
header:
  entity_code_row: 7          # Buchungskreis
  entity_name_row: 8          # names; SUMME, KapKo, … have no code: the name is the entity_code
  entity_code_check_row: 1    # optional: the codes again elsewhere, a different one is a warning
  group_rows: [2, 3]          # "Teilkonzern Nord = 1" → entity_groups = "Teilkonzern Nord"
data:
  label: {mode: split, code_col: A, text_col: B}
  value_cols: "D:"            # from D on …
columns:
  end_at: Gesamt-Konzern      # … up to the group column, wherever it is (the prior-year column after it is not read)
statements:
  - name: Bilanz
    first_row: 10             # last_row: default the row before the next statement
    hierarchy:                # these keys replace the top-level hierarchy keys for this block
      calc_total_definitions:
        "5": ["+2", "+3", "+4"]                     # 5 Anlagevermögen, a flat sum of level-1 rows
  - name: GuV
    first_row: 167
    hierarchy:
      calc_total_definitions:
        "27": ["+10", "-8"]                         # EBITDA
        Bereinigungen: []                           # an input line: a calc total without definition
        bereinigtes EBITDA: ["+27", "+Bereinigungen"]
```

[`configs/schema-tapete.yaml`](configs/schema-tapete.yaml) is the full config for such a report (5 statements: Bilanz, GuV with KPIs, two breakdowns, Zusatzangaben). Totals that are values, not formulas, need their definitions in the config; the `calc_total` check then reports every company where a definition does not match the sheet.

## Output: one flat Parquet file

One row per *(position × value column)* (`record_type = value`), one per "davon" row × column (`thereof`), one per percentage row × column (`ratio`) and one per component of every calculated total (`calc_component`). Columns (see PLAN §2.2 for all 45):

| Column | Meaning |
|---|---|
| `statement` | block of the sheet (`Bilanz`, `GuV`, … from `statements`); NULL without |
| `lvl1`..`lvl4`, `lvl1_code`..`lvl4_code` | path of the position: full label (`2.1 Roh-, Hilfs- …`) and stable code (`2.1`); deeper levels NULL |
| `position_code`, `position_name`, `depth`, `node_type`, `is_leaf` | the position itself; `node_type` = `leaf` / `aggregate` / `calc_total` / `grand_total` / `thereof` / `ratio` |
| `grouping_lvl1`..`grouping_lvl4`, `grouping_id` | SQL `GROUPING` semantics: `1` = level rolled up in this row; `grouping_id` = bitmask: `0` detail (also ragged leaves), `1`/`3`/`7` subtotal at level 3/2/1 (calc totals: `7`), `15` grand total |
| `sort_order`, `total_position` | Excel row of the caption; `header`/`footer` = where an aggregate's values come from |
| `record_type`, `calc_formula`, `calc_source`, `comp_*` | `value` / `calc_component` / `thereof` / `ratio`; readable definition `[EBITDA] - [6]`, source `formula` / `value_search` / `config`, components (`comp_seq`, `comp_type` `section`/`calc_total`, `comp_code`, `comp_sign` ±1) |
| `entity_code`, `entity_name`, `column_type`, `entity_groups` | value column (NULL on `calc_component` rows); `column_type` = `entity` / `sum` (Σ entities) / `consolidation` (KapKo, SchuKo, A und E, IC elimination) / `corporate_group` (entities + consolidation); `entity_groups` = the entity's groups from `header.group_rows`, `;`-separated, NULL for none |
| `value`, `value_raw` | `DECIMAL(38,2)` as displayed (see `unit_factor`; percent-formatted cells in percent), NULL for empty cells; original text when not cleanly numeric |
| `unit_factor`, `currency`, `period`, `scenario` | metadata (`period` is a DATE) |
| `is_formula`, `formula`, `is_manual`, `source_file`, `source_sheet`, `source_cell`, `load_ts` | audit trail — every number is traceable to its cell; `load_ts` is TIMESTAMP(MILLIS, UTC) |

Flat schema, Snappy, one row group, no unsigned ints, no nanosecond timestamps — Dremio-friendly. `--csv` writes the same columns as CSV.

## Dremio

Put the files in a Dremio source (S3/MinIO/ADLS/NAS), one folder per scenario/period (or Hive-style `period=2026-10/scenario=ACT/`), promote the folder as dataset `guv`, then create views so BI users only see fact rows:

```sql
-- One report = one sheet of one workbook for a period and scenario; a folder
-- holds many (months, scenarios, --merge files). report_key keeps every join
-- and sum inside one report; statement (Bilanz, GuV, … of one sheet) every
-- position path.
CREATE VIEW guv_rows             AS SELECT *, source_file || '|' || source_sheet || '|' || COALESCE(CAST(period AS VARCHAR), '') || '|' || scenario AS report_key
  FROM guv;
CREATE VIEW guv_values           AS SELECT * FROM guv_rows WHERE record_type = 'value';
CREATE VIEW guv_thereof          AS SELECT * FROM guv_rows WHERE record_type = 'thereof';
CREATE VIEW guv_ratio            AS SELECT * FROM guv_rows WHERE record_type = 'ratio';
CREATE VIEW guv_calc_definitions AS
  SELECT report_key, source_file, period, scenario, statement, lvl1 AS calc_total, comp_seq, comp_type, comp_code, comp_sign, calc_source
  FROM guv_rows WHERE record_type = 'calc_component';
```

Queries (verified on the reference output, and on a merged file of two reports — `TestDuckDBMergedReports`):

```sql
-- Level-1 aggregates and calc totals per entity
SELECT period, scenario, lvl1, entity_code, value
FROM guv_values
WHERE grouping_lvl1 = 0 AND grouping_lvl2 = 1      -- or: grouping_id = 7
ORDER BY report_key, sort_order;

-- Level-2 subtotals only
SELECT period, lvl1, lvl2, entity_code, value FROM guv_values WHERE grouping_id = 3;

-- Details only (for own rollups) — includes ragged leaves at level 1/2/3.
-- Summed per report and entity they give the net result (reference file, Gesamt: 1,396,500).
SELECT * FROM guv_values WHERE grouping_id = 0;

-- Share of each level-2 position in its level-1 parent (%)
SELECT c.period, c.lvl1, c.lvl2, c.entity_code, (c.value / p.value) * 100 AS pct_of_parent
FROM guv_values c
JOIN guv_values p
  ON p.report_key = c.report_key AND p.statement IS NOT DISTINCT FROM c.statement
 AND p.entity_code = c.entity_code AND p.lvl1 = c.lvl1 AND p.grouping_id = 7
WHERE c.lvl2 IS NOT NULL AND c.grouping_lvl2 = 0 AND c.lvl3 IS NULL;

-- Which sections / totals feed each calculated total
SELECT * FROM guv_calc_definitions ORDER BY report_key, calc_total, comp_seq;

-- Recompute calculated totals from their definition and compare with the sheet
SELECT t.period, t.scenario, t.source_file, t.statement, t.entity_code, t.lvl1 AS calc_total, t.value AS sheet_value,
       SUM(d.comp_sign * g.value) AS recomputed
FROM guv_values t
JOIN guv_calc_definitions d ON d.report_key = t.report_key AND d.statement IS NOT DISTINCT FROM t.statement AND d.calc_total = t.lvl1
JOIN guv_values g
  ON g.report_key = t.report_key
 AND g.statement IS NOT DISTINCT FROM t.statement
 AND g.entity_code = t.entity_code
 AND g.lvl2 IS NULL                                     -- level-1 row (section or calc total)
 AND (   (d.comp_type = 'section'    AND g.lvl1_code = d.comp_code)
      OR (d.comp_type = 'calc_total' AND g.lvl1      = d.comp_code))
WHERE t.node_type = 'calc_total'
GROUP BY t.report_key, t.period, t.scenario, t.source_file, t.statement, t.entity_code, t.lvl1, t.value;

-- "davon" rows and percentages (never part of the sums above)
SELECT lvl1, lvl2, lvl3, entity_code, value FROM guv_thereof;
SELECT statement, lvl1, lvl2, entity_code, value FROM guv_ratio;

-- a subgroup (header.group_rows) per position
SELECT statement, lvl1, sum(value) FROM guv_values
WHERE grouping_id = 7 AND ';' || entity_groups || ';' LIKE '%;Teilkonzern Nord;%'
GROUP BY ALL;

-- All manual corrections
SELECT source_cell, position_code, position_name, entity_code, value
FROM guv_values WHERE is_manual;
```

## DuckDB

[DuckDB](https://duckdb.org) reads the file directly — handy for local analysis, and an independent reader to check what was written. The same views as for Dremio:

```sql
-- duckdb   (or: duckdb guv.duckdb to keep the views)
CREATE VIEW guv                  AS SELECT * FROM read_parquet('out/guv.parquet');   -- or 'out/*.parquet'
-- One report = one sheet of one workbook for a period and scenario; a folder
-- holds many (months, scenarios, --merge files). report_key keeps every join
-- and sum inside one report; statement (Bilanz, GuV, … of one sheet) every
-- position path.
CREATE VIEW guv_rows             AS SELECT *, source_file || '|' || source_sheet || '|' || COALESCE(CAST(period AS VARCHAR), '') || '|' || scenario AS report_key
  FROM guv;
CREATE VIEW guv_values           AS SELECT * FROM guv_rows WHERE record_type = 'value';
CREATE VIEW guv_thereof          AS SELECT * FROM guv_rows WHERE record_type = 'thereof';
CREATE VIEW guv_ratio            AS SELECT * FROM guv_rows WHERE record_type = 'ratio';
CREATE VIEW guv_calc_definitions AS
  SELECT report_key, source_file, period, scenario, statement, lvl1 AS calc_total, comp_seq, comp_type, comp_code, comp_sign, calc_source
  FROM guv_rows WHERE record_type = 'calc_component';

-- every Dremio query above runs unchanged, e.g. the level-1 rows as a P&L per entity
-- (one per report: source_file, period and scenario keep several reports apart):
PIVOT (SELECT source_file, period, scenario, statement, lvl1, sort_order, entity_code, value FROM guv_values WHERE grouping_id = 7)
ON entity_code USING sum(value)
ORDER BY source_file, period, scenario, sort_order;

-- types as written: value DECIMAL(38,2), period DATE, load_ts TIMESTAMP WITH TIME ZONE
DESCRIBE guv;
```

**Checking a converted file.** `scripts/duckdb-check.sql` verifies any output file independently of guv2parquet's own Parquet library: column types, plausible dates, the NULL rules of each `record_type`, the grouping invariants (0/1, monotonic, flag ⇒ level NULL, bitmask, `grouping_id = 0` ⇔ `is_leaf`), unique keys per report, and it reports calc totals that deviate from their definition. It works on a file or folder holding several reports (`--merge`, months, scenarios): keys and joins stay within `source_file`, `source_sheet`, `period`, `scenario` and `statement`. A failing check exits with code 1:

```bash
make check-parquet FILE=out/guv.parquet
# = duckdb -bail -cmd "CREATE VIEW guv AS SELECT * FROM read_parquet('out/guv.parquet')" < scripts/duckdb-check.sql
```

`go test` also converts the reference workbook and checks the script plus the golden facts through the DuckDB CLI (skipped when `duckdb` is not installed; CI installs DuckDB v1.5.6 and requires it). This independent reader is what caught a mis-encoded DATE column that a write/read round trip with the same library could not see.

## Validation

Run by `convert` and `validate` (PLAN §6). The report CSV has the columns `severity, check, cell, position, entity, expected, actual, message`, errors first.

| Severity | Checks |
|---|---|
| error | unique keys, consistent grouping flags, row counts, `calc_component` references and cycles, calc totals inside the hierarchy, Excel error values, empty/duplicate entity headers, values beyond DECIMAL(38,2) |
| warning | **rollup** (aggregate ≈ Σ children), **column totals** (`Gesamt`/`Konzern` ≈ Σ entity + consolidation columns, `Summe` ≈ Σ entity columns; not for percentage rows), **calc totals** (sheet ≈ recomputed definition), **net zero** (allocations like `Konzernumlagen` ≈ 0 in the group), hierarchy findings (parent gaps, footers, ambiguous definitions, rows between statements), entity codes that differ from `entity_code_check_row`, text in value cells, formulas without cached values |

Keys and checks stay within a statement. Tolerance is 0.5 in the displayed unit. The rollup and sum checks are how manual corrections that break the totals become visible.

## Config (optional)

Auto-detection needs no config. A YAML config overrides only what it sets; unknown keys are errors.

```bash
guv2parquet inspect --in GuV.xlsx --write-config configs/guv.yaml   # freeze what was detected
guv2parquet convert --in GuV_2026-11.xlsx --config configs/guv.yaml --out out/guv_2026-11.parquet
```

[`configs/example-layout.yaml`](configs/example-layout.yaml) documents every key with comments; it describes the reference workbook and reproduces its golden output. A written config is a **contract**: it pins rows, label and value columns, the header and type of every value column (`columns.expect`) and the calc-total definitions — a new export whose headers changed fails instead of being read differently. Main keys (full list: PLAN §4.1):

```yaml
sheet: GuV                      # or sheet_index: 0   (--sheet wins)
header: {entity_code_row: 1, entity_name_row: 2}   # + entity_code_check_row, group_rows
data:
  first_row: 2
  last_row: auto                # or a row number
  last_row_marker: '(?i)^quelle'   # auto: a footnote label ends the data area
  empty_rows_end: 3             # auto: this many empty rows end the data area
  label: {mode: split, code_col: A, text_col: B}   # + depth_from: indent | spaces for sheets without numbers
  value_cols: "C:H"             # or "C:" to the last used column (with columns.end_at)
  skip_hidden: false            # true: hidden rows/columns are left out
columns:
  skip: ["Kommentar"]
  types: {"^Elim": consolidation, "^Konzern|^Gesamt": corporate_group}   # entity | consolidation | corporate_group | sum
  expect: [{col: H, header: Gesamt, type: corporate_group}]
  end_at: Gesamt                # the value columns end at the column with this header or name (missing = error)   # + name: text in entity_name_row
# statements:                   # blocks with their own numbering (see above), instead of data.first_row
#   - {name: GuV, first_row: 2, hierarchy: {calc_totals: [EBITDA]}}
hierarchy:
  code_regex: '^(K\d+)(?:-(\d+))?\s+(.+)$'   # custom codes: groups = segments, last = text
  calc_totals: [Rohergebnis, EBITDA, EBIT, EBT, Jahresüberschuss]
  grand_total: Jahresergebnis
  unnumbered: calc_total        # calc_total | skip | error
  skip_rows_regex: '^(davon|nachrichtlich)'
  ratio_rows_regex: '(?i)^\s*in\s*%'   # percentage rows → record_type = ratio
  section_totals: {position: auto, style_only: warn, header_with_values: keep_header, sort_order: caption, missing_values: "null"}
  signs: {"4": -1, Personalaufwand: -1}   # expenses shown positive: output value × -1 (sheet-term definitions are adjusted)
  calc_total_definitions:       # decisive (calc_source = config); [] = an input line without definition
    Rohergebnis: ["+1", "+2", "-3"]
    EBITDA: ["+Rohergebnis", "-4", "-5"]
meta: {unit_factor: 1000, currency: EUR, period: 2026-10-31, scenario: ACT}   # --period/--scenario win
values: {dash_as_zero: false, locale: de}
manual_detection: {fill_colors: ["FFFF00", "FFC000"], hardcoded_in_formula_rows: true, comments: true}
validation: {tolerance: "0.5", net_zero_regex: '(?i)umlage|allocation'}
```

**Every config is checked before it is used** — by `convert`, `inspect` and `validate` before anything is read, and by `guv2parquet config check configs/*.yaml` on its own. The check runs the config's [JSON Schema](configs/guv2parquet.schema.json) (generated from the Go config structs, so it always matches the code) and then the rules across keys (`sheet` vs `sheet_index`, `last_row` before `first_row`, regex syntax, …). It reports every problem at once, with its line:

```
$ guv2parquet config check configs/guv.yaml
FAIL configs/guv.yaml: invalid config: 2 problems:
  line 22: data.frist_row: unknown key (did you mean first_row?)
  line 51: hierarchy.unnumbered: "calc_totl" is not one of calc_total, skip, warn+skip, error
```

**Editor support:** with YAML language support (VS Code + Red Hat YAML, JetBrains IDEs) a config gets completion, hover docs and the same problems while typing. Put the schema next to the configs and name it in the first line:

```bash
guv2parquet config schema --out configs/guv2parquet.schema.json    # also in every release archive
```
```yaml
# yaml-language-server: $schema=guv2parquet.schema.json
```

(or map it once in VS Code settings: `"yaml.schemas": {"./configs/guv2parquet.schema.json": "configs/*.yaml"}`). Text keys accept numbers, since YAML reads `1000` or `+1` as numbers — `header: 1000` and `EBIT: [+1, -4]` are fine; values that must be text (colours like `000000`, currency codes) need quotes, and the check says so.

## Development

```
cmd/guv2parquet/      CLI (cobra): convert, inspect, validate
internal/excel/       workbook loader: cached values, formulas, styles, comments, merges, hidden rows/cols
internal/layout/      header / label / value-column detection, config overrides
internal/hierarchy/   codes, tree, formula analysis, footers, calc-total definitions, value search
internal/flatten/     tree × value columns → records, cell values, manual detection
internal/model/       Record (Parquet schema), exact DECIMAL(38,2)
internal/validate/    checks of PLAN §6, report CSV
internal/writer/      Parquet and CSV writers (atomic files)
internal/config/      YAML config
testdata/             reference workbook + golden files
```

- Tests are table-driven next to the code; workbooks for edge cases are generated in Go with excelize — no real customer data is committed.
- **Smoke test with real files:** put workbooks into the gitignored `testdata/private/` (subfolders allowed; an optional `<name>.yaml` next to a workbook is used as its config) or point `GUV2PARQUET_PRIVATE_DIR` at a folder. `go test ./cmd/guv2parquet -run Private -v` then converts each one, reads the output back and runs `scripts/duckdb-check.sql` on it; validation findings are logged as counts only, file names and contents stay out of passing output. A guard test fails if git ever tracks anything below `testdata/private/`.
- Golden files (`testdata/golden/GuV_Beispiel.csv`, `cmd/guv2parquet/testdata/*.golden`, `configs/guv2parquet.schema.json`): refresh with `UPDATE_GOLDEN=1 go test ./...`. A new config key needs a description in `internal/config/schema.go` (`fields`), or the schema build fails.
- The config schema is checked with an independent validator, too: `TestSchemaIndependentValidator` runs [check-jsonschema](https://github.com/python-jsonschema/check-jsonschema) (`pipx install check-jsonschema`) on the schema file and on valid and invalid configs, and must agree with guv2parquet's own check; it skips without the CLI unless `CHECK_JSONSCHEMA_REQUIRED=1` (set in CI).
- An independent reader is handy for checks: `duckdb -c "select * from 'out/guv.parquet' limit 5"`.
- **Release:** tag and push — `git tag -a v0.2.0 -m v0.2.0 && git push origin v0.2.0`. The `release` workflow runs the tests and [goreleaser](https://goreleaser.com) (`.goreleaser.yaml`, pinned v2.20.3) and publishes the archives plus `checksums.txt` as a GitHub release; tags like `v0.2.0-rc1` become pre-releases. `make release-check` validates the config, `make release-snapshot` builds all archives into `dist/` without publishing. `guv2parquet --version` shows version, commit and commit date.
- **Third-party notices:** `THIRD-PARTY-NOTICES.md` is generated by `./scripts/gen-notices.sh` from the packages linked into `./cmd/guv2parquet` for every release target, resolving a licence per linked package rather than per module (this picks up code that dependencies vendor under other licences, e.g. snappy and xxhash in klauspost/compress). Regenerate it whenever a dependency is added, removed or bumped. CI runs `./scripts/gen-notices.sh --check` and fails when the committed file no longer matches; goreleaser runs the same check before it builds, so a release cannot publish a stale one.

## License

Copyright © 2026 [RALFORION d.o.o.](https://ralforion.com)

Licensed under the [Apache License 2.0](LICENSE).

### Third-party licences

The binary is statically linked, so it embeds the compiled code of its Go dependencies. Their licence texts, and the `NOTICE` files Apache-2.0 requires to be carried forward, are reproduced in [`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md), which ships inside every release archive alongside the binary.

All of them are permissive (Apache-2.0, MIT, BSD). None is copyleft, so nothing there places a condition on the data you convert or on software you build alongside the converter.
