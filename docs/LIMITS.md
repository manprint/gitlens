# What pglens does not do

pglens is an observability and analysis backend. Its measurements and advice
are deliberately bounded: a missing observation is not evidence that the
underlying PostgreSQL condition is healthy.

## 1. Backups and recovery

pglens observes PostgreSQL archiving: archived and failed WAL segments, the age
of the last successful and failed archive, and the segments waiting in
`archive_status`. It sees a base backup only while one runs, in
`pg_stat_progress_basebackup`, sampled once a minute: a shorter backup, or one
taken outside the replication protocol (file-level tools, storage snapshots),
is never seen. It does not verify that a base backup succeeded, that a restore
works, that an archive destination is readable, or that a backup is
restorable. No pglens archiver metric is proof of recovery readiness.

## 2. Bloat is an estimate by default

Scheduled bloat is a statistics-based estimate of table heaps, computed from
`pg_stats`. It can be wrong in either direction, especially for wide rows,
heavily TOASTed rows, or stale statistics. It skips tables never analysed and
every table with a column the monitoring role cannot read (PostgreSQL hides
that column's statistics), which at T0 is usually every table; the tables
reported as hidden this way are those of 1 MiB or more. Btree indexes are
estimated too (valid, not partial, no expression, every column with visible
statistics), from their table's live tuple count, so `index.bloat_high`
evaluates those; other index types get no estimate. The exact figure requires the optional `pgstattuple`
extension, installed by an administrator, and is collected on demand only, at
T1; that operation performs a full relation scan.

## 3. pglens never plans a statement on its own

A plan is taken in two ways. With the log reader on and `auto_explain` loaded
on the target, pglens stores the plans PostgreSQL itself writes to its log: only
statements slower than `auto_explain.log_min_duration`, and only as long as the
lines reach the agent. Every other plan is captured on request, from the
normalized statement text in
`pg_stat_statements`, which replaces every constant with a placeholder. On
PostgreSQL 16 and later such a statement is planned with `GENERIC_PLAN`: a plan
for unknown values, which can differ from the one PostgreSQL picks for
particular values. Before 16 pglens takes the constants of a recent execution
that `pg_stat_activity` still shows (14 and 15), or else plans the statement as
a prepared statement with `plan_cache_mode = force_generic_plan`, the same
generic plan (a parameter PostgreSQL cannot type is declared text); a
statement that still cannot be prepared needs its values typed in. pglens does not invent parameter values, so a returned plan describes a
statement that PostgreSQL actually recorded, not an imagined query with guessed
parameters.

## 4. `EXPLAIN ANALYZE` executes the statement

`EXPLAIN ANALYZE` is refused unless the agent sets
`allow_explain_analyze: true`. Even then it runs only a statement that starts
with `SELECT`, `VALUES`, `WITH`, or `TABLE`. Because `pg_stat_statements`
replaces every constant with a placeholder, the values come from the operator
who types them or from a recent execution `pg_stat_activity` still shows; with
neither, ANALYZE is refused. It runs in a `READ ONLY` transaction
under a 30-second statement timeout and is always rolled back, so PostgreSQL
itself rejects writes, including data-modifying CTEs and `nextval()`, and a
notification is discarded with the rollback.

A read-only transaction does not contain a function whose effect lies outside
it: `pg_cancel_backend()` and `pg_terminate_backend()` when the monitoring role
holds `pg_signal_backend` (the T2 grant), session-level advisory locks (which
survive `ROLLBACK`), `pg_logical_emit_message()`, `txid_current()`, remote work
through `dblink`, and anything an untrusted procedural language can do. Before
executing, the agent therefore inspects the statement, the database and the
`EXPLAIN (VERBOSE)` plan — where views are expanded and SQL functions inlined —
and refuses `EXPLAIN ANALYZE`, naming the reason, when:

- the plan calls a user-defined function (its body is not part of the plan, and
  the volatility it declares is not enforced by PostgreSQL), a function of an
  extension outside a short list of extensions that only compute (PostGIS,
  `pg_trgm`, `pgcrypto`, `hstore`, `citext`, ...), a volatile built-in function
  outside a list of built-ins that only read or compute, or a function it
  cannot identify;
- the plan contains a `Foreign Scan` or a `Custom Scan`;
- the database has a user-defined operator, cast, domain constraint or
  aggregate that calls such a function, because a plan does not always show
  those calls (`CASE x WHEN y` and `NULLIF` hide the equality operator, an
  implicit cast shows as its argument);
- the monitoring session is a superuser.

Two defences do not depend on reading a plan. Planning can itself run code —
PostgreSQL folds calls to `IMMUTABLE` functions with constant arguments and
evaluates `STABLE` ones for estimates — so a session that holds
`pg_signal_backend` plans as `pg_read_all_data` (and is refused if it cannot
switch), and the connection an `EXPLAIN`, with or without `ANALYZE`, used is
closed afterwards instead of returning to the pool, so a lock or setting left in
the session ends with it. What remains outside every check is a function its
owner declared `IMMUTABLE` or `STABLE` although it has effects outside the
transaction (it runs while the statement is planned, before anything can be
inspected, and can switch the role back with `set_config('role', ...)`), and a
function or view replaced concurrently between the inspected plan and the
executed one.

The statement still executes. It takes the locks a normal run takes, can wait
behind a conflicting lock and so queue ahead of later requests, uses CPU,
memory, temporary files, and I/O until it finishes or times out, and can write
WAL for hint bits or page pruning. Keep `allow_explain_analyze: false` unless
running the recorded statements is acceptable for the target.

## 5. Relation cardinality is bounded

Above each relation check's `top_n` budget (per database), relation-level
series are truncated by rank. The API reports `truncated: true` with a
`relations_not_reported` of at least one: the agent does not count what it
left out, so the figure is a lower bound. Truncated relations are not sampled
elsewhere and are not backfilled later.

## 6. Host metrics require a local agent

Host metrics are available only for an instance beside the agent, as indicated
by `host_local`. For a remote instance the host endpoint returns
`available: false` with a reason. pglens does not infer host memory, CPU, disk,
or cgroup limits from inside PostgreSQL.

## 7. Advisor findings are heuristics

Advisor thresholds are tuned for general-purpose OLTP workloads. A data
warehouse or another unusual workload can legitimately trigger several rules.
Findings are advice with an attached reason, not verdicts; review the reason
and disagree with it when the workload justifies doing so.

`index.unused` needs an index to have gone unscanned for its observation
window (`window.unused_index`, 7 days by default, set from the console between
1 hour and 90 days). Only the scans pglens recorded inside the window count:
an index scanned once, weeks before the window, is a candidate again once the
window has passed without a scan. On PostgreSQL 16 and later PostgreSQL's own
statistics can stand in for pglens's history: an index with no
`last_idx_scan` since a statistics reset older than the window (or at an
unknown time), or whose `last_idx_scan` is older than the window with no scan
pglens recorded inside it, is a candidate at once. An index pglens saw being
created (first sampled at least an hour after monitoring began, inside the kept
history) is judged on pglens's history of it only, because the statistics cover
only its own life; one created in the first hour of monitoring cannot be told
from a pre-existing index and is judged as one. One PostgreSQL saw scanned
inside the window is not a candidate. PostgreSQL 15 and earlier have no
`last_idx_scan`, and pglens stores index scans as per-scrape rates, so a scan
made before pglens started cannot be told apart: there the window is covered
only by pglens's own history of the index, and the finding stays degraded
until it is. Indexes the rule never reports (10 MiB or smaller, primary key,
unique) get no degraded finding either. pglens's own history of an index is
bounded by the retention of the index metrics (`metrics_indexes`, 30 days by
default, changeable down to 3 days): with a longer window that history never
covers it, so an index judged on pglens's history alone stays degraded, and
the reason names both lengths ("the unused-index window (60 days) is longer
than the kept index metrics history (30 days)"). The scans of a standby are
read from the same kept history, so a standby scan older than the retention
is seen only through the standby's `last_idx_scan` (PostgreSQL 16 and later).

Without a base backup seen, the backup rules (`backup.no_basebackup_seen`,
`backup.no_strategy`) stay degraded for the first `window.backup_history` of
monitoring (7 days by default, set from the console). The recency of a base
backup that has been seen is fixed whatever the window: it counts as recent
for 7 days, and as a backup strategy for 30 days. A base backup seen longer
ago than that is reported at once, never degraded, however long the window.

The coverage of an instance (`GET /api/v1/instances/{id}/coverage`) expects
each check's first result within its first-run bound of the agent process
start. A check scheduled later than the start — after a schedule reconcile,
once an extension it needs is installed, or for a target unreachable at start
— is listed `pending` with an `expected_by` already past until its first
result arrives.

## 8. Scrapes do not see sub-interval events

There is no sampling below a check's scrape interval. A lock held for 200 ms
between two 10-second scrapes is invisible, and post-processing cannot recover
it. Active-session-history sampling (once per second) and the incident watcher
that runs with it (lock waits of 500 ms or more, deadlocks, long statements,
transactions left open) narrow this gap; they do not eliminate it. A deadlock
PostgreSQL resolves between two readings is rebuilt from the sessions seen
waiting, and one whose sessions were never seen is only counted.

## 9. Supported PostgreSQL versions are limited

The supported and verified range is PostgreSQL 13 through 19. Older
versions lack views or columns used by this plan. On 13 and 14 the agent
skips what arrives later (pg_stat_recovery_prefetch, pg_stat_subscription_stats,
the last ANALYZE of a partitioned table and jsonlog, so the log reader needs
csvlog; on 13 also pg_stat_wal, pg_stat_replication_slots,
pg_stat_statements_info, query_id in ASH and locks, pg_locks.waitstart and
compute_query_id) and those panels stay empty; a lock
wait on 13 is measured from the statement's start. Statistics before 15 reach
the views up to 500 ms late. The agent's sessions run with jit = off (JIT
compiled catalog queries for about a second each on 13); EXPLAIN restores the
database's own setting. Without query_id no
recent execution can be found on 13, so EXPLAIN ANALYZE of a statement with
parameters needs the values typed in; plan-only EXPLAIN uses the prepared
generic plan. PostgreSQL 13 has
no pg_read_all_data: tier 1 is the NOLOGIN role pglens_read_all_data that
deploy/sql/monitoring_user.sql creates per database. Newer versions are untested
until their system-view column sets have been probed and verified in the same
way as the PostgreSQL 18 and 19 compatibility work.

## 10. Tenant separation is not an isolation boundary

The schema carries `tenant_id` through the data model, but the current product
does not provide per-tenant isolation or a user/tenant role model. There is no
per-tenant data boundary or per-user audit trail; in practice this is a
single-tenant deployment. Do not treat `tenant_id` as an authorization boundary.

## 11. Authentication is shared

Browser and API sessions use one deployment-wide `PGLENS_UI_PASSWORD`. pglens
does not provide user accounts, roles, or per-user permissions. The session
cookie is temporary and is lost when the server restarts, so operators must sign
in again. Protect the service with the network controls appropriate to the
deployment; a session is not a substitute for an authorization boundary.

## 12. Pooler state is outside the product view

pglens connects to PostgreSQL instances and does not expose a pooler view. It
does not report pool sizes, queue depth, transaction-pooling state, or pooler
health. When PgBouncer or another pooler is in use, inspect and alert on that
component separately.

## 13. Every in-memory structure is bounded, and a bound that trips drops data

A monitoring system that grows without limit under load fails exactly when it is
most needed, so every long-lived structure on both sides has a ceiling. Each
ceiling is a deliberate trade: past it, data is dropped or rejected rather than
queued forever.

**Server, per request:**

- A push body is capped at **32 MiB on the wire**. Larger is rejected with 413.
- A gzipped push is capped at **256 MiB after decompression**. `MaxBytesReader`
  only bounds what arrives on the wire, and gzip's ratio on the repetitive JSON
  an envelope is made of is easily three orders of magnitude, so without this
  second cap a single 32 MiB request could expand to tens of gigabytes and take
  the server out of memory. Exceeding it is a 413 and a
  `pglens_ingest_rejected_total{reason="decompressed_too_large"}` increment.
- Request headers are capped at 64 KiB, and the server enforces read, write, and
  idle timeouts of 2 minutes with a 10-second header timeout. A client that
  opens a connection and sends nothing holds it for 10 seconds, not forever.

**Server, over time:**

- Delta and topology state for an instance is evicted **one hour** after the last
  sample for it. An instance that stops reporting stops costing memory; when it
  comes back, its first sample is a fresh baseline and emits no rate, the same
  as a cold start.
- Browser/API sessions are swept on creation past **1024** live sessions and hard
  capped at **4096**. At the cap, the sessions closest to expiry are evicted
  first, so the practical effect of hitting it is that the oldest sign-ins are
  asked to sign in again.

**Agent:**

- Without a disk buffer, at most **1024 envelopes** are held in memory. Past
  that the oldest are dropped and counted the same way every other drop is —
  they reach the server as `pglens_samples_dropped_rate`, which is what makes
  the `agent_buffer_full` alert rule fire — rather than the queue growing until
  the process is OOM-killed. With a disk buffer configured, this queue is not
  the durability mechanism; the buffer is.
- Per-scope cardinality state (one selector per instance × database) is dropped
  after **6 hours** without use, so a database that is dropped or removed from
  the target list does not keep its top-N state alive for the lifetime of the
  process.

These numbers are not configurable. They are chosen to be far above any real
deployment and to exist purely so that an abnormal one degrades visibly instead
of dying.

## 14. History is deleted by retention policies and fixed purges

Raw history past its retention is deleted. Only instance metrics, statements
and wait events are summarised first, into hourly rollups (`metrics_1h`,
`metrics_statements_1h`, `metrics_ash_1h`, 730 days by default, 31 to 1825);
tables, indexes, bloat, replication, logs, plans and processes have none, and a
rollup keeps fewer dimensions than its source.

Raw history is kept per family by the TimescaleDB retention policy of the
family's hypertable: 30 days by default for `metrics`, `metrics_statements`,
`metrics_ash`, `metrics_replication`, `metrics_tables`, `metrics_indexes` and
`plan_samples`; 90 for `metrics_bloat` and `autovacuum_runs`; 14 for
`log_events`; 7 for `metrics_processes`. Settings → Data
retention changes it, from 3 days (8 for bloat estimates, one day past their
7-day compression delay) to 365. The policy drops whole chunks (6 hours each;
1 day for bloat estimates, log lines, plan samples and processes; 7 days for
autovacuum runs), once a chunk's end is older than the retention,
and only when it runs, once a day; nothing is deleted at the change itself. A
console change keeps the policy's daily schedule, so the new value is applied
at its next daily run. A day is the upper bound, not the exact delay: the next
run may be near, a run already in progress finishes with the old value, and a
policy whose last run failed keeps its retry time, minutes away. A policy the
console creates for a family that has none first runs one day after its
creation. A shortening is
irreversible. Once the policy has run, the dropped
chunks are gone, and lengthening the retention again does not bring them back.
Take a backup of the pglens database before shortening a retention; pglens
does not take or verify one (see [section 1](#1-backups-and-recovery)).

The other history is deleted by four purges with a fixed 90-day limit:

- **Events**: events older than 90 days.
- **Query texts**: statement texts not seen for 90 days.
- **Alert history**: alerts resolved more than 90 days ago; deliveries sent
  more than 90 days ago whose episode has no open alert; silences that ended
  more than 90 days ago.
- **Resolved findings**: advisor findings resolved more than 90 days ago,
  including those resolved because their rule was disabled.

The first three run about once an hour, in batches; the findings purge runs
at the end of every advisor evaluation. The 90 days are code constants, not
settings: neither the console nor an environment variable changes them, and the
Data retention tab does not show them. Queued commands, the command audit,
tuning workbooks and the plans of the plan history have no purge and are kept
(the executions of a plan, `plan_samples`, follow their family's retention).

## 15. Webhook addresses stored from the console are not encrypted

A webhook address set from Settings > Notifications is stored in the
`notification_channels` table of the pglens database as plain text. The API,
the console and the log never show it, only its host, but anyone who can read
that table, a database dump or a backup reads the address, and with it the
key and token of a Slack or Google Chat webhook. Protect the database, its
dumps and its backups as you protect the server's environment file. Only the
server process that takes the change applies it at once; another server
replica on the same database applies it at its next start.

The pglens log never holds the address, but PostgreSQL's own logging on the
pglens database can: with `log_statement = all` (or `mod`),
`log_min_duration_statement`, `auto_explain` or pgaudit logging the write,
the parameters of the upsert, the address among them, reach the PostgreSQL
log. Keep statement parameter logging off for the pglens role, or protect that
log as the table.

Storing an address is itself a capability: a console user can make the server
post an alert to any `https` endpoint and to `localhost` or a private `http`
address. No notification channel follows a redirect, from the environment or
the console: a redirect answer is a failed delivery, so a checked address
cannot hand the request on to a host that was never checked.

The stored addresses are read once at start. When that read fails (the
database is down), the server logs it and uses the environment's addresses;
it does not retry, so an address stored from the console applies again only
after the next start, or once it is set again from the console.

## 16. Monitoring readiness is evaluated on read and cached for 30 seconds

The readiness report (`GET /api/v1/instances/{id}/readiness`) is computed from
the facts and series of the last 24 hours when it is requested, and kept in
server memory for 30 seconds per instance; nothing is stored. A change made to
close a gap shows once the agent has reported it (a setting at its next
settings collection, a flag at its next hourly report or restart) and the
cache has expired. A fact older than 24 hours counts as unknown, and an item
that depends on it is omitted, not raised. Another server replica keeps its
own cache.

## 17. Session origin is classified by name and role, not by intent

A session counts as `pglens` when its `application_name` is `pglens`, starts
with `pglens/` or `pglens-agent/`, or when it connects as the monitoring role
the agent reports; every other session counts as `application`. A client that
sets a `pglens/…` application name (or logs in as the monitoring role) is
listed with the pglens sessions, and an agent that connects with another name
and another role is listed with the application sessions. The classification
is made by the server, not by the agent. The session sample holds at most 100 sessions
(those with the oldest transactions): when it is truncated, the origin
totals come from the latest activity scrape and the tables list the sample
only. The raw statement text of a session is sent only when
`checks.locks.session_query_text` is on; otherwise the normalised text is
shown when `pg_stat_statements` has captured the statement, and a statement
that has not finished once may show no text.

## 18. Screens below 1600 px

The console is laid out for Full HD (1920×1080, and 1920×950 with the browser
chrome) and is checked at 2560×1440. From 1600 px wide the page itself does not
scroll on a table page at the default 20 rows as long as the rows take one
line, and a table of 50 or 100 rows scrolls inside its card under a sticky
header. Findings never cuts a title or an object to one line, so 20 rows with
long texts are taller than the screen and the page scrolls. PostgreSQL logs, 100
lines at a time, and the detail pages (a query, an instance's charts) scroll
too. Below 1600 px (a 1366×768 laptop, a tablet, a phone) the responsive layout
applies and nothing is guaranteed to fit: the page may scroll vertically, the
header may wrap, and a table whose columns do not fit (its sortable headers
carry sort and help buttons) scrolls sideways inside its card, which takes the
keyboard focus so it can be scrolled with the arrow keys. At 1920 and 2560 px no
table scrolls sideways (`FHD-FIT-001`, `VIS-FHD-002`). The page itself never
scrolls sideways at 1366 px or at 2560 px; the end-to-end check `VIS-FHD-002`
lists the tables that scroll inside their card in
`test/e2e/_artifacts/ui/fullhd/sideways-tables.txt`. The Index tax table is one
of them at 1366 px: its sort and help controls need about 1340 px.

## 19. High availability is observed, not managed

pglens reads each node of a replicated cluster and reports what the nodes
report; it does not elect, promote, fence or rejoin a node, and it has no view
of the controller that does (Patroni, repmgr, a proxy). Consequences:

- A failover is seen at the next scrape of the nodes involved, so a switch and
  switch back within one interval can go unseen (section 8). The
  `failover_detected` event and the topology change follow the scrape, not the
  controller's own clock.
- A standby that stops reporting keeps its last known edge, drawn dashed after
  60 seconds; pglens cannot tell a stopped node from a network partition
  between the agent and that node.
- Activity statistics on a standby are counted by the standby; the console
  notes it on the Tables and indexes section and on Index analysis, not on
  other per-instance charts.
- `cancel` and `terminate` on a standby need `pg_signal_backend` granted on the
  primary (roles replicate) and `allow_signal` on the target; PostgreSQL still
  refuses to signal a superuser's session.
- Alert episodes after a restart of the server: an event that arrived while its
  episode was already open may reopen it once, and a clock skew of more than two
  evaluation passes between the database and the writer can merge or split
  episodes.

The HA lab in `test/ha/hactl` is a test fixture: a single proxy probes the
nodes, promotes the most advanced standby when the leader fails and refuses
writes on a split brain, without consensus; it is not a model for a
production controller.
