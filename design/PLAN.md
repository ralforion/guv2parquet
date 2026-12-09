# PLAN — `guv2parquet`

Go CLI that reads a holding-level **GuV (P&L) Excel sheet** (one column per entity — company or profit center — rows = hierarchical SAP report positions with manual corrections) and writes a **flat, hierarchy-aware Parquet file** for Dremio.

---

## 1. Goal & Scope

**Input:** `.xlsx` with
- one or more header rows (company codes / names, maybe period, currency, unit like "TEUR")
- one or more leading "label" columns (position number + text, e.g. `2.1.3.4 Fremdleistungen`)
- one value column per company, plus maybe "Summe", "Konsolidierung", "Eliminierung", "Konzern" columns
- rows at up to 4 hierarchy levels, each level having its own subtotal row (like a pivot table)
- named calculated totals without a number (e.g. "Rohergebnis", "EBITDA", "EBIT", "Jahresüberschuss")
- manual corrections: hardcoded values overriding formulas, extra rows, coloured cells, comments

**Output:** one Parquet file in **long format**: one row per *(position × entity)*, with 4 level columns where `NULL` means "aggregate at this level".

**Not in scope:** a full cube (no all-combinations rollups), consolidation logic, writing back to Excel, SAP connectivity.

---

## 2. Target Data Model

### 2.1 Hierarchy semantics ("ragged rollup, not a cube")

Every source row becomes exactly one node. The level columns hold the node's path; deeper levels are `NULL`:

| Excel row                     | lvl1                | lvl2              | lvl3            | lvl4                  | node_type   | g1 | g2 | g3 | g4 | grouping_id |
|-------------------------------|---------------------|-------------------|-----------------|-----------------------|-------------|----|----|----|----|-------------|
| `2 Materialaufwand`           | 2 Materialaufwand   | NULL              | NULL            | NULL                  | aggregate   | 0 | 1 | 1 | 1 | 7  |
| `2.1 Roh-, Hilfs- u. Betr.`   | 2 Materialaufwand   | 2.1 Roh-, Hilfs…  | NULL            | NULL                  | aggregate   | 0 | 0 | 1 | 1 | 3  |
| `2.1.3 Fremdbezug`            | 2 Materialaufwand   | 2.1 Roh-, Hilfs…  | 2.1.3 Fremdbezug| NULL                  | aggregate   | 0 | 0 | 0 | 1 | 1  |
| `2.1.3.4 Fremdleistungen`     | 2 Materialaufwand   | 2.1 Roh-, Hilfs…  | 2.1.3 Fremdbezug| 2.1.3.4 Fremdleistungen | leaf      | 0 | 0 | 0 | 0 | 0  |
| `2.2 Bezogene Leistungen` (leaf at level 2) | 2 Materialaufwand | 2.2 Bezogene… | NULL | NULL                | leaf        | 0 | 0 | 0 | 0 | 0  |
| `EBIT` (no number)            | EBIT                | NULL              | NULL            | NULL                  | calc_total  | 0 | 1 | 1 | 1 | 7  |
| `Jahresergebnis` (grand total)| NULL                | NULL              | NULL            | NULL                  | grand_total | 1 | 1 | 1 | 1 | 15 |

(`g1`..`g4` = `grouping_lvl1`..`grouping_lvl4`)

Rules:
- `(entity_code, lvl1, lvl2, lvl3, lvl4)` must be **unique** → enforced in validation.
- A node is `leaf` if it has no children in the sheet, otherwise `aggregate`. A leaf may sit at level 2 or 3 (ragged hierarchy) — that's fine; its trailing levels are `NULL` but `is_leaf = true` disambiguates it.
- **`grouping_lvl1`..`grouping_lvl4`** (0/1 each, SQL `GROUPING(col)` semantics): `1` = this level is `NULL` *because it is rolled up* in this row; `0` = the level is filled, **or** it is `NULL` only because the hierarchy ends there (ragged leaf, e.g. `2.2` above). This makes every single `NULL` unambiguous. Always set, never `NULL`.
  - Invariants: flags are monotonic (once `1`, all deeper levels are `1`); `grouping_lvlN = 1` ⇒ `lvlN IS NULL`; a leaf has all flags `0`.
- **`grouping_id`** (derived, SQL `GROUPING_ID(lvl1,lvl2,lvl3,lvl4)`): bitmask `g1·8 + g2·4 + g3·2 + g4`. Possible values: `0` detail, `1`/`3`/`7` subtotal at level 3/2/1, `15` grand total. Handy for a single filter (`WHERE grouping_id = 3` = all level-2 subtotals).
- Unnumbered calculated totals go into `lvl1` as their own branch (flagged `calc_total`) so they don't collide with the grand total. Only one row may have all four levels `NULL`.

### 2.2 Parquet schema

