import { isTruncatedQuery } from './format'
import type { FindingRecord } from './findings'
import { checkSteps } from './findingSteps'
import { findingSubject, type FindingSubject } from './findingSubject'
import { quoteIdent } from './sqlIdent'

/*
 * How to confirm a finding on the database itself: the steps and a read-only
 * SQL script, filled in with the finding's database, statement or object.
 * Every script runs inside BEGIN TRANSACTION READ ONLY … ROLLBACK and reads
 * only catalogs and statistics views; nothing here changes the database.
 */

export interface FindingCheck {
  /** The database to connect to; null when any database of the instance does. */
  database: string | null
  steps: string[]
  sql: string
}

type CheckSource = Pick<
  FindingRecord,
  'rule_id' | 'datname' | 'object_name' | 'instance_id' | 'cluster_id' | 'query_text' | 'scope'
>

interface Context {
  db: string | null
  subject: FindingSubject
  /** The statement's queryid, or null. */
  queryid: string | null
  /** The object as a quoted SQL literal of its qualified name, or null. */
  rel: string | null
}

/** A SQL string literal. */
export function sqlLiteral(value: string): string {
  return `'${value.replace(/'/g, "''")}'`
}

/** `schema.name` as the literal of its quoted form, for `::regclass`. */
function relationLiteral(name: string): string | null {
  const dot = name.indexOf('.')
  if (dot <= 0 || dot === name.length - 1 || /\s/.test(name)) return null
  return sqlLiteral(`${quoteIdent(name.slice(0, dot))}.${quoteIdent(name.slice(dot + 1))}`)
}

function script(...parts: string[]): string {
  return ['BEGIN TRANSACTION READ ONLY;', '', ...parts, 'ROLLBACK;'].join('\n')
}

function block(comment: string, sql: string): string {
  return `-- ${comment}\n${sql}\n`
}

const settings = (...names: string[]) =>
  `SELECT name, setting, unit, source, pending_restart\n  FROM pg_settings\n WHERE name IN (${names.map(sqlLiteral).join(', ')})\n ORDER BY name;`

// ---- statements -----------------------------------------------------------

function statementStats(ctx: Context): string {
  const db = ctx.db ? sqlLiteral(ctx.db) : 'current_database()'
  return block(
    'The statement in pg_stat_statements (since its last reset); run it in a database where the extension is installed.',
    `SELECT calls,
       round(mean_exec_time::numeric, 1)  AS mean_ms,
       round(total_exec_time::numeric, 1) AS total_ms,
       rows, shared_blks_hit, shared_blks_read, temp_blks_written,
       query
  FROM pg_stat_statements
 WHERE queryid = ${ctx.queryid}
   AND dbid = (SELECT oid FROM pg_database WHERE datname = ${db});`,
  )
}

function explainBlock(subject: FindingSubject): string {
  if (subject.kind !== 'statement' || subject.text === null) {
    return block(
      'The statement text is no longer kept: take it from your application or the server log, then',
      'EXPLAIN <statement>;',
    )
  }
  if (isTruncatedQuery(subject.text)) {
    return block(
      'The text kept is cut at track_activity_query_size: take the full statement from your application or the server log, then',
      'EXPLAIN <statement>;',
    )
  }
  const text = subject.text.trim().replace(/;\s*$/, '')
  const params = Math.max(0, ...[...text.matchAll(/\$(\d+)/g)].map((m) => Number(m[1])))
  if (params === 0) {
    return block(
      'The plan the planner picks now, without running the statement.',
      `EXPLAIN\n${text};`,
    )
  }
  return block(
    'The plan the planner picks now for any value of the $n parameters (a generic plan), without running the statement; PREPARE only plans it, DEALLOCATE drops it.',
    `SET LOCAL plan_cache_mode = force_generic_plan;
PREPARE pglens_check AS
${text};
EXPLAIN EXECUTE pglens_check(${Array.from({ length: params }, () => 'NULL').join(', ')});
DEALLOCATE pglens_check;`,
  )
}

const staleStats = block(
  'Statistics of the tables the plan reads: many changes since the last analyze make the planner guess.',
  `SELECT schemaname, relname, n_live_tup, n_mod_since_analyze,
       last_analyze, last_autoanalyze
  FROM pg_stat_user_tables
 ORDER BY n_mod_since_analyze DESC
 LIMIT 10;`,
)

