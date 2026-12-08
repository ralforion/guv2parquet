-- Independent check of a guv2parquet output file with DuckDB.
--
--   duckdb -bail -cmd "CREATE VIEW guv AS SELECT * FROM read_parquet('out/guv.parquet')" < scripts/duckdb-check.sql
--   make check-parquet FILE=out/guv.parquet
--
-- Every check raises an error (exit code 1 with -bail) when it fails. The
-- calc-total recompute only reports deviations: inconsistent sheets are
-- valid output (they are warnings in guv2parquet's validation, too).
--
-- A file (or a folder of files) may hold several reports — one sheet of one
-- workbook for a period and scenario, e.g. after convert --merge. Keys and
-- joins stay inside a report: source_file, source_sheet, period, scenario —
-- and inside a statement (Bilanz, GuV, … of one sheet; NULL without).

-- 1. Types as Dremio expects them (PLAN §2.2, §8)
SELECT CASE WHEN typeof(value)   = 'DECIMAL(38,2)'            THEN 'ok' ELSE error('value is ' || typeof(value) || ', want DECIMAL(38,2)') END AS value_type,
       CASE WHEN typeof(period)  = 'DATE'                     THEN 'ok' ELSE error('period is ' || typeof(period) || ', want DATE') END AS period_type,
       CASE WHEN typeof(load_ts) = 'TIMESTAMP WITH TIME ZONE' THEN 'ok' ELSE error('load_ts is ' || typeof(load_ts) || ', want TIMESTAMP (UTC)') END AS load_ts_type,
       CASE WHEN typeof(grouping_id) = 'INTEGER' AND typeof(comp_sign) = 'INTEGER' THEN 'ok' ELSE error('grouping_id / comp_sign are not INTEGER') END AS int_types
FROM guv LIMIT 1;

-- 2. Plausible dates (a mis-encoded DATE shows up as year -986518)
SELECT CASE WHEN count(*) = 0 THEN 'ok' ELSE error(count(*) || ' rows with an implausible period or load_ts') END AS dates
FROM guv
WHERE (period IS NOT NULL AND (year(period) < 1900 OR year(period) > 2200))
   OR year(load_ts) < 2000 OR year(load_ts) > 2200;

-- 3. Record types and their NULL rules
SELECT CASE WHEN count(*) = 0 THEN 'ok' ELSE error(count(*) || ' rows break the record_type rules') END AS record_types
FROM guv
WHERE record_type NOT IN ('value', 'calc_component', 'thereof', 'ratio')
   OR (record_type = 'calc_component' AND (entity_code IS NOT NULL OR value IS NOT NULL OR comp_seq IS NULL OR comp_sign NOT IN (1, -1)))
   OR (record_type <> 'calc_component' AND (entity_code IS NULL OR comp_seq IS NOT NULL));

-- 4. Grouping flags (PLAN §2.1): 0/1, monotonic, flag 1 ⇒ level NULL, bitmask, grouping_id = 0 ⇔ is_leaf
SELECT CASE WHEN count(*) = 0 THEN 'ok' ELSE error(count(*) || ' rows with inconsistent grouping flags') END AS grouping
FROM guv
WHERE grouping_lvl1 NOT IN (0, 1) OR grouping_lvl2 NOT IN (0, 1) OR grouping_lvl3 NOT IN (0, 1) OR grouping_lvl4 NOT IN (0, 1)
   OR grouping_lvl1 > grouping_lvl2 OR grouping_lvl2 > grouping_lvl3 OR grouping_lvl3 > grouping_lvl4
   OR (grouping_lvl1 = 1 AND lvl1 IS NOT NULL) OR (grouping_lvl2 = 1 AND lvl2 IS NOT NULL)
   OR (grouping_lvl3 = 1 AND lvl3 IS NOT NULL) OR (grouping_lvl4 = 1 AND lvl4 IS NOT NULL)
   OR grouping_id <> grouping_lvl1 * 8 + grouping_lvl2 * 4 + grouping_lvl3 * 2 + grouping_lvl4
   OR (grouping_id = 0) <> is_leaf;

-- 5. Unique keys (PLAN §6), per report
SELECT CASE WHEN count(*) = 0 THEN 'ok' ELSE error(count(*) || ' duplicate keys') END AS unique_keys
FROM (
  SELECT source_file, source_sheet, period, scenario, statement, record_type, entity_code, lvl1, lvl2, lvl3, lvl4, comp_seq, count(*) AS n
  FROM guv GROUP BY ALL HAVING count(*) > 1
);

-- 6. Calc totals recomputed from their definition (PLAN §8 query), within
--    each report — reported, not failed
SELECT count(*) AS calc_total_deviations
FROM (
  SELECT t.source_file, t.source_sheet, t.period, t.scenario, t.statement, t.entity_code, t.lvl1, t.value, SUM(d.comp_sign * g.value) AS recomputed
  FROM guv t
  JOIN guv d ON d.record_type = 'calc_component' AND d.lvl1 = t.lvl1
   AND d.source_file = t.source_file AND d.source_sheet = t.source_sheet AND d.period IS NOT DISTINCT FROM t.period AND d.scenario = t.scenario
   AND d.statement IS NOT DISTINCT FROM t.statement
  JOIN guv g ON g.record_type = 'value' AND g.entity_code = t.entity_code AND g.lvl2 IS NULL
   AND g.source_file = t.source_file AND g.source_sheet = t.source_sheet AND g.period IS NOT DISTINCT FROM t.period AND g.scenario = t.scenario
   AND g.statement IS NOT DISTINCT FROM t.statement
   AND ((d.comp_type = 'section' AND g.lvl1_code = d.comp_code) OR (d.comp_type = 'calc_total' AND g.lvl1 = d.comp_code))
  WHERE t.record_type = 'value' AND t.node_type = 'calc_total'
  GROUP BY t.source_file, t.source_sheet, t.period, t.scenario, t.statement, t.entity_code, t.lvl1, t.value
  HAVING abs(t.value - SUM(d.comp_sign * g.value)) > 0.5
);

-- 7. Summary
SELECT record_type, count(*) AS records, count(DISTINCT entity_code) AS entities,
       count(*) FILTER (WHERE is_manual) AS manual, min(period) AS period,
       count(DISTINCT (source_file, source_sheet, period, scenario)) AS reports
FROM guv GROUP BY record_type ORDER BY record_type;