| Column            | Type (Parquet → Dremio)        | Notes |
|-------------------|--------------------------------|-------|
| `statement`       | STRING, nullable               | block of the sheet (config `statements`, §13): `Bilanz`, `GuV`, …; NULL without statements |
| `lvl1`..`lvl4`    | STRING (UTF8), nullable        | full label "2.1 Text" (code + text) |
| `lvl1_code`..`lvl4_code` | STRING, nullable        | "2", "2.1", … — stable join keys, label text may change |
| `position_code`   | STRING, nullable               | code of this node (e.g. `2.1.3`) |
| `position_name`   | STRING                         | text of this node |
| `depth`           | INT32                          | 0 = grand total, 1–4 |
| `node_type`       | STRING                         | `leaf`, `aggregate`, `calc_total`, `grand_total`, `thereof` ("davon" row, §9.9), `ratio` (percentage row, §13) |
| `is_leaf`         | BOOLEAN                        | |
| `grouping_lvl1`..`grouping_lvl4` | INT32, NOT NULL | `1` = level rolled up in this row, `0` = level present or not applicable (SQL `GROUPING(col)`) |
| `grouping_id`     | INT32, NOT NULL                | bitmask `g1·8 + g2·4 + g3·2 + g4` (SQL `GROUPING_ID`); `0` ⇔ detail row |
| `sort_order`      | INT32                          | original Excel row order → keeps GuV order in reports |
| `total_position`  | STRING, nullable               | `header` / `footer` for aggregates — where the total value came from (§4.3); `computed` = Σ children (no values in the sheet, `section_totals.missing_values: sum_children`) |
| `record_type`     | STRING, NOT NULL               | `value` (normal fact row) / `calc_component` (definition row of a calc total, §4.5) / `thereof` ("davon" row, §9.9) / `ratio` (percentage row, §13) |
| `calc_formula`    | STRING, nullable               | calc-total rows: readable definition, e.g. `[EBITDA] - [6]` (§4.5) |
| `calc_source`     | STRING, nullable               | `config` / `formula` / `value_search` |
| `comp_seq`        | INT32, nullable                | `calc_component` rows: order of the component |
| `comp_type`       | STRING, nullable               | `calc_component` rows: `section` / `calc_total` |
| `comp_code`       | STRING, nullable               | `calc_component` rows: section code (`4`) or the calc total's `lvl1` label (`Rohergebnis`, `3. Gesamtleistung`) — matches the §8 recompute join |
| `comp_sign`       | INT32, nullable                | `calc_component` rows: `+1` / `-1` |
| `entity_code`    | STRING                         | from header row; code in parentheses extracted, e.g. `BU 1 Industrie (PC 1000)` → `PC 1000` |
| `entity_name`    | STRING, nullable               | header text without the code, or 2nd header row |
| `column_type`     | STRING                         | `entity`, `consolidation`, `corporate_group`, `sum` (until v0.5: `elimination`, `consolidated`) |
| `entity_groups`   | STRING, nullable               | groups of the column's entity from `header.group_rows` (§13), `;`-separated in row order; NULL for none |
| `value`           | DECIMAL(38,2), nullable        | numeric value as Excel shows it (cents; percent-formatted cells in percent); `NULL` for empty cells (decided §9.3) |
| `value_raw`       | STRING, nullable               | original cell text if not cleanly numeric (`"-"`, `"n/a"`, `"(1.234)"`) |
| `unit_factor`     | INT32                          | 1 / 1000 (TEUR) — value stored as displayed, factor for scaling |
| `currency`        | STRING                         | from config/header |
| `period`          | DATE                           | from CLI/config (e.g. 2026-10-31) |
| `scenario`        | STRING                         | `ACT`, `PLAN`, `FC` — from CLI/config |
| `is_formula`      | BOOLEAN                        | cell contained a formula |
| `formula`         | STRING, nullable               | formula text (audit trail) |
| `is_manual`       | BOOLEAN                        | detected manual correction (see §5) |
| `source_file`     | STRING                         | file name; in a batch the path below the inputs' common folder (`oct/GuV.xlsx`) |
| `source_sheet`    | STRING                         | |
| `source_cell`     | STRING                         | e.g. `F37` — makes every number traceable |
| `load_ts`         | TIMESTAMP (millis, UTC)        | use MILLIS, not NANOS (Dremio-friendly) |

Record conventions (implemented in `flatten`): every node × value column gives one `value` row (`thereof` rows for "davon" nodes), virtual parents included (values and `source_cell` NULL); `sort_order` = Excel row of the caption (virtual parents: row of their first child); values and `source_cell` come from the footer row when `total_position = footer`; `is_leaf` = leaf or thereof (keeps `grouping_id = 0 ⇔ is_leaf`); `calc_component` rows follow their calc total's value rows and carry its levels, grouping, `calc_formula` and `calc_source`, with entity, value and cell NULL.

`value` is `DECIMAL(38,2)` (decided §9.3, revised 2026-12-08). Excel stores IEEE doubles and writes cached values with up to 17 significant digits (`=0.1+0.2` → `0.30000000000000004`), so the cached value **text** is parsed exactly (no float64 detour) and rounded half away from zero (Excel `ROUND` semantics) to 2 decimals. A cell with a percent number format (built-in `0%` / `0.00%`, or a custom code with an unquoted `%`) is stored as shown: the fraction × 100, shifted before rounding (`0.45238` → `45.24`, not `0.45`). Rollup and calc-total checks sum these decimals, so they are exact too; sums of rounded children can differ from a total by cents, as in Excel's display, well within the tolerance 0.5.

### 2.3 Reference example (`testdata/GuV_Beispiel.xlsx`)

Real-world-like sample provided by the user (sheet `GuV`, header in row 1, data rows 2–28). Lessons that override earlier assumptions:

1. **Calc totals are numbered** (`3.` Gesamtleistung, `7.` EBITDA, `9.` EBIT, `11.` EBIT nach Umlagen, `13.` EBT, `15.` Jahresueberschuss). They are recognised by their **formula**: it references *other level-1 rows* (`=C8+C9+C12+C15`), not their own children. `node_type = calc_total`, `lvl1 = "7. EBITDA"`, `lvl1_code = "7"`, `grouping_id = 7`.
2. **Level-1 positions without children** exist (`10.`, `12.`, `14.`) — plain detail rows, `grouping_id = 0`.
3. **Aggregates** (`1.` = `=C3+C4`) reference exactly their own children — consistent with the numbering.
4. **Columns are profit centers**, not companies, plus `IC-Eliminierung (PC 9999)` → `consolidation` and `Gesamt` → `corporate_group`. Hence `entity_code` / `entity_name`.
5. **Analyse formulas only in entity columns.** The `Gesamt` column always holds `=SUM(C8:G8)` (horizontal) and says nothing about the row's role.
6. **Signs are already applied** (expenses negative) — all totals are plain additions; no sign config needed.
7. Codes have a trailing dot on level 1 (`1.`) and none below (`1.1`) — normalise to `1`, `1.1`.
8. Data issue worth a warning: `10. Konzernumlagen` is negative in all columns (Σ −920,000); allocations would normally net to 0 in the group.

**Golden facts** (must hold for the test file):
- 27 positions × 6 value columns = **162 `value` rows**.
- Hierarchy: aggregates `1, 2, 4, 5, 6, 8` (each 2 children); leaves at level 2: 12; leaves at level 1: `10, 12, 14`; calc totals: `3, 7, 9, 11, 13, 15`.
- `calc_component` rows: 3 = 1+2 · 7 = 3+4+5+6 · 9 = 7+8 · 11 = 9+10 · 13 = 11+12 · 15 = 13+14 → **14 rows**, all signs `+1`.
- Values (column `Gesamt`): Umsatzerloese 23,705,000 · Gesamtleistung 24,220,000 · EBITDA 6,855,000 · EBIT 3,265,000 · EBT 1,995,000 · **Jahresueberschuss 1,396,500**; IC-Eliminierung EBITDA = 0.
- Rollup check and calc-total recompute: **0 deviations**; one warning for Konzernumlagen.

---

## 3. Architecture

```
guv2parquet/
├── cmd/guv2parquet/main.go          # CLI entry (cobra or std flag)
├── internal/
│   ├── config/      # YAML layout config + defaults + validation
│   ├── excel/       # excelize wrapper: grid, cached values, formulas, styles, merged cells
│   ├── layout/      # locate header rows, label column(s), company columns
│   ├── hierarchy/   # parse "2.1.3.4 Text", build tree, assign paths, leaf/aggregate
│   ├── flatten/     # tree × companies → []Record
│   ├── validate/    # uniqueness, rollup check, parent gaps, report
│   ├── model/       # Record struct with parquet tags
│   └── writer/      # parquet writer (+ optional CSV for debugging)
├── testdata/        # synthetic xlsx + golden outputs
├── configs/example-layout.yaml
├── Makefile
└── PLAN.md
```