function statementCheck(ruleId: string, ctx: Context): FindingCheck | null {
  if (ctx.queryid === null) return null
  const stats = statementStats(ctx)
  const explain = explainBlock(ctx.subject)
  switch (ruleId) {
    case 'query.regression':
      return {
        database: ctx.db,
        steps: checkSteps('query.regression'),
        sql: script(stats, explain, staleStats),
      }
    case 'query.slow_mean':
      return {
        database: ctx.db,
        steps: checkSteps('query.slow_mean'),
        sql: script(stats, explain),
      }
    case 'query.total_time_share':
      return {
        database: ctx.db,
        steps: checkSteps('query.total_time_share'),
        sql: script(
          stats,
          block(
            'The ten statements that take the most execution time, with their share.',
            `SELECT queryid, calls,
       round(total_exec_time::numeric) AS total_ms,
       round((100 * total_exec_time / sum(total_exec_time) OVER ())::numeric, 1) AS share_pct,
       left(query, 80) AS query
  FROM pg_stat_statements
 ORDER BY total_exec_time DESC
 LIMIT 10;`,
          ),
          explain,
        ),
      }
    case 'query.temp_bytes_high':
      return {
        database: ctx.db,
        steps: checkSteps('query.temp_bytes_high'),
        sql: script(
          block(
            'Temporary bytes this statement writes per call, and the work_mem in force.',
            `SELECT calls, temp_blks_written,
       pg_size_pretty(temp_blks_written * current_setting('block_size')::bigint / NULLIF(calls, 0)) AS temp_per_call,
       current_setting('work_mem') AS work_mem,
       query
  FROM pg_stat_statements
 WHERE queryid = ${ctx.queryid};`,
          ),
          explain,
        ),
      }
    case 'query.cache_miss_high':
      return {
        database: ctx.db,
        steps: checkSteps('query.cache_miss_high'),
        sql: script(
          block(
            'Blocks found in shared buffers and read from disk by this statement.',
            `SELECT calls, shared_blks_hit, shared_blks_read,
       round(100.0 * shared_blks_hit / NULLIF(shared_blks_hit + shared_blks_read, 0), 1) AS hit_pct,
       current_setting('shared_buffers') AS shared_buffers,
       query
  FROM pg_stat_statements
 WHERE queryid = ${ctx.queryid};`,
          ),
          explain,
        ),
      }
  }
  return {
    database: ctx.db,
    steps: checkSteps('query'),
    sql: script(stats, explain),
  }
}

// ---- tables and indexes ---------------------------------------------------

const xminHolders = block(
  'Sessions whose snapshot keeps dead rows from being removed (oldest first).',
  `SELECT pid, usename, application_name, state, xact_start,
       age(backend_xmin) AS xmin_age, left(query, 80) AS query
  FROM pg_stat_activity
 WHERE backend_xmin IS NOT NULL
 ORDER BY age(backend_xmin) DESC
 LIMIT 5;`,
)

function tableStats(rel: string): string {
  return block(
    'Row counts, vacuum and analyze history of the table.',
    `SELECT schemaname, relname, n_live_tup, n_dead_tup,
       round(100.0 * n_dead_tup / NULLIF(n_live_tup + n_dead_tup, 0), 1) AS dead_pct,
       n_mod_since_analyze, last_vacuum, last_autovacuum, last_analyze, last_autoanalyze,
       autovacuum_count, autoanalyze_count,
       pg_size_pretty(pg_total_relation_size(relid)) AS total_size
  FROM pg_stat_user_tables
 WHERE relid = ${rel}::regclass;`,
  )
}

function relOptions(rel: string): string {
  return block(
    'Per-table settings (an autovacuum_enabled=false here turns autovacuum off for this table).',
    `SELECT oid::regclass AS relation, reloptions FROM pg_class WHERE oid = ${rel}::regclass;`,
  )
}

function indexDefinition(rel: string): string {
  return block(
    'The index, its definition, size, scans and whether it enforces a constraint.',
    `SELECT s.relname AS table_name, s.indexrelname AS index_name,
       pg_get_indexdef(s.indexrelid) AS definition,
       pg_size_pretty(pg_relation_size(s.indexrelid)) AS size,
       s.idx_scan, i.indisunique, i.indisprimary, i.indisvalid
  FROM pg_stat_user_indexes s
  JOIN pg_index i USING (indexrelid)
 WHERE s.indexrelid = ${rel}::regclass;`,
  )
}

function tableIndexes(tableExpr: string): string {
  return block(
    'Every index of the table with its definition and size.',
    `SELECT indexrelid::regclass AS index_name,
       pg_get_indexdef(indexrelid) AS definition,
       pg_size_pretty(pg_relation_size(indexrelid)) AS size,
       indisunique, indisprimary
  FROM pg_index
 WHERE indrelid = ${tableExpr}
 ORDER BY 2;`,
  )
}

