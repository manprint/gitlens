import { domainText } from '@/i18n/store'

/*
 * The steps of "How to verify" on a finding, by rule. Rules checked the same way
 * share the entry of the first one; `query` and `config` hold the general steps
 * of their group. The SQL and its comments stay English in every language.
 */
const CHECK_STEPS = {
  'query.regression': [
    'Read the statement in pg_stat_statements: mean_ms is its mean since the last reset; the finding compares the recent mean with the mean of the previous seven days.',
    'Compare the current plan (EXPLAIN below) with the plans kept in Query performance › Plan history: a different join order, a sequential scan instead of an index scan or a lost index usually explain a regression.',
    'Check whether the tables it reads changed a lot since their last analyze: stale statistics lead the planner to a worse plan.',
    'EXPLAIN ANALYZE runs the statement: use it only for a SELECT, ideally on a standby, and only inside the read-only transaction.',
  ],
  'query.slow_mean': [
    'Read the statement in pg_stat_statements: mean_ms and calls tell how slow and how frequent it is.',
    'Read its plan: look for sequential scans of large tables, sorts or hashes spilling to disk and nested loops over many rows.',
    'temp_blks_written above zero means it spills to disk; shared_blks_read much higher than shared_blks_hit means it reads from disk.',
  ],
  'query.total_time_share': [
    'The top statements by total execution time show the share this one takes.',
    'A high share with a low mean time comes from the number of calls: check whether the application runs it more often than needed.',
    'A high share with a high mean time comes from the statement itself: read its plan.',
  ],
  'query.temp_bytes_high': [
    'temp_per_call is what one call writes to temporary files on average; compare it with work_mem.',
    'In the plan, a Sort or Hash node that spills shows "Sort Method: external merge" or "Batches" above 1 in EXPLAIN ANALYZE.',
    'Raising work_mem for this statement alone (SET LOCAL in its transaction) is safer than raising it for the whole instance.',
  ],
  'query.cache_miss_high': [
    'hit_pct is the share of blocks found in shared buffers; a low value means the statement reads from disk.',
    'Compare the size of the tables it reads with shared_buffers: a scan of a table larger than the cache always reads from disk.',
    'An index that narrows the rows read usually helps more than a larger cache.',
  ],
  query: ['Read the statement in pg_stat_statements and its plan.'],
  'table.dead_tuples_high': [
    'dead_pct is the share of dead rows; last_autovacuum tells when autovacuum last cleaned the table.',
    'If autovacuum ran but the dead rows stay, a long transaction or an idle-in-transaction session holds an old snapshot: see the sessions below.',
    'If autovacuum has not run for long, check its per-table settings and whether the autovacuum workers are busy on other tables.',
  ],
  'table.never_autovacuumed': [
    'last_autovacuum empty and autovacuum_count 0 confirm it; n_dead_tup tells whether the table needs it.',
    'A table changed rarely can legitimately never reach the autovacuum threshold; a busy one points to autovacuum disabled for it (reloptions) or for the instance.',
  ],
  'table.autoanalyze_stale': [
    'n_mod_since_analyze is the rows changed since the last analyze; compared with n_live_tup it tells how stale the statistics are.',
    'Stale statistics lead the planner to wrong row estimates: compare estimated and actual rows in EXPLAIN ANALYZE of a query on this table.',
  ],
  'table.wraparound_risk': [
    'xid_age is how far the table is from its last freeze; at autovacuum_freeze_max_age autovacuum forces an aggressive vacuum, at about 2 billion the instance stops accepting writes.',
    'A vacuum already working on it appears in pg_stat_progress_vacuum; if none runs, look for what blocks it (long transactions, prepared transactions, replication slots).',
  ],
  'table.seq_scan_heavy': [
    'seq_scan and seq_tup_read against idx_scan show how the table is read; on a large table many sequential scans are expensive.',
    'Find the statements that read it (second query) and read their plan: a missing index on the filtered columns is the usual cause.',
  ],
  'table.bloat_high': [
    'The advisor estimates bloat from statistics; compare the table size with its live rows.',
    'For a measured value use pgstattuple_approx (extension pgstattuple): it reads the table, so run it off-peak.',
    'Bloat comes back unless dead rows are vacuumed in time: check dead rows and autovacuum history too.',
  ],
  'index.bloat_high': [
    'The advisor estimates bloat from statistics; pgstatindex (extension pgstattuple) measures it: avg_leaf_density far below 90 means a bloated B-tree.',
    'REINDEX CONCURRENTLY rebuilds it without blocking writes.',
  ],
  'index.unused': [
    'idx_scan is the scans since the statistics reset: check stats_reset, a recent reset makes every index look unused.',
    'Scans on a standby are counted only there: run the same query on every standby before dropping it.',
    'An index that enforces a unique or primary key constraint (indisunique, indisprimary) is needed even without scans.',
  ],
  'index.invalid': [
    'indisvalid false: a CREATE INDEX CONCURRENTLY or REINDEX CONCURRENTLY failed or is still running; the planner ignores the index but writes still maintain it.',
    'A build in progress shows in pg_stat_progress_create_index; if none runs, drop the index and create it again.',
  ],
  'index.duplicate': [
    'Indexes with the same definition (same columns, method and predicate) do the same work twice: every write maintains both.',
    'Keep the one that backs a constraint, if any, and drop the other.',
  ],
  'index.redundant_prefix': [
    'An index whose columns are the leading columns of another index is covered by it for most queries.',
    'Check that it is not unique and that its smaller size does not matter to a hot query before dropping it.',
  ],
  'index.divergence': [
    'Run the query on this instance and on the instance named in the finding: the definitions differ or the index exists on one only.',
    'A failover to the other instance changes the plans of the queries that use it.',
  ],
  'index.fk_unindexed': [
    'A foreign key without an index that starts with its columns makes every delete or key update of the referenced table scan the referencing table; an invalid or partial index does not help.',
    'Create an index on the foreign key columns (CREATE INDEX CONCURRENTLY).',
  ],
  'partition.default_has_rows': [
    'Rows in a default partition belong to no declared range: attaching a partition for them later must scan and move them.',
  ],
  'partition.future_missing': [
    'The last partition bounds show how far ahead partitions exist; rows past the last bound go to the default partition or fail.',
  ],
  'partition.parent_not_analyzed': [
    'Autovacuum never analyzes a partitioned parent: without ANALYZE on the parent, queries across partitions plan on default estimates.',
  ],
  'sequence.exhaustion_risk': [
    'used_pct is how much of its range the sequence has used; at 100% nextval fails and inserts stop.',
  ],
  'sequence.column_narrower': [
    'A sequence wider than the column it fills fails on insert when its value outgrows the column type.',
  ],
  'sequence.value_hidden': [
    'last_value is empty for a sequence the monitoring role may not read, or one never used.',
  ],
  'trigger.user_disabled': [
    'tgenabled D means disabled; a disabled constraint trigger stops enforcing its foreign key.',
  ],
  'function.secdef_no_search_path': [
    'A SECURITY DEFINER function without its own search_path runs with the caller’s, who can then put objects of their own in its way.',
  ],
  'function.untracked': [
    'With track_functions none, pg_stat_user_functions stays empty and slow functions cannot be found.',
  ],
  'extension.upgrade_available': [
    'installed_version older than default_version: the packages were upgraded but ALTER EXTENSION … UPDATE was not run in this database.',
  ],
  'postgis.srid_mixed': [
    'srid 0 is an unknown reference system; different srids in one table make spatial comparisons wrong or failing.',
  ],
  'postgis.spatial_unindexed': [
    'A geometry or geography column without a GiST, SP-GiST or BRIN index that starts with it makes every spatial filter scan the whole table.',
  ],
  'bloat.estimate_blind': [
    'Connect as the monitoring role the agent uses: the estimate reads pg_stats, which hides from a role the statistics of the columns it cannot read.',
    'A table is listed when the role has no SELECT on one of its columns (unreadable_columns) or when row security hides rows from it (row_security).',
  ],
  config: [
    'The settings in force, with their source (configuration file, ALTER SYSTEM, default) and whether a restart is pending.',
    'The finding evidence holds the value the advisor compared and its threshold.',
  ],
  'config.drift': [
    'Run the query on every instance of the cluster: the values differ, so a failover changes how the database behaves.',
  ],
  'conn.saturation': [
    'Compare the connections in use with max_connections minus the reserved ones; at the limit new connections fail.',
    'Many idle connections point to a pool that is too large or not shared.',
  ],
  'conn.idle_share_high': [
    'Idle connections hold memory and slots; group them by application and client to find who opens them.',
  ],
  'txn.idle_in_transaction': [
    'A session idle in a transaction holds its locks and its snapshot: dead rows cannot be removed and other sessions may wait.',
    'The application named in application_name left the transaction open; idle_in_transaction_session_timeout ends such sessions.',
  ],
  'txn.long_running': [
    'A long transaction holds its snapshot: vacuum cannot remove the rows deleted after it began.',
  ],
  'txn.prepared_orphan': [
    'A prepared transaction nobody commits or rolls back holds its locks and its snapshot indefinitely.',
    'Only the transaction manager that prepared it should decide: COMMIT PREPARED or ROLLBACK PREPARED with its gid.',
  ],
  'txn.multixact_wraparound_risk': [
    'multixact_age per database is how far it is from its last freeze; the tables below hold the oldest multixact IDs and need a freezing vacuum first.',
  ],
  'txn.wraparound_risk': [
    'xid_age per database is how far it is from its last freeze; vacuum cannot freeze past the oldest snapshot, prepared transaction or replication slot below.',
  ],
  'txn.high_rollback_ratio': [
    'rollback_pct is the share of transactions rolled back; application errors, retries or drivers that roll back by default raise it.',
  ],
  'lock.long_wait': [
    'blocked_by lists the sessions holding the lock; the first of the chain is the one to look at.',
    'Locks › Captured incidents keeps the sessions as they were when the agent saw the wait.',
  ],
  'vacuum.disabled': [
    'autovacuum and track_counts must both be on; tables with autovacuum_enabled=false are left out one by one.',
  ],
  'vacuum.starvation': [
    'All autovacuum workers busy for long means tables wait their turn; the tables with most dead rows are the ones waiting.',
  ],
  'archive.disabled': ['archive_mode off: no WAL archive, so no point-in-time recovery.'],
  'archive.failing': [
    'failed_count rising and last_failed_wal show the archiver failing; the server log holds the archive_command error.',
    'WAL files waiting to be archived stay in pg_wal until archiving succeeds.',
  ],
  'backup.no_basebackup_seen': [
    'The agent sees a base backup only while it streams (pg_basebackup) or while a backup is in progress; a tool that copies files elsewhere is not visible here.',
    'Check your backup tool’s log for the last successful backup.',
  ],
  'wal.directory_large': [
    'pg_wal grows when WAL cannot be removed: a replication slot not consumed, failing archiving, or wal_keep_size and max_wal_size set high.',
  ],
  'standby.recovery_conflicts': [
    'Run it on the standby: each column counts queries cancelled because replay needed what they were reading.',
    'hot_standby_feedback on, or a higher max_standby_streaming_delay, trade bloat on the primary or replay delay for fewer cancellations.',
  ],
  'standby.replay_paused': [
    'Run it on the standby: replay_paused true means WAL is received but not applied, so the standby falls behind.',
    'Someone ran pg_wal_replay_pause() or a recovery target was reached; pg_wal_replay_resume() resumes it (not run here: it changes state).',
  ],
  'subscription.disabled': [
    'Run it on the subscriber, in the subscription’s database: a disabled subscription or no worker pid means nothing is applied.',
    'The error counters rise on every failed apply or table sync; the server log holds the error.',
  ],
  'logical_slot.spill_high': [
    'spill_bytes is decoded data written to disk because a transaction did not fit logical_decoding_work_mem.',
  ],
  'security.monitoring_role_can_write': [
    'Connect as the monitoring role the agent uses: it should be able to read statistics and nothing else.',
    'rolsuper or write privileges on tables mean a leaked agent password can change data.',
  ],
} as const satisfies Record<string, readonly string[]>

export type CheckStepsId = keyof typeof CHECK_STEPS

type Texts<T extends readonly string[]> = { readonly [Index in keyof T]: string }

/** The steps in another language: the same rules, each with as many sentences. */
export type CheckStepTexts = { readonly [Id in CheckStepsId]: Texts<(typeof CHECK_STEPS)[Id]> }

export function checkSteps(id: CheckStepsId): string[] {
  const english: readonly string[] = CHECK_STEPS[id]
  return english.map((step, index) =>
    domainText(step, (domain) => (domain.checkSteps[id] as readonly string[])[index]),
  )
}