### Pipeline

```
xlsx ──► excel.Load ──► layout.Detect ──► hierarchy.Build ──► flatten ──► validate ──► writer.Parquet
                                                                       └──► validation report (stdout/CSV/JSON)
```

### Libraries

| Purpose        | Library | Why |
|----------------|---------|-----|
| Excel          | `github.com/xuri/excelize/v2` | de-facto standard; reads cached values, formulas, styles, merged cells, comments |
| Parquet        | `github.com/parquet-go/parquet-go` | struct tags → schema, generic writer, Snappy/Zstd. Alternative: `github.com/apache/arrow-go` (`pqarrow`) if Arrow is needed later |
| Config         | `gopkg.in/yaml.v3` | |
| CLI            | `github.com/spf13/cobra` (or std `flag` to stay minimal) | |
| Logging        | `log/slog` (stdlib) | |
| Tests          | stdlib `testing` + golden files | |

Go ≥ 1.24, single static binary (`CGO_ENABLED=0`), cross-compiled for Windows/macOS/Linux.

---

## 4. Parsing Details

### 4.1 Layout config (YAML)

**The config is optional.** Default is auto-detection (header row, code/text columns, value columns, column types from header text, hierarchy from codes, aggregates and calc totals from formulas). `inspect --write-config layout.yaml` writes what was detected (on top of `--config`, whose other keys it keeps — signs, units, locale, code_regex, lists switched off with `[]`, … — with definitions in sheet terms and the sheet that was inspected, so the frozen config converts identically); that file can be reviewed, adjusted and frozen per report — it then acts as a contract (a new export that doesn't match fails instead of being read differently). The YAML only overrides what it sets.

A config is needed when formulas were pasted as values, there are several header/title rows or columns to skip, footer totals / "davon" rows exist, manual corrections are marked by colours, or the layout must be enforced. A JSON Schema for editor validation can be generated from the Go config struct (`github.com/invopop/jsonschema`) — M7.

Implemented (decided 2026-11-29: no new library): `internal/config/schema.go` generates a draft-07 schema from the config structs by reflection, with a description and the checkable constraints (enums shared with `Validate`, column-letter / range / date / colour / number patterns, minimums, int32 range, required `columns.expect` keys) per YAML path; a key without description or a description without key fails the build, and types with their own YAML format (`last_row`, `columns.types`, `signs`, `calc_total_definitions`) have explicit schemas. Optional keys also allow an empty value (= unset); text keys also accept numbers (YAML reads `1000`, `+1` as numbers, yaml.v3 keeps the text). **Every config is checked against the schema before it is used** (`config.Parse` → `CheckSchema` on the YAML node tree): all problems at once, each with line and key path, a "did you mean" for misspelled keys (edit distance) and a quoting hint where text is needed; then the strict decode and `Validate` (rules across keys). CLI: `config check FILE…`, `config schema [--out]`; `inspect --write-config` never writes a config that fails its own check. `configs/guv2parquet.schema.json` is the golden copy (in the release archives); `configs/example-layout.yaml` links it in its first line (`# yaml-language-server: $schema=…`). `TestSchemaIndependentValidator` checks the file with check-jsonschema (metaschema + agreement on valid / invalid configs; required in CI).

Full config (all keys optional):

```yaml
sheet: "GuV"                    # or sheet_index: 0
header:
  entity_code_row: 3
  entity_name_row: 4           # optional
data:
  first_row: 6
  last_row: auto                # stop after N empty rows or at marker text
  label:
    mode: combined              # combined = "2.1.3 Text" in one cell | split = code col + text col
    code_col: A
    text_col: A                 # = B for split mode
  value_cols: "C:Q"
columns:
  skip: ["Summe Spalten"]       # header texts to ignore
  types:                        # header text/regex → column_type
    "^Elim": consolidation
    "^Konzern|^Gesamt": corporate_group
hierarchy:
  code_regex: '^\s*(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:\.(\d+))?\.?\s+(.+?)\s*$'
  max_levels: 4
  calc_totals: ["Rohergebnis", "EBITDA", "EBIT", "EBT", "Jahresüberschuss"]
  grand_total: "Jahresergebnis"
  section_totals:                       # totals at the END of a section (see §4.3)
    position: auto                      # header | footer | auto
    footer_regex: '(?i)^\s*(?:\*+\s*)?(?:Summe|Zwischensumme|Total|Gesamt|Σ)(?:\s+(?P<ref>.*?))?\s*$'   # keyword must stand alone: "Gesamtleistung" is no footer
    use_formulas: true                  # SUM()-range analysis
    use_style: true                     # bold / top border / double underline as supporting signal
    style_only: warn                    # position+style without text/formula evidence: accept | warn | ignore
    header_with_values: keep_header     # if header AND footer carry values: keep_header | keep_footer | error
  calc_total_definitions:               # optional; otherwise derived from formulas / value search (§4.5)
    Rohergebnis: ["+1", "+2", "+3"]     # section codes or other calc totals, with sign
    EBITDA:      ["+Rohergebnis", "-4", "-5"]
    EBIT:        ["+EBITDA", "-6"]
  skip_rows_regex: '^(davon|nachrichtlich)'   # informational rows → kept as record_type = thereof (§9.9)
meta:
  unit_factor: 1000
  currency: EUR
manual_detection:
  fill_colors: ["FFFF00", "FFC000"]   # cells highlighted as manual
  hardcoded_in_formula_rows: true
  comments: true                      # a cell comment marks the cell as manual
```

Implemented (`internal/config`, decoded strictly — unknown keys are errors): all keys above, plus `data.skip_hidden` (§4.4), the two ways `last_row: auto` ends — `data.last_row_marker` (regex on the label cells, e.g. `'(?i)^quelle'`; the marker row is excluded, a marker above the data is ignored) and `data.empty_rows_end` (default 3) — and:

```yaml
columns:
  expect:                       # contract written by inspect --write-config: header (and type) per value column
    - {col: C, header: "BU 1 Industrie (PC 1000)", type: entity}
hierarchy:
  unnumbered: calc_total        # calc_total | skip (= warn+skip) | error  (§4.2 step 5)
meta:
  period: 2026-10-31            # --period wins
  scenario: ACT                 # --scenario wins
values:
  dash_as_zero: false           # "-" → 0 instead of NULL (§4.4)
  locale: de                    # de: 1.234 = 1234 | en: 1,234 = 1234 (numbers stored as text)
validation:
  tolerance: "0.5"              # rollup / column-total / calc-total checks (§6)
  net_zero_regex: '(?i)umlage|allocation'   # "" switches the net-zero check off
```

`hierarchy.code_regex` replaces the built-in code parser (§9.1): it is matched against the whole label (split mode: code cell + " " + text cell); its capture groups are the code segments (empty ones dropped, joined with `.` for `lvlN_code`), the group named `text` — else the last group — is the text; everything before the text is the raw code in the label (the example above keeps `1.` → `1. Umsatzerloese`, reproducing the built-in parser). It also drives layout detection, so non-standard codes (`K10-1`) need no `code_col`. `calc_total_definitions` are decisive (`calc_source = config`): a numbered level-1 row named there becomes a calc total, components reference level-1 rows by code (`+4`) or name/label (`+Rohergebnis`, `+3. Gesamtleistung`). An empty regex (`skip_rows_regex: ""`, `footer_regex: ""`) switches that detection off. `--sheet` wins over `sheet`/`sheet_index`.

### 4.2 Hierarchy building

1. Iterate data rows top-down, keep a stack `current[1..4]` of the last seen node per level.
2. Row with code `a.b.c` → depth 3, parent = `current[2]`; reset `current[3..4]`.
3. **Parent gap** (e.g. `2.1.3` appears without a `2.1` row) → create a virtual parent with code only, emit warning.
4. Unnumbered row matching `calc_totals` → `calc_total` node at depth 1.
5. Unnumbered row not matching anything → configurable: `error | warn+skip | attach as calc_total`.
6. After the pass, mark nodes without children as `leaf`.
7. Duplicate codes (manual rows copied with same number) → error with both cell refs.

Fallback for sheets without numbering: derive depth from **cell indent** (`alignment.indent`) or leading spaces — behind a config switch (`label.depth_from: code | indent | spaces`).
Implemented (`data.label.depth_from`): the distinct indent / leading-space values of the position rows, sorted, are levels 1–4 (any step width; more than 4 → error); calc totals by name, the grand total, "davon" rows and footer texts keep their rules. Positions get positional codes (`1`, `1.1`, `1.2`, `2`, …) for parents, calc-total components and `lvlN_code` — stable only as long as no rows are inserted — while labels stay plain text; two siblings with the same text are a duplicate error. Needs `data.label.code_col` and `header.entity_code_row` (layout detection is code-driven); excludes `code_regex`.

### 4.3 Totals at the end of a section

Yes, they can be recognised. Many SAP layouts (Report Painter, FS-version hierarchies) print the section caption on top and the **total at the bottom**, e.g.:

```
2     Materialaufwand                 ← caption, often no values
2.1   Roh-, Hilfs- u. Betriebsstoffe
2.1.1   …
2.1.2   …
      Summe 2.1                       ← footer total of 2.1
2.2   Bezogene Leistungen
      Summe Materialaufwand           ← footer total of 2
      Rohergebnis                     ← calc_total across sections 1–3
```

There are two cases:
- **Section footer**: closes one open section → its values become the **aggregate of that section's node**. No new node is created.
- **Calculated total between sections** (Rohergebnis, EBIT): spans several level-1 sections → becomes its own `calc_total` node (as before).

**Signals** (combined, strongest first):

| # | Signal | Example | Strength |
|---|--------|---------|----------|
| 1 | Explicit config (`calc_totals` list, per-row overrides) | `Rohergebnis` | decisive |
| 2 | **Formula range**: `SUM()` range or `+` references cover exactly the rows of one open section | `=SUM(D8:D14)` with rows 8–14 = section 2.1 | very strong |
| 3 | Formula references several section totals | `=D20+D35-D41` | strong → `calc_total` |
| 4 | **Text pattern** + reference to an open section by code or name | `Summe 2.1`, `Total Materialaufwand` | strong |
| 5 | **SAP asterisk notation**: number of `*` = total level, counted from the bottom of the level-1 block (`*` closes the deepest level with sub-positions, `**` the one above); a name after the asterisks wins | `** Materialaufwand` | strong |
| 6 | **Position**: unnumbered row right after the last descendant of an open section, before the next numbered row at the same or a higher level | — | medium |
| 7 | **Style**: bold, top border, double underline | — | supporting only |
| 8 | **Value check**: value ≈ Σ children of the candidate section (entity columns, tolerance 0.5) | — | confirmation; a mismatch rejects a position-only footer, otherwise warns |

**Algorithm** (extends §4.2):
1. Keep the stack of *open* sections. On an unnumbered row, collect the candidates: the open sections (innermost first), plus "calc_total at level 1".
2. Score each candidate with the signals above. Config (1) wins; otherwise formula evidence (2/3), then text/asterisks (4/5), then position (6). Style (7) only breaks ties.
3. Accepted as a **footer of section X**:
   - Attach the row's values to node X and set `total_position = footer`. `source_cell` points to the footer row, `sort_order` stays at the caption (configurable).
   - Close X and all deeper open sections on the stack.
   - If the caption row also has values → `header_with_values` rule; if they differ → validation warning.
4. Accepted as a **calc_total** → node at depth 1 (`grouping_id = 7`), as in §4.2.
5. Position/style only (no text or formula evidence) → `style_only` rule, by default *accept + warning in the report*.
6. Caption without values whose footer can't be found → aggregate values `NULL` + warning (or compute Σ children, behind an option).
   Implemented: `section_totals.missing_values: null | sum_children` (also for virtual parents; `total_position = computed`, no `source_cell`, a column where no child has a value stays NULL) and `section_totals.sort_order: caption | footer` (step 3: `sort_order` at the footer row, so totals sort below their children).
7. `inspect` prints the decision for every unnumbered row with its winning signals, so the config can be fixed quickly.

Limitation: if cached values only exist and formulas were pasted as values (common after manual corrections), only signals 4–8 remain. That's why the value check (8) gets reported, not silently trusted.

### 4.4 Cell values

- Use excelize's **cached value** (`GetCellValue` with raw option / `GetCellType`), not recalculation. If the file was never saved by Excel (cached values missing), warn — `CalcCellValue` exists but has limited function coverage.
- Number parsing: handle formatted text values — `1.234,56`, `(1.234)` → negative, `-`/`–` → 0 or NULL (configurable), `#DIV/0!`/`#REF!` → NULL + `value_raw` + validation error.
  Implemented (`flatten.ParseCell`): cached numbers exactly via `model.ParseDecimal`; numbers stored as text with `()` or trailing `-` (SAP) as negative, spaces/NBSP/apostrophes as thousands separators; with both `.` and `,` the last one is the decimal separator, a separator used repeatedly groups thousands, a single one followed by ≠ 3 digits (or after > 3 digits) is decimal, and `1.234` / `1,234` follow the locale option (default `de` → 1234 / 1.234). `value_raw` keeps the original text whenever it was not a plain number; other text (`n/a`, `%`, currency signs) → NULL + `value_raw`; a formula without cached value → NULL + validation warning.
- Merged header cells: resolve merged ranges so a company name spanning columns is propagated.
- Hidden rows/columns: include by default, flag via config option `skip_hidden`.
  Implemented: `data.skip_hidden: true` leaves hidden data rows out of the hierarchy and hidden columns out of the value columns; a formula that references a skipped row is reported (`references hidden row N, which skip_hidden leaves out`), and `inspect` always lists hidden data rows / columns and whether they are included or skipped.

### 4.5 Calculated totals spanning multiple sections

Intermediate results in a GuV (§275 HGB Gesamtkostenverfahren) usually combine **several level-1 sections, and often build on the previous result**:

```
Rohergebnis       = 1 Umsatzerlöse + 2 Bestandsveränderungen − 3 Materialaufwand
EBITDA            = Rohergebnis − 4 Personalaufwand − 5 sonst. betr. Aufwand
EBIT              = EBITDA − 6 Abschreibungen
EBT               = EBIT + 7 Finanzergebnis
Jahresüberschuss  = EBT − 8 Steuern
```

Consequences for the model:
- **They are not parents in the tree.** Section 3 belongs to Rohergebnis *and* EBITDA *and* EBIT, so it would be overlapping, not a hierarchy. They stay separate `calc_total` nodes (`lvl1 = 'EBIT'`, `grouping_id = 7`) next to the sections and are **never included in a rollup** of the hierarchy.
- **Their definition is stored in the same flat table** — no nested types, no second file. A `record_type` column separates two kinds of rows:
  - `value` — the normal fact rows (positions × companies), including the calc-total values. These also carry `calc_formula` (readable, e.g. `[Rohergebnis] - [4] - [5]`) and `calc_source`.
  - `calc_component` — **one row per component** of a calc total, *not* per company: `lvl1` = the calc total, `entity_code` and `value` = `NULL`, plus `comp_seq`, `comp_type`, `comp_code`, `comp_sign`. Example for EBITDA:

    | record_type | lvl1 | comp_seq | comp_type | comp_code | comp_sign | entity_code | value |
    |---|---|---|---|---|---|---|---|
    | value | EBITDA | NULL | NULL | NULL | NULL | C100 | 1250.0 |
    | value | EBITDA | NULL | NULL | NULL | NULL | C200 | 830.0 |
    | calc_component | EBITDA | 1 | calc_total | Rohergebnis | +1 | NULL | NULL |
    | calc_component | EBITDA | 2 | section | 4 | -1 | NULL | NULL |
    | calc_component | EBITDA | 3 | section | 5 | -1 | NULL | NULL |

  Trade-off: every fact query must filter `record_type = 'value'`. Recommended: two Dremio views on top of the file — `guv_values` and `guv_calc_definitions` — so BI users never see the definition rows (§8).

**How to tell a footer from a multi-section total** (extends §4.3, decided per row, **evidence collected over all company columns**):
1. **Config definition** → decisive.
2. **Formula**: references cells in more than one level-1 section, or a previous calc total → multi-section total; the references with their `+`/`−` give the components and signs directly (parse `=D12+D20-D35`, `=SUM(D12;D20)-D35`, `=D41-SUM(D42:D50)`). Only one open section covered → footer (§4.3).
3. **Value search** (no formulas left): test the candidates against the cached values of every company column:
   - footer: value ≈ Σ innermost open section,
   - **running total**: value ≈ previous calc total ± each level-1 section since then,
   - from scratch: value ≈ ± combination of the level-1 sections so far (small search: ≤ ~10 sections, signs ±1 → bounded).
   A candidate must fit **all** companies with non-zero data. A single company can be ambiguous (e.g. section 2 is 0, so "1+2+3" and "1+3" are equal) — more columns resolve it. Still ambiguous or several fits → warning, config entry needed.
   Implemented as: entity columns only, tolerance 0.5; the footer case is part of footer recognition (§4.3 signal 8); a unique running-total fit wins, else a unique from-scratch fit (each section −1/0/+1, ≤ 10 sections); several fits → warning listing them, no definition; an aggregate without caption values counts as Σ children; `calc_source = value_search`.
4. Text knowledge (`Rohergebnis`, `EBIT`, … in the `calc_totals` list) only says *that* it's a calc total, not *how* it is calculated.

`inspect` prints every detected definition with its source, so it can be copied into `calc_total_definitions` and frozen for the report.

---

## 5. Manual Corrections Detection

Mark `is_manual = true` when any of:
1. the cell is a **constant** while sibling cells in the same row (other companies) are formulas → hardcoded override,
2. the cell **fill colour** is in `manual_detection.fill_colors`,
3. the cell has a **comment/note**,
4. the row doesn't exist in a reference SAP layout (optional, phase 2: compare with a list of standard positions).

Comment text could go into an extra `note` column.

Implemented (`flatten`, defaults = `manual_detection` in §4.1): rule 1 applies to **entity columns** only — a constant (non-empty, no formula) cell is manual when most of its non-empty entity siblings in the same row are formulas (consolidation / sum / corporate_group columns are not compared; their constants are normal); rules 2 and 3 apply to every value column; fill colours compare case-insensitively (`FFFF00`, `FFC000` by default). The cell checked is the one the record's value comes from (the footer cell for `total_position = footer`). `convert` and `validate` print the manual cells with their reasons (`hardcoded`, `fill_color`, `comment`); the reference file has none.

---

## 6. Validation

Run after flattening; output a report (console summary + `--report report.csv`). Exit code ≠ 0 on errors (with `--strict`).

| Check | Severity |
|-------|----------|
| Unique key `(statement, entity_code, lvl1..lvl4)` for `value`, `thereof` and `ratio` rows; `(statement, lvl1, comp_seq)` for `calc_component` rows | error |
| Grouping flags consistent: monotonic per row, `grouping_lvlN = 1` ⇒ `lvlN IS NULL`, `grouping_id = 0` ⇔ `is_leaf`, `grouping_id` = bitmask of the flags | error |
| Parent gaps / virtual parents created | warning |
| Footer totals: caption value ≠ footer value, caption without footer, footer accepted on position/style only | warning |
| Calc totals: recomputed from the `calc_component` rows ≠ sheet value (per entity); definition ambiguous or not derivable | warning |
| Calc totals never part of a hierarchy rollup | error |
| Rollup: `aggregate ≈ Σ children` per entity (tolerance e.g. 0.5 × unit) | warning — expected to find manual corrections! |
| Sign conventions (expenses shown positive but subtracted) → per-node `sign` override in config (`hierarchy.signs`: position code or name → `-1` / `1`; applies to the position and everything below it, the closest override wins; output `value` × sign, `value_raw` unchanged; calc-total definitions — written in sheet terms — become output terms: `comp_sign = sign(calc total) × sign in the sheet × sign(component)`) | config |
| Calc totals vs formula (optional: parse the sheet's own `SUM()`/`+`/`-` formulas for the rollup definition) | phase 2 |
| Excel error values in cells | error |
| Entity header empty or duplicate | error |
| Row count sanity: `value` rows = nodes × companies; `calc_component` rows = Σ components of all calc totals | error |
| `calc_component` rows reference existing sections / calc totals; no cycles | error |
| **Column totals** (horizontal sum check): corporate_group column ≈ Σ entity + consolidation columns, `sum` column ≈ Σ entity columns, per position (tolerance 0.5) | warning |
| **Net zero**: positions matching `(?i)umlage\|allocation` (allocations, §2.3 #8) ≈ 0 in the corporate_group column (else Σ entity + consolidation) | warning |
| Cell values: `n/a`-like text, formula without cached value | warning |

The rollup check is a nice by-product: it makes manual corrections that break the totals visible.

**Inconsistent sheets still convert** (decided 2026-11-28): all sum/total checks (rollup, column totals, calc totals, net zero) are warnings and only logged; `convert` always writes the file and logs every finding on stderr (one structured line each) plus a summary. `--strict` makes the exit code ≠ 0 on *errors* only, never on warnings; `convert --strict` with errors then writes no output file (the `--report` CSV is still written), so a broken export never lands in the Dremio folder. `validate` runs the same pipeline and checks without writing output. Report CSV columns: `severity, check, cell, position, entity, expected, actual, message`, errors first.

---

## 7. CLI

```
guv2parquet convert \
  --in  GuV_2026-10.xlsx \
  --config configs/sap-guv.yaml \
  --out out/guv_2026-10.parquet \
  --period 2026-10-31 --scenario ACT \
  [--sheet GuV] [--report out/report.csv] [--csv out/debug.csv] [--strict]

guv2parquet inspect --in GuV.xlsx          # print detected layout, header rows, first parsed nodes
guv2parquet validate --in GuV.xlsx --config …   # validation only, no output
```

Batch: accept a glob (`--in "input/*.xlsx"`), one Parquet per file, or `--merge` into one file.
Implemented: matches sorted, Excel lock files (`~$…`) skipped, one config and one `load_ts` per run; without `--merge` `--out` / `--csv` / `--report` are directories (`<input>.parquet`, `<input>.csv`, `<input>.report.csv`), a failing file is logged and listed (exit 1) while the others are converted; with `--merge` everything goes into the one `--out` file and any failure or `--strict` error writes nothing. `validate` accepts globs the same way; `inspect` reads one file.

---

## 8. Dremio Integration

- Write Snappy-compressed Parquet, one row group per file is fine (small data).
- Place files in a Dremio source (S3/MinIO/ADLS/NAS), folder per scenario/period → **promote folder** as dataset; or Hive-style `period=2026-10/scenario=ACT/` directories for partition pruning.
- Avoid unsigned ints and nanosecond timestamps.

Example queries:

```sql
-- Views: keep BI users on the fact rows
-- One report = one sheet of one workbook for a period and scenario; a folder
-- holds many (months, scenarios, --merge files). report_key keeps every join
-- and sum inside one report.
CREATE VIEW guv_rows             AS SELECT *, source_file || '|' || source_sheet || '|' || COALESCE(CAST(period AS VARCHAR), '') || '|' || scenario AS report_key
  FROM guv;
CREATE VIEW guv_values           AS SELECT * FROM guv_rows WHERE record_type = 'value';
CREATE VIEW guv_thereof          AS SELECT * FROM guv_rows WHERE record_type = 'thereof';
CREATE VIEW guv_ratio            AS SELECT * FROM guv_rows WHERE record_type = 'ratio';
CREATE VIEW guv_calc_definitions AS
  SELECT report_key, source_file, period, scenario, statement, lvl1 AS calc_total, comp_seq, comp_type, comp_code, comp_sign, calc_source
  FROM guv_rows WHERE record_type = 'calc_component';

-- Level-1 aggregates per entity
SELECT period, scenario, lvl1, entity_code, value
FROM guv_values
WHERE grouping_lvl1 = 0 AND grouping_lvl2 = 1      -- or: grouping_id = 7
ORDER BY report_key, sort_order;

-- Level-2 subtotals only
SELECT lvl1, lvl2, entity_code, value
FROM guv_values
WHERE grouping_id = 3;

-- Details only (for re-aggregation / own rollups) — includes ragged leaves at level 2/3
SELECT * FROM guv_values WHERE grouping_id = 0;

-- Share of each level-2 position in its level-1 parent (%)
SELECT c.lvl1, c.lvl2, c.entity_code,
       (c.value / p.value) * 100 AS pct_of_parent
FROM guv_values c
JOIN guv_values p
  ON p.report_key = c.report_key AND p.entity_code = c.entity_code AND p.lvl1 = c.lvl1 AND p.grouping_id = 7
WHERE c.lvl2 IS NOT NULL AND c.grouping_lvl2 = 0 AND (c.lvl3 IS NULL);

-- Which sections / totals feed each calculated total
SELECT * FROM guv_calc_definitions ORDER BY report_key, calc_total, comp_seq;

-- Recompute calculated totals from their definition and compare with the sheet
SELECT t.period, t.scenario, t.source_file, t.entity_code, t.lvl1 AS calc_total, t.value AS sheet_value,
       SUM(d.comp_sign * g.value) AS recomputed
FROM guv_values t
JOIN guv_calc_definitions d ON d.report_key = t.report_key AND d.statement IS NOT DISTINCT FROM t.statement AND d.calc_total = t.lvl1
JOIN guv_values g
  ON g.report_key = t.report_key
 AND g.statement IS NOT DISTINCT FROM t.statement
 AND g.entity_code = t.entity_code
 AND g.lvl2 IS NULL                                     -- level-1 node (section or calc total)
 AND (   (d.comp_type = 'section'    AND g.lvl1_code = d.comp_code)
      OR (d.comp_type = 'calc_total' AND g.lvl1      = d.comp_code))
WHERE t.node_type = 'calc_total'
GROUP BY t.report_key, t.period, t.scenario, t.source_file, t.statement, t.entity_code, t.lvl1, t.value;

-- All manual corrections
SELECT source_cell, position_code, position_name, entity_code, value
FROM guv_values WHERE is_manual;
```

Optional: a Dremio view (VDS) per level for BI tools.

---

## 9. Open Questions (decide before/while building)

1. **Label layout**: code + text in one cell or two columns? Any rows with codes like `2.1.a` or roman numerals (HGB `I.`, `II.`)? → extend regex.
   **Decided (2026-11-28):** both layouts auto-detected (reference file: split, code col A + text col B). Codes beyond numeric are supported: segments separated by dots, each segment digits, a Roman numeral (`I.`, `IV.`) or a single letter (`A.`, `2.1.a`); depth = number of segments. A code without any digit needs a dot (`IV.`, `A.II`), so words like `EBIT` are never codes. Single letters that are also Roman numerals (`I V X L C D M`) are resolved per sibling group: the scheme the unambiguous siblings use (`H.`, `I.`, `J.` → letters; `III.`, `IV.`, `V.` → Roman; mixed group → nearest unambiguous sibling), otherwise the counting sequence (lone `I.` → Roman, `C.`, `D.` → letters); unresolved → read as letter + warning. Undotted scheme nesting (HGB `A.` > `I.` > `1.`) and other formats via `code_regex` / config.
2. **Dimension content**: full label (`2.1 Text`) in `lvl*` vs. code only — current plan: both (`lvlN` + `lvlN_code`).
   **Decided:** both.
3. **DOUBLE vs DECIMAL**: DOUBLE is simplest; DECIMAL(38,4) avoids float artefacts in sums in Dremio.
   **Decided (2026-11-28):** `DECIMAL(38,4)`. **Revised (2026-12-08, user):** `DECIMAL(38,2)` — the numbers are the same as Excel shows them formatted; percentages as shown (× 100). Breaking for existing files (v0.5.0): reconvert, and refresh the Dremio metadata of the folder.
4. **Unit**: store displayed values (TEUR) or scale to EUR?
   **Decided:** store as displayed + `unit_factor` (§2.2); reference file is EUR → 1.
5. **Sign convention**: expenses negative or positive in the sheet?
   **Decided:** signs already applied (§2.3 #6); per-node `sign` override via config (`hierarchy.signs`, §6) for sheets that show expenses positive.
6. **Multiple sheets** (e.g. one per period or ACT/PLAN) in one workbook?
   **Decided (2026-11-28):** one sheet per run (`--sheet` / config, default = first sheet); other sheets ignored. Batch over files: M7.
7. **Consolidation / group columns**: keep as `column_type` rows or drop?
   **Decided:** keep as rows with `column_type` (golden 162 = 27 × 6).
   **Renamed (2026-12-08, user, v0.6.0):** `elimination` → `consolidation`, `consolidated` → `corporate_group` — the consolidation columns of a Spaltenreport (KapKo, SchuKo, A und E, Sonstiges) are consolidation entries, the group column is the corporate group. Configs with the old names still work (`config.columnTypeAliases`); the output carries the new ones.
8. **Empty cells**: `NULL` vs `0` vs drop the record entirely (sparser file)?
   **Decided:** `value = NULL`, record kept (row count = nodes × columns).
9. **"davon"-rows** (thereof positions): skip, or keep as nodes with `node_type = thereof` excluded from rollup check?
   **Decided (2026-11-28):** keep, as `record_type = thereof`, `node_type = thereof`, path = the position it belongs to + its own label one level deeper (grouping flags as for a leaf). Never part of a rollup or calc total; the `guv_values` view excludes them, `guv_thereof` shows them (§8). Only **unnumbered** rows matching `skip_rows_regex` (case-insensitive) are thereof rows; they belong to the position row directly above them (also a calc total), consecutive ones are siblings, and they don't change the owner's leaf/aggregate type. A thereof row below a level-4 position, below the grand total or before any position cannot get its own level → warning + skipped; the same label twice below one position → duplicate error.
10. **Section totals**: are totals in this report on top (caption row), at the bottom (`Summe …` footer) or mixed? Are the formulas still in the sheet, or pasted as values?
   **Decided:** reference file: on top, with formulas; footer recognition (§4.3) still built.
11. **Calc totals**: freeze their definitions per report in the config, or derive them on every run?
   **Decided:** derive on every run; freeze optionally via `inspect --write-config` (§4.5).

---

## 10. Milestones

| # | Milestone | Deliverable | Done when |
|---|-----------|-------------|-----------|
| M0 | Project setup | `go mod init`, layout, Makefile, CI (lint `golangci-lint`, test), example config | `make test` green |
| M1 | Excel reading + `inspect` | `excel` + `layout` packages, header/column detection | `inspect` prints companies & first 20 labelled rows of a real file |
| M2 | Hierarchy parser | regex parsing, stack-based tree, gaps, calc totals, footer-total recognition (§4.3), calc-total definitions from formulas / value search stored as `calc_formula` + `calc_component` rows (§4.5), leaf marking | unit tests incl. ragged & gap cases |
| M3 | Flatten + model | `Record` struct, long format, metadata columns | golden CSV matches expected |
| M4 | Parquet writer | parquet-go writer, Snappy | file opens in DuckDB/`parquet-tools` and is queryable in Dremio |
| M5 | Validation | uniqueness, rollup, error values, report, `--strict` | report lists seeded faults in test file |
| M6 | Manual detection | constants-vs-formulas, fill colours, comments | test sheet with seeded overrides is flagged correctly |
| M7 | Polish & release | batch/glob, `--merge`, README, goreleaser binaries | tagged v0.1.0 |

Implemented (M7 release): `.goreleaser.yaml` (v2, pinned v2.20.3) builds static binaries for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64, windows/arm64 with `-trimpath`, commit-time file stamps and `-X main.version/commit/date`; archives (tar.gz, zip for Windows) include README, the example config and the DuckDB check script, plus `checksums.txt`. `.github/workflows/release.yml` runs on a pushed `v*` tag: tests, then `goreleaser release`. `guv2parquet --version` prints the ldflags values, falling back to Go's build info (`go install …@v0.1.0`, VCS stamp of `go build`). Since v0.4.1, as in qvd2parquet, every run starts with the banner `guv2parquet 0.4.1  (c) 2026, RALFORION d.o.o.` on stderr (stdout unchanged), and `--help` / `--version` start with it (`--version` adds commit and build time on a second line).

Estimate: M0–M4 is a working MVP (~2–3 days); M5–M7 another ~2–3 days.

---

## 11. Testing Strategy

- **Synthetic fixtures generated in Go** (`testdata/gen_test.go` with excelize): small GuV with 3 companies, all 4 levels, a parent gap, calc totals, a hardcoded override, a coloured cell, an `#REF!`, a "davon" row, footer totals (`Summe 2.1`, `** Materialaufwand`, one recognised only by its `SUM()` range, one only by position/style), running calc totals with and without formulas, and an ambiguous case only resolvable across companies. Keeps tests independent of confidential real data.
- **Golden files**: flatten output as sorted CSV → `go test -update` to refresh.
- **Round-trip test**: write Parquet → read back with parquet-go → compare records.
- **Real-file smoke test** (local only, gitignored `testdata/private/`). Implemented: `TestPrivateWorkbooks` (skipped without files; `GUV2PARQUET_PRIVATE_DIR` overrides the folder; per-file `<name>.yaml` config; conversion must succeed, output must read back and pass the DuckDB check; findings logged as counts) and `TestPrivateDataNotTracked` (git must not track `testdata/private/`).
- Optional: DuckDB check in CI (`duckdb -c "select count(*) from 'out.parquet'"`) as an independent reader.

---

## 12. First Steps

```bash
mkdir guv2parquet && cd guv2parquet
go mod init github.com/<org>/guv2parquet
go get github.com/xuri/excelize/v2 github.com/parquet-go/parquet-go gopkg.in/yaml.v3 github.com/spf13/cobra
mkdir -p cmd/guv2parquet internal/{config,excel,layout,hierarchy,flatten,validate,model,writer} testdata configs
```

1. Copy an anonymised real sheet into `testdata/private/` and write the `example-layout.yaml` against it.
2. Implement `inspect` first — it settles the open questions in §9 fast.
3. Then hierarchy parser with table-driven tests, then flatten → writer.

---

## 13. Consolidation column reports ("Tapete")

A *Spaltenreport* of a consolidation (example from the user: `MusterTapete.xlsx`, structure only, kept out of the repository) shows the single companies, their horizontal sum (`SUMME`, the holding), the consolidation columns — Kapitalkonsolidierung (`KapKo`), Schuldenkonsolidierung (`Schuko`), Aufwands- und Ertragskonsolidierung (`A und E`), `Sonstiges` — and the group (`Gesamt-Konzern` = companies + consolidation columns) side by side, so the way from the single statements to the group statement stays traceable. Its structure:

- **Several statements stacked in one sheet**, each with its own numbering: Bilanz (Aktiva `1`–`23`, Passiva `24`–`42`), GuV `1`–`26` with KPIs (`27 EBITDA`, `in % vom Umsatz`, `Bereinigungen`, `bereinigtes EBITDA`), breakdowns (`G4.5.` / `G9.20.` with items `1`–`6` each) and further notes (`40`–`52`). Codes and even labels repeat between blocks.
- **Totals below their children, with a code**: `2.1.`, `2.2.`, `2.3.`, then `2 Immaterielle Vermögensgegenstände`. Flat level-1 sums (`5 Anlagevermögen`, `23 A K T I V A`, `10 Zwischensumme (5+6+7+8+9)`) combine earlier level-1 rows.
- **Totals are values, not formulas** (user, 2026-12-08); they are read as totals with their own values.
- Header: company codes in row 1 (`Buchungskreis`), subgroup flags in rows 2–3 (`Teilkonzern … = 1`), the codes again in row 7 (one differs), names in row 8; the total and consolidation columns have a name but no code; empty spacer columns; a prior-year column (`12/31/2025`) right of the group; percentage rows (`in %`).

**Decided (2026-12-08, user):** one Parquet file with a `statement` column (not one file per statement); the prior-year column is left out (`value_cols` up to `Gesamt-Konzern`); subgroup membership as a column `entity_groups` of the fact table; `entity_code` first from row 1 (`Buchungskreis`), row 7 only checked — **revised the same day** after the first real files: where the two differ, row 7 is right, so `entity_code_row: 7`, no check row. Numeric codes are compared by value (`0700` = `700`).

Implemented:
- `statements: [{name, first_row, last_row?, hierarchy?}]` (config): top-down, without overlap; `last_row` defaults to the row before the next statement, for the last one to the end of the data (`data.last_row`, or `last_row: auto` scanning from the last statement's first row — blocks are separated by empty rows). Replaces `data.first_row`. Each statement is built as its own tree (`hierarchy.Build` on its rows) with the top-level `hierarchy` keys overridden key by key by its own (`config.MergeHierarchy`; lists and mappings replace whole, `calc_total_definitions: {}` = none), then appended (`Tree.Append` sets `Node.Statement`). Labelled rows between statements → warning. Keys, rollups, calc-total recomputes and the DuckDB / README joins include `statement` (`IS NOT DISTINCT FROM`). `inspect` lists the statements; `--write-config` writes each statement's definitions into it.
- **Numbered totals below their children**: when a child creates a parent that a *later* row of the same statement carries (`codeIdx` lookahead), the parent is pending, not a gap; that row fills it (`closeTotal`: label, `Row`/`sort_order` and values of the total row, `total_position = footer`) and closes the section (a later child warns "appears after its parent was closed", a total row after other sections warns too).
- **Flat sums** are calc totals by `calc_total_definitions` per statement (no formulas, so no derivation); an **empty list** declares a calc total without definition — an input line such as `Bereinigungen` that `bereinigtes EBITDA` builds on (`calc_formula` NULL, no value search, no warning). `configs/schema-tapete.yaml` holds the definitions read from the labels; the `calc_total` check confirms or refutes them on real values.
- **Percentage rows**: `hierarchy.ratio_rows_regex` (default `(?i)^\s*in\s*%`) → `node_type = record_type = ratio`, attached to the position above like a thereof row (§9.9), `unit_factor = 1`, never in a rollup, calc total or column-total check, and its formulas (`IF(x=0,0,y/x)`) are not analysed (§4.5); view `guv_ratio`.
- **Header**: `columns.skip` / `columns.types` and the built-in classification also use the name row (a column without code is named and classified by it; `entity_code` = name); `KapKo`, `SchuKo`, `A und E` are recognised as `consolidation`; blank spacer columns without values inside `value_cols` are left out (`Layout.EmptyCols`); `header.entity_code_check_row` warns per differing code (check `entity_header`); `header.group_rows` → `entity_groups` (group name = row label without `= 1`; member = non-zero number or `x`/`ja`/`yes`/`true`); `columns.expect[].name` pins the name row in a frozen config.
- **End column** (2026-12-08, user): the group column moves right whenever a company is added (template `AQ`, the real files `BJ`). `columns.end_at: Gesamt-Konzern` ends the value columns at the first column whose header or name row text is that (case-insensitive), included; together with an open range `data.value_cols: "D:"` (to the last used column) no edit is needed. A missing end column is an error (a changed report never reads the wrong columns); the prior-year column after it is not read. `inspect` shows where the columns ended; `--write-config` keeps the open range when `end_at` is set.

Not done (possible next steps): cross-statement checks (`AKTIVA = PASSIVA`, GuV `Jahresüberschuss` = Bilanz `24.6`); linking breakdown blocks to the position they break down (`G4.5.` ↔ GuV `4.5`); reading the period from the sheet (`B7`).