const statsReset = block(
  'Since when the statistics count (a recent reset makes every counter small).',
  'SELECT stats_reset FROM pg_stat_database WHERE datname = current_database();',
)

function relationCheck(ruleId: string, ctx: Context): FindingCheck | null {
  const rel = ctx.rel
  const db = ctx.db
  switch (ruleId) {
    case 'table.dead_tuples_high':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('table.dead_tuples_high'),
        sql: script(tableStats(rel), xminHolders, relOptions(rel)),
      }
    case 'table.never_autovacuumed':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('table.never_autovacuumed'),
        sql: script(
          tableStats(rel),
          relOptions(rel),
          settings(
            'autovacuum',
            'track_counts',
            'autovacuum_vacuum_threshold',
            'autovacuum_vacuum_scale_factor',
          ),
        ),
      }
    case 'table.autoanalyze_stale':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('table.autoanalyze_stale'),
        sql: script(
          tableStats(rel),
          settings('autovacuum_analyze_threshold', 'autovacuum_analyze_scale_factor'),
          relOptions(rel),
        ),
      }
    case 'table.wraparound_risk':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('table.wraparound_risk'),
        sql: script(
          block(
            'Transaction id and multixact age of the table.',
            `SELECT oid::regclass AS table_name,
       age(relfrozenxid) AS xid_age, mxid_age(relminmxid) AS mxid_age,
       current_setting('autovacuum_freeze_max_age') AS freeze_max_age
  FROM pg_class
 WHERE oid = ${rel}::regclass;`,
          ),
          block(
            'A vacuum running on the table now.',
            `SELECT pid, phase, heap_blks_scanned, heap_blks_total\n  FROM pg_stat_progress_vacuum\n WHERE relid = ${rel}::regclass;`,
          ),
          xminHolders,
        ),
      }
    case 'table.seq_scan_heavy':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('table.seq_scan_heavy'),
        sql: script(
          block(
            'How the table is read.',
            `SELECT seq_scan, seq_tup_read, idx_scan, n_live_tup,
       pg_size_pretty(pg_relation_size(relid)) AS size
  FROM pg_stat_user_tables
 WHERE relid = ${rel}::regclass;`,
          ),
          block(
            'Statements that name the table, by total time (needs pg_stat_statements).',
            `SELECT queryid, calls, round(mean_exec_time::numeric, 1) AS mean_ms, left(query, 100) AS query
  FROM pg_stat_statements
 WHERE query ILIKE ${sqlLiteral(`%${(ctx.subject.kind === 'object' ? ctx.subject.name : '').split('.').pop() ?? ''}%`)}
 ORDER BY total_exec_time DESC
 LIMIT 10;`,
          ),
        ),
      }
    case 'table.bloat_high':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('table.bloat_high'),
        sql: script(
          tableStats(rel),
          block(
            'Measured free and dead space (needs the pgstattuple extension; reads the table).',
            `-- SELECT * FROM pgstattuple_approx(${rel}::regclass);`,
          ),
        ),
      }
    case 'index.bloat_high':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('index.bloat_high'),
        sql: script(
          indexDefinition(rel),
          block(
            'Measured density (needs the pgstattuple extension; reads the index).',
            `-- SELECT * FROM pgstatindex(${rel}::regclass);`,
          ),
        ),
      }
    case 'index.unused':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('index.unused'),
        sql: script(indexDefinition(rel), statsReset),
      }
    case 'index.invalid':
    case 'partition.index_invalid':
      return {
        database: db,
        steps: checkSteps('index.invalid'),
        sql: script(
          block(
            'Invalid indexes of this database.',
            `SELECT indexrelid::regclass AS index_name, indrelid::regclass AS table_name,
       pg_get_indexdef(indexrelid) AS definition
  FROM pg_index
 WHERE NOT indisvalid;`,
          ),
          block(
            'Index builds running now.',
            'SELECT pid, relid::regclass, index_relid::regclass, phase FROM pg_stat_progress_create_index;',
          ),
        ),
      }
    case 'index.duplicate':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('index.duplicate'),
        sql: script(tableIndexes(`${rel}::regclass`)),
      }
    case 'index.redundant_prefix':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('index.redundant_prefix'),
        sql: script(
          tableIndexes(`(SELECT indrelid FROM pg_index WHERE indexrelid = ${rel}::regclass)`),
        ),
      }
    case 'index.divergence':
      if (!rel) return null
      return {
        database: db,
        steps: checkSteps('index.divergence'),
        sql: script(
          block(
            'The index definition on this instance.',
            `SELECT pg_get_indexdef(${rel}::regclass);`,
          ),
        ),
      }
    case 'index.fk_unindexed':
      return {
        database: db,
        steps: checkSteps('index.fk_unindexed'),
        sql: script(
          block(
            'Foreign keys whose columns no valid, non-partial B-tree or hash index starts with.',
            `SELECT c.conrelid::regclass AS table_name, c.conname,
       pg_get_constraintdef(c.oid) AS definition
  FROM pg_constraint c
 WHERE c.contype = 'f'
   AND c.conparentid = 0
   AND NOT EXISTS (
         SELECT 1
           FROM pg_index i
           JOIN pg_class ic ON ic.oid = i.indexrelid
           JOIN pg_am am ON am.oid = ic.relam
          WHERE i.indrelid = c.conrelid
            AND i.indisvalid AND i.indpred IS NULL
            AND am.amname IN ('btree', 'hash')
            AND cardinality(c.conkey) <= i.indnkeyatts
            AND (i.indkey::int2[])[0:cardinality(c.conkey) - 1] @> c.conkey)
 ORDER BY 1, 2;`,
          ),
        ),
      }
  }
  return null
}

// ---- catalog --------------------------------------------------------------

function catalogCheck(ruleId: string, ctx: Context): FindingCheck | null {
  const db = ctx.db
  const one = (steps: string[], ...parts: string[]): FindingCheck => ({
    database: db,
    steps,
    sql: script(...parts),
  })
  switch (ruleId) {
    case 'partition.default_has_rows':
      return one(
        checkSteps('partition.default_has_rows'),
        block(
          'Default partitions and their estimated rows.',
          `SELECT p.partrelid::regclass AS parent, p.partdefid::regclass AS default_partition,
       c.reltuples::bigint AS estimated_rows
  FROM pg_partitioned_table p
  JOIN pg_class c ON c.oid = p.partdefid;`,
        ),
      )
    case 'partition.future_missing':
      return one(
        checkSteps('partition.future_missing'),
        block(
          'Partitions of each partitioned table with their bounds.',
          `SELECT i.inhparent::regclass AS parent, c.oid::regclass AS partition_name,
       pg_get_expr(c.relpartbound, c.oid) AS bounds
  FROM pg_inherits i
  JOIN pg_class c ON c.oid = i.inhrelid
  JOIN pg_partitioned_table p ON p.partrelid = i.inhparent
 ORDER BY 1, 3;`,
        ),
      )
    case 'partition.parent_not_analyzed':
      return one(
        checkSteps('partition.parent_not_analyzed'),
        block(
          'Partitioned tables and their last analyze.',
          `SELECT c.oid::regclass AS parent, s.last_analyze, s.last_autoanalyze
  FROM pg_class c
  LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid
 WHERE c.relkind = 'p';`,
        ),
      )
    case 'sequence.exhaustion_risk':
      return one(
        checkSteps('sequence.exhaustion_risk'),
        block(
          'Sequences by used share of their range.',
          `SELECT schemaname, sequencename, data_type, last_value, max_value,
       round(100.0 * last_value / max_value, 1) AS used_pct
  FROM pg_sequences
 ORDER BY used_pct DESC NULLS LAST
 LIMIT 10;`,
        ),
      )
    case 'sequence.column_narrower':
      return one(
        checkSteps('sequence.column_narrower'),
        block(
          'Columns fed by a sequence, with both types.',
          `SELECT d.refobjid::regclass AS table_name, a.attname AS column_name,
       format_type(a.atttypid, a.atttypmod) AS column_type,
       s.seqrelid::regclass AS sequence_name, s.seqtypid::regtype AS sequence_type
  FROM pg_depend d
  JOIN pg_sequence s ON s.seqrelid = d.objid
  JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid
 WHERE d.classid = 'pg_class'::regclass
   AND d.refclassid = 'pg_class'::regclass
   AND d.deptype IN ('a', 'i');`,
        ),
      )
    case 'sequence.value_hidden':
      return one(
        checkSteps('sequence.value_hidden'),
        block(
          'Sequences whose value the current role cannot see.',
          `SELECT schemaname, sequencename,
       has_sequence_privilege(format('%I.%I', schemaname, sequencename), 'SELECT') AS can_read
  FROM pg_sequences
 WHERE last_value IS NULL;`,
        ),
      )
    case 'trigger.user_disabled':
    case 'trigger.constraint_disabled':
      return one(
        checkSteps('trigger.user_disabled'),
        block(
          'Disabled triggers.',
          `SELECT tgrelid::regclass AS table_name, tgname, tgenabled, tgisinternal,
       tgconstraint <> 0 AS constraint_trigger
  FROM pg_trigger
 WHERE tgenabled = 'D'
 ORDER BY 1, 2;`,
        ),
      )
    case 'function.secdef_no_search_path':
      return one(
        checkSteps('function.secdef_no_search_path'),
        block(
          'SECURITY DEFINER functions without a search_path setting.',
          `SELECT p.oid::regprocedure AS function_name, pg_get_userbyid(p.proowner) AS owner, p.proconfig
  FROM pg_proc p
  JOIN pg_namespace n ON n.oid = p.pronamespace
 WHERE p.prosecdef
   AND n.nspname NOT IN ('pg_catalog', 'information_schema')
   AND NOT EXISTS (SELECT 1 FROM unnest(coalesce(p.proconfig, '{}')) c WHERE c LIKE 'search_path=%');`,
        ),
      )
    case 'function.untracked':
      return one(
        checkSteps('function.untracked'),
        settings('track_functions'),
        block(
          'User functions by language.',
          `SELECT l.lanname, count(*) AS functions
  FROM pg_proc p
  JOIN pg_language l ON l.oid = p.prolang
  JOIN pg_namespace n ON n.oid = p.pronamespace
 WHERE n.nspname NOT IN ('pg_catalog', 'information_schema')
 GROUP BY 1;`,
        ),
      )
    case 'extension.upgrade_available':
    case 'postgis.upgrade_available':
      return one(
        checkSteps('extension.upgrade_available'),
        block(
          'Installed extensions behind their packaged version.',
          `SELECT name, installed_version, default_version
  FROM pg_available_extensions
 WHERE installed_version IS NOT NULL
   AND installed_version <> default_version;`,
        ),
      )
    case 'postgis.srid_mixed':
    case 'postgis.srid_unknown':
      return one(
        checkSteps('postgis.srid_mixed'),
        block(
          'Geometry columns and their reference systems.',
          `SELECT f_table_schema, f_table_name, f_geometry_column, srid, type
  FROM geometry_columns
 ORDER BY srid, 1, 2;`,
        ),
      )
    case 'postgis.spatial_unindexed':
      return one(
        checkSteps('postgis.spatial_unindexed'),
        block(
          'Geometry and geography columns no valid, non-partial spatial index starts with.',
          `SELECT a.attrelid::regclass AS table_name, a.attname AS column_name, t.typname AS type
  FROM pg_extension e
  JOIN pg_type t ON t.typnamespace = e.extnamespace AND t.typname IN ('geometry', 'geography')
  JOIN pg_attribute a ON a.atttypid = t.oid AND a.attnum > 0 AND NOT a.attisdropped
  JOIN pg_class c ON c.oid = a.attrelid AND c.relkind IN ('r', 'p', 'm') AND NOT c.relispartition
 WHERE e.extname = 'postgis'
   AND NOT EXISTS (
         SELECT 1
           FROM pg_index i
           JOIN pg_class ic ON ic.oid = i.indexrelid
           JOIN pg_am am ON am.oid = ic.relam
          WHERE i.indrelid = a.attrelid
            AND i.indisvalid AND i.indpred IS NULL
            AND i.indkey[0] = a.attnum
            AND am.amname IN ('gist', 'spgist', 'brin'))
 ORDER BY 1, 2;`,
        ),
      )
    case 'bloat.estimate_blind':
      return one(
        checkSteps('bloat.estimate_blind'),
        block(
          'Tables whose column statistics the current role cannot read, largest first.',
          `SELECT c.oid::regclass AS table_name, pg_size_pretty(pg_table_size(c.oid)) AS size,
       c.relrowsecurity AND row_security_active(c.oid) AS row_security,
       (SELECT string_agg(a.attname, ', ' ORDER BY a.attnum)
          FROM pg_attribute a
         WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
           AND NOT has_column_privilege(c.oid, a.attnum, 'SELECT')) AS unreadable_columns
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind = 'r' AND c.relpersistence <> 't'
   AND n.nspname NOT IN ('pg_catalog', 'information_schema')
   AND (c.relrowsecurity AND row_security_active(c.oid)
        OR EXISTS (SELECT 1 FROM pg_attribute a
                    WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
                      AND NOT has_column_privilege(c.oid, a.attnum, 'SELECT')))
 ORDER BY c.relpages DESC
 LIMIT 20;`,
        ),
      )
  }
  return null
}

// ---- instance -------------------------------------------------------------

const CONFIG_SETTINGS: Record<string, string[]> = {
  'config.checkpoints_too_frequent': [
    'max_wal_size',
    'checkpoint_timeout',
    'checkpoint_completion_target',
  ],
  'config.effective_cache_size_mismatch': ['effective_cache_size', 'shared_buffers'],
  'config.fsync_off': ['fsync'],
  'config.full_page_writes_off': ['full_page_writes'],
  'config.maintenance_work_mem_low': ['maintenance_work_mem', 'autovacuum_work_mem'],
  'config.max_connections_high': ['max_connections', 'work_mem'],
  'config.shared_buffers_high': ['shared_buffers', 'effective_cache_size'],
  'config.shared_buffers_low': ['shared_buffers', 'effective_cache_size'],
  'config.track_io_timing_off': ['track_io_timing'],
  'config.wal_keep_size_low': ['wal_keep_size', 'max_slot_wal_keep_size'],
  'config.work_mem_low': ['work_mem', 'max_connections'],
  'config.work_mem_oversized': ['work_mem', 'max_connections', 'hash_mem_multiplier'],
}

const activityByState = block(
  'Client connections by state, with max_connections.',
  `SELECT state, count(*) AS connections,
       current_setting('max_connections') AS max_connections
  FROM pg_stat_activity
 WHERE backend_type = 'client backend'
 GROUP BY state
 ORDER BY 2 DESC;`,
)

function instanceCheck(ruleId: string, ctx: Context): FindingCheck | null {
  const one = (steps: string[], ...parts: string[]): FindingCheck => ({
    database: null,
    steps,
    sql: script(...parts),
  })
  const configNames = CONFIG_SETTINGS[ruleId]
  if (configNames) {
    const extra: string[] = []
    if (ruleId === 'config.checkpoints_too_frequent') {
      extra.push(
        block(
          'Checkpoints started by time and requested by WAL volume: pg_stat_checkpointer from PostgreSQL 17, pg_stat_bgwriter before.',
          `SELECT (xpath('//num_timed/text()', x))[1]::text::bigint     AS num_timed,
       (xpath('//num_requested/text()', x))[1]::text::bigint AS num_requested
  FROM query_to_xml(
         CASE WHEN current_setting('server_version_num')::int >= 170000
              THEN 'SELECT num_timed, num_requested FROM pg_stat_checkpointer'
              ELSE 'SELECT checkpoints_timed AS num_timed, checkpoints_req AS num_requested FROM pg_stat_bgwriter'
         END, false, true, '') AS q(x);`,
        ),
      )
    }
    if (ruleId === 'config.max_connections_high') extra.push(activityByState)
    return one(checkSteps('config'), settings(...configNames), ...extra)
  }
  switch (ruleId) {
    case 'config.drift': {
      const name = ctx.subject.kind === 'setting' ? ctx.subject.name : null
      return one(
        checkSteps('config.drift'),
        name
          ? settings(name)
          : block(
              'Settings changed from their defaults.',
              "SELECT name, setting, source FROM pg_settings WHERE source <> 'default' ORDER BY name;",
            ),
      )
    }
    case 'conn.saturation':
      return one(
        checkSteps('conn.saturation'),
        activityByState,
        settings('max_connections', 'superuser_reserved_connections', 'reserved_connections'),
      )
    case 'conn.idle_share_high':
      return one(
        checkSteps('conn.idle_share_high'),
        block(
          'Idle connections by application and client.',
          `SELECT application_name, client_addr, usename, count(*) AS idle
  FROM pg_stat_activity
 WHERE state = 'idle' AND backend_type = 'client backend'
 GROUP BY 1, 2, 3
 ORDER BY 4 DESC
 LIMIT 10;`,
        ),
      )
    case 'txn.idle_in_transaction':
      return one(
        checkSteps('txn.idle_in_transaction'),
        block(
          'Sessions idle in a transaction, oldest first.',
          `SELECT pid, usename, application_name, client_addr,
       now() - xact_start   AS transaction_age,
       now() - state_change AS idle_for,
       left(query, 100)     AS last_statement
  FROM pg_stat_activity
 WHERE state LIKE 'idle in transaction%'
 ORDER BY xact_start;`,
        ),
      )
    case 'txn.long_running':
      return one(
        checkSteps('txn.long_running'),
        block(
          'Open transactions, oldest first.',
          `SELECT pid, usename, application_name, state,
       now() - xact_start AS transaction_age,
       wait_event_type, wait_event, left(query, 100) AS query
  FROM pg_stat_activity
 WHERE xact_start IS NOT NULL
 ORDER BY xact_start
 LIMIT 10;`,
        ),
      )
    case 'txn.prepared_orphan':
      return one(
        checkSteps('txn.prepared_orphan'),
        block(
          'Prepared transactions, oldest first.',
          'SELECT gid, prepared, owner, database, age(transaction) AS xid_age FROM pg_prepared_xacts ORDER BY prepared;',
        ),
      )
    case 'txn.multixact_wraparound_risk':
      return one(
        checkSteps('txn.multixact_wraparound_risk'),
        block(
          'Multixact ID age per database.',
          `SELECT datname, mxid_age(datminmxid) AS multixact_age FROM pg_database ORDER BY 2 DESC;`,
        ),
        block(
          'Tables with the oldest multixact IDs.',
          `SELECT c.oid::regclass AS relation, mxid_age(c.relminmxid) AS multixact_age
  FROM pg_class c WHERE c.relkind IN ('r','m','t') AND c.relminmxid <> '0'
 ORDER BY 2 DESC LIMIT 20;`,
        ),
      )
    case 'txn.wraparound_risk':
      return one(
        checkSteps('txn.wraparound_risk'),
        block(
          'Transaction id age per database.',
          `SELECT datname, age(datfrozenxid) AS xid_age, mxid_age(datminmxid) AS mxid_age,
       current_setting('autovacuum_freeze_max_age') AS freeze_max_age
  FROM pg_database
 ORDER BY 2 DESC;`,
        ),
        xminHolders,
        block(
          'Prepared transactions and replication slots holding an old xmin.',
          `SELECT gid, age(transaction) FROM pg_prepared_xacts;
SELECT slot_name, active, age(xmin) AS xmin_age, age(catalog_xmin) AS catalog_xmin_age FROM pg_replication_slots;`,
        ),
      )
    case 'txn.high_rollback_ratio':
      return one(
        checkSteps('txn.high_rollback_ratio'),
        block(
          'Commits and rollbacks per database.',
          `SELECT datname, xact_commit, xact_rollback,
       round(100.0 * xact_rollback / NULLIF(xact_commit + xact_rollback, 0), 1) AS rollback_pct,
       stats_reset
  FROM pg_stat_database
 WHERE datname IS NOT NULL
 ORDER BY 4 DESC NULLS LAST;`,
        ),
      )
    case 'lock.long_wait':
      return one(
        checkSteps('lock.long_wait'),
        block(
          'Sessions waiting for a lock and who blocks them.',
          `SELECT pid, usename, application_name, wait_event_type, wait_event,
       now() - query_start AS waiting_for,
       pg_blocking_pids(pid) AS blocked_by,
       left(query, 100) AS query
  FROM pg_stat_activity
 WHERE cardinality(pg_blocking_pids(pid)) > 0
 ORDER BY query_start;`,
        ),
      )
    case 'vacuum.disabled':
      return one(
        checkSteps('vacuum.disabled'),
        settings('autovacuum', 'track_counts'),
        block(
          'Tables with autovacuum turned off.',
          "SELECT oid::regclass AS table_name, reloptions FROM pg_class WHERE reloptions::text LIKE '%autovacuum_enabled=false%' OR reloptions::text LIKE '%autovacuum_enabled=off%';",
        ),
      )
    case 'vacuum.starvation':
      return one(
        checkSteps('vacuum.starvation'),
        block(
          'Vacuums running now.',
          'SELECT pid, datname, relid::regclass AS table_name, phase, heap_blks_scanned, heap_blks_total FROM pg_stat_progress_vacuum;',
        ),
        settings('autovacuum_max_workers', 'autovacuum_naptime', 'autovacuum_vacuum_cost_limit'),
        block(
          'Tables with the most dead rows (in the database you are connected to).',
          'SELECT schemaname, relname, n_dead_tup, last_autovacuum FROM pg_stat_user_tables ORDER BY n_dead_tup DESC LIMIT 10;',
        ),
      )
    case 'archive.disabled':
      return one(
        checkSteps('archive.disabled'),
        settings('archive_mode', 'archive_command', 'archive_library', 'wal_level'),
      )
    case 'archive.failing':
    case 'archive.stalled':
      return one(
        checkSteps('archive.failing'),
        block(
          'Archiver status.',
          `SELECT archived_count, last_archived_wal, last_archived_time,
       failed_count, last_failed_wal, last_failed_time, stats_reset
  FROM pg_stat_archiver;`,
        ),
        settings('archive_mode', 'archive_timeout'),
      )
    case 'backup.no_basebackup_seen':
    case 'backup.no_strategy':
      return one(
        checkSteps('backup.no_basebackup_seen'),
        block(
          'Base backups streaming now.',
          'SELECT pid, phase, backup_total, backup_streamed FROM pg_stat_progress_basebackup;',
        ),
        block(
          'Archiver status: a backup strategy usually archives WAL.',
          'SELECT archived_count, last_archived_time, failed_count FROM pg_stat_archiver;',
        ),
      )
    case 'wal.directory_large':
      return one(
        checkSteps('wal.directory_large'),
        block(
          'Size of pg_wal (needs pg_monitor).',
          'SELECT count(*) AS files, pg_size_pretty(sum(size)) AS size FROM pg_ls_waldir();',
        ),
        block(
          'WAL retained by each replication slot (on a primary).',
          `SELECT slot_name, slot_type, active,
       pg_size_pretty(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)) AS retained
  FROM pg_replication_slots
 ORDER BY pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn) DESC NULLS LAST;`,
        ),
        block(
          'Archiver failures.',
          'SELECT failed_count, last_failed_wal, last_failed_time FROM pg_stat_archiver;',
        ),
      )
    case 'standby.recovery_conflicts':
      return one(
        checkSteps('standby.recovery_conflicts'),
        block(
          'Recovery conflicts per database (on the standby).',
          'SELECT datname, confl_tablespace, confl_lock, confl_snapshot, confl_bufferpin, confl_deadlock FROM pg_stat_database_conflicts;',
        ),
        settings(
          'hot_standby_feedback',
          'max_standby_streaming_delay',
          'max_standby_archive_delay',
        ),
      )
    case 'standby.replay_paused':
      return one(
        checkSteps('standby.replay_paused'),
        block(
          'Replay state of the standby.',
          `SELECT pg_is_in_recovery() AS in_recovery,
       CASE WHEN pg_is_in_recovery() THEN pg_is_wal_replay_paused() END AS replay_paused,
       pg_last_wal_receive_lsn() AS received, pg_last_wal_replay_lsn() AS replayed,
       now() - pg_last_xact_replay_timestamp() AS replay_delay;`,
        ),
      )
    case 'subscription.disabled':
    case 'subscription.errors':
    case 'subscription.not_receiving':
      return one(
        checkSteps('subscription.disabled'),
        block(
          'Subscriptions, their worker and last message.',
          `SELECT s.subname, s.subenabled, st.pid, st.received_lsn,
       st.last_msg_receipt_time, st.latest_end_time
  FROM pg_subscription s
  LEFT JOIN pg_stat_subscription st ON st.subid = s.oid;`,
        ),
        block(
          'Apply and sync errors (a view of PostgreSQL 15 and later: before, this last query fails).',
          'SELECT * FROM pg_stat_subscription_stats;',
        ),
      )
    case 'logical_slot.spill_high':
      return one(
        checkSteps('logical_slot.spill_high'),
        block(
          'Spill per logical slot (a view of PostgreSQL 14 and later).',
          'SELECT slot_name, spill_txns, spill_count, pg_size_pretty(spill_bytes) AS spilled, stats_reset FROM pg_stat_replication_slots;',
        ),
        settings('logical_decoding_work_mem'),
      )
    case 'security.monitoring_role_can_write':
    case 'security.monitoring_role_read_only_off':
      return one(
        checkSteps('security.monitoring_role_can_write'),
        block(
          'Attributes of the current role.',
          `SELECT rolname, rolsuper, rolcreaterole, rolcreatedb, rolreplication, rolbypassrls, rolconfig
  FROM pg_roles
 WHERE rolname = current_user;`,
        ),
        block(
          'Write privileges the current role holds on tables.',
          `SELECT table_schema, table_name, privilege_type
  FROM information_schema.role_table_grants
 WHERE grantee = current_user AND privilege_type <> 'SELECT'
 LIMIT 20;`,
        ),
        settings('default_transaction_read_only'),
      )
  }
  return null
}

/** The steps and read-only SQL that confirm `finding` on the database, or null for a rule with none. */
export function findingCheck(finding: CheckSource): FindingCheck | null {
  const subject = findingSubject(finding)
  const ctx: Context = {
    db: finding.datname === '' ? null : (finding.datname ?? null),
    subject,
    queryid: subject.kind === 'statement' ? subject.queryid : null,
    rel: subject.kind === 'object' ? relationLiteral(subject.name) : null,
  }
  const rule = finding.rule_id
  if (rule.startsWith('query.')) return statementCheck(rule, ctx)
  return relationCheck(rule, ctx) ?? catalogCheck(rule, ctx) ?? instanceCheck(rule, ctx)
}
