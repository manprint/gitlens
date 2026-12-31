# pglens

pglens is a self-hostable monitoring system for fleets of PostgreSQL instances, focused on replication and wait-event analysis. It is designed for DBAs and platform teams running self-hosted or managed PostgreSQL.

## Project status

The repository ships the agent, server, durable ingest, replication/topology
views, ASH, alerts, advisor findings, on-demand command gates, deployment
artefacts, and the Go and web verification suites. `pglens-server` also serves
the real web interface: Fleet, Cluster, Instance, Wait-event analysis, Queries,
Locks, Advisor, Alerts, and Settings.

For the product boundary and the behaviour that is intentionally not promised,
see [Product limits](docs/LIMITS.md).

Capabilities added by plan 007 (observability parity):

| Capability | Where |
|------------|-------|
| Wait events grouped by user, client address, application, service and endpoint | [Wait-event analysis](#wait-event-analysis), [Linking queries to services](#linking-queries-to-services) |
| Two periods compared side by side (statements and wait events) | [Comparing two periods](#comparing-two-periods) |
| Microsoft Teams, PagerDuty and email notifications | [Alerting](#alerting), [Configuration](#configuration) |
| Multixact wraparound rule | [Advisor rule catalogue](#advisor-rule-catalogue) |
| PostgreSQL log reader with classes and log alert rules | [PostgreSQL logs](#postgresql-logs) |
| auto_explain plans, plan statistics and plan changes | [Automatic plans](#automatic-plans), [Plan history](#plan-history) |
| Autovacuum run history | [Autovacuum history](#autovacuum-history) |
| Per-process CPU, memory and I/O | [Per-process metrics](#per-process-metrics) |
| Hourly rollups for long ranges | [Retention and rollups](#retention-and-rollups) |
| Index suggestion validated with a hypothetical index (`index_check`) | [Validating an index suggestion](#validating-an-index-suggestion) |
| Tuning workbook: settings, hints and parameters per variant | [Tuning workbook](#tuning-workbook) |
| Read-only MCP server for AI assistants | [MCP server](#mcp-server) |
| End-to-end reference scenario | [test/parity/README.md](test/parity/README.md) |

The releases are alpha prereleases, published as multi-arch images on ghcr.io
with an SBOM and build provenance. Every one of them goes through the whole of
`ci.yml` first: format, lint and `go vet` under all three build tags, supply-chain
verification (`go mod verify` plus `govulncheck`), unit tests under `-race
-shuffle=on` with per-package coverage floors, ten repeated shuffled race
rounds over the concurrency-sensitive packages, a container image build with a
`--version` smoke test, and the integration matrix across PostgreSQL 13 to 19 in
both `vanilla` and `rds-like` permission profiles. The E2E and Playwright
acceptance suites run nightly and on every pull request into `main`.

## Requirements

- Go 1.27.5 or later to build. `go.mod` declares the exact patch, `go 1.27.5`,
  so an older toolchain fetches a compatible one instead of building; the pin is
  what keeps the standard library clear of the advisories `make vuln` checks
  for. Linting needs golangci-lint v2.16.0 or later, built with that same
  toolchain — an older one cannot decode Go 1.27 export data.
- Node 22.12+ and pnpm 12.31.0, only to build the web interface from
  source. CI and the container images build on Node 24.
- Docker and Docker Compose for the test suites and for the server's storage
- PostgreSQL 13 to 19 as monitoring targets
- PostgreSQL 17 with TimescaleDB 2.32 for the server's own storage (see Running the server)

## Building

```sh
make build
```

This produces `bin/pglens-agent` and `bin/pglens-server`.

To build the web interface into the assets served by `pglens-server`:

```sh
make web-build
```

Running `make build` alone produces a binary with the committed placeholder
page; run `make web-build` first when the built interface is required.

`make web-build` rewrites `internal/webui/dist/index.html` — the one file of the
built bundle that is tracked, because a source checkout has to serve *something*
— to point at that build's content-hashed assets, which are not tracked. That
leaves the file dirty in `git status`. Restore the placeholder before
committing:

```sh
git checkout -- internal/webui/dist/index.html   # or: make clean
```

```sh
make build-images          # builds ghcr.io/manprint/pglens-agent:dev and ...-server:dev
make build-images-multiarch # linux/amd64 + linux/arm64 via docker buildx
```

## The local gate

One command runs the whole fast gate — Go and web, formatting through coverage
floors:

```sh
make ci-local-unit
```

Frontend only:

```sh
make web-install
make web-lint
make web-typecheck
make web-build
make web-test
make web-coverage-gate
make web-budget
```

Translations only (catalog parity, help skeleton, server texts per language;
CI runs the same tests inside `make test` and `make web-coverage-gate`):

```sh
make i18n-check
```

These commands cover frontend formatting/linting, TypeScript checking, and the
production asset build. The complete target list, including the integration and
E2E suites, is under [Running the checks](#running-the-checks) further down;
the test strategy behind it is in [TESTING.md](TESTING.md).

## Quick start

Three commands from nothing to data (requires Docker and a target PostgreSQL 13+ instance):

```sh
# 1. Create the monitoring role on each target PostgreSQL instance (as superuser)
export PGLENS_DSN='postgres://postgres@<target-host>/postgres'
export PGLENS_MONITORING_PASSWORD='<password>'
psql "$PGLENS_DSN" -v pglens_password="$PGLENS_MONITORING_PASSWORD" \
  -v dbname=postgres -f deploy/sql/monitoring_user.sql

# 2. Set the example's secrets, enable the web interface, and build the local images
# The example has no default secrets and refuses to start without them. Choose
# each value and reuse it on later runs: an existing database keeps the
# passwords it was first started with. PGLENS_MONITORING_PASSWORD, exported in
# step 1 in this same shell, is also the password of the monitoring role the
# example creates. The script runs in every database of its cluster, because it
# revokes PUBLIC's large-object and WAL-message grants per database.
# PGLENS_DB_PASSWORD goes into the server's DSN as it is, so use only letters,
# digits and - _ . ~ in it: a space or / is rejected, @ moves the host, and % starts
# an escape. To monitor your own instance instead, edit deploy/agent.example.yaml
# with your target DSN.
export PGLENS_DB_PASSWORD='<superuser-password>'
export PGLENS_BOOTSTRAP_TOKEN='<token>'
export PGLENS_UI_PASSWORD='<ui-password>'
make build-images
docker compose -f deploy/docker-compose.yml up -d

# 3. Check that data is appearing
curl -fsS localhost:8080/readyz
curl -fsS -H "Authorization: Bearer $PGLENS_BOOTSTRAP_TOKEN" \
  localhost:8080/api/v1/clusters | jq .
```

The server health endpoints return the plain-text body `ok`; the agent's
separate health endpoint at `:9187/healthz` returns JSON status and buffer
details. In `buffer_stats`, `acked` counts the envelopes the server has
acknowledged, and `dropped` counts the samples the agent has lost: the ones it
could not queue, and the records the disk buffer rolled off under its size or
age limit. `dropped` is the total behind `pglens_samples_dropped_rate`, so a
value above zero means data was lost, not only delayed. Records the buffer
cannot read back are not counted.

Output from `/api/v1/clusters` (first cluster):
```json
{
  "cluster_id": "7381927364512345678",
  "name": "pg-prod-eu",
  "id_source": "system_identifier",
  "primary": "11111111-1111-1111-1111-111111111111",
  "instance_count": 1,
  "health": "ok",
  "standby_count": 0,
  "max_replay_lag_seconds": null,
  "topology": [],
  "instances": [
    {
      "instance_id": "11111111-1111-1111-1111-111111111111",
      "addr": "pg-app", "port": 5432,
      "role": "primary", "pg_version": 170011,
      "perm_tier": "T0", "last_seen": "2026-08-27T02:00:00Z", "up": true
    }
  ]
}
```

The agent discovers its databases, bounds its connections, buffers through outages, and reports on `localhost:8080`. Per instance it opens at most 4 connections to the DSN's own database (the ASH sampler's dedicated one, plus up to 3 for the shared connection and the instance-wide checks) and at most 2 to each monitored database (10 databases by default), which close after 5 idle minutes. Every connection is read-only: see [Security and operational boundaries](#on-demand-operations). See Running the agent and Agent configuration below.

## Setting up the monitoring role

The monitoring user is created by `deploy/sql/monitoring_user.sql`. It creates a role `pglens` with `pg_monitor` and the two grants required for a stable cluster identity.

Run it as a superuser (or as `rds_superuser` on Amazon RDS):

```sh
export PGLENS_DSN='postgres://postgres@<target-host>/postgres'
export PGLENS_MONITORING_PASSWORD='<password>'
psql "$PGLENS_DSN" -v pglens_password="$PGLENS_MONITORING_PASSWORD" \
  -v dbname=postgres -f deploy/sql/monitoring_user.sql
```

PostgreSQL lets every role execute `pg_control_system()` and `pg_control_checkpoint()` by default. Hardened installations revoke that from `PUBLIC`, so the script grants both to the monitoring role explicitly. Where that default is revoked and the grant is missing, the cluster identity falls back to the configured `cluster_name` and a failover can split one cluster into two (see Monitoring a replicated cluster).

The script supports explicit higher tiers:

- `-v tier1=1` — adds `pg_read_all_data` and enables plan-only `EXPLAIN` (T1)
- `-v tier2=1` — adds `pg_signal_backend` and enables cancel/terminate (T2; also pass `tier1=1`)
- `-v role=<name>` — configures a role with another name than `pglens`

The role can only read, and the script makes sure of it before it grants anything. It refuses an existing role that could write: a superuser, a role with `CREATEDB`, `CREATEROLE`, `REPLICATION` or `BYPASSRLS`, a member of any role other than the read-only predefined ones, a role that owns objects, or one holding a write privilege in the database `psql` is connected to. It then lists the statement that removes each problem and changes nothing, because the whole script runs in one transaction. The storage role of the shipped compose files is a superuser named `pglens`, so running the script against the storage instance by mistake stops there too. The script also removes a database-specific `default_transaction_read_only` setting of the role, which would override the role-wide read-only default, and reports the `PUBLIC` grants (temporary tables, new schemas, large objects, `CREATE` on a schema, writes on a table or a sequence, functions that run as their owner) that let every role write outside a read-only transaction. pglens never leaves one. Revoking those grants changes what every other role can do, so the script does it only with `-v harden_public=1`, in the database it is connected to (see [deploy/sql/README.md](deploy/sql/README.md)).

The script never creates extensions. See [the permission-tier guide](deploy/sql/README.md)
for the complete matrix and downgrade procedure.

## Running the server

**Docker Compose (recommended):**

```sh
# The example stacks take their secrets from the environment and refuse to
# start without them. Reuse the values of an earlier run: an existing database
# keeps the passwords it was first started with. The minimal TimescaleDB
# service needs only PGLENS_DB_PASSWORD. That password goes into the server's
# DSN as it is, so use only letters, digits and - _ . ~ in it: a space or / is
# rejected, @ moves the host, and % starts an escape.
export PGLENS_DB_PASSWORD='<superuser-password>'
export PGLENS_MONITORING_PASSWORD='<monitoring-password>'
export PGLENS_BOOTSTRAP_TOKEN='<token>'
docker compose -f deploy/docker-compose.yml up -d
# or the minimal TimescaleDB service
docker compose -f deploy/compose/timescaledb.yml up -d
```

The server applies migrations on startup (forward-only, idempotent) and listens on `:8080`. See `deploy/docker-compose.yml` for the pinned image `timescale/timescaledb:2.32.3-pg17` and the self-contained server/agent stack.

The web interface is served by the server itself on the same address as the API:
`http://<host>:8080/`. Set `PGLENS_UI_PASSWORD` (see the configuration table
below) for the interface to be usable, or set `PGLENS_UI_ENABLED=false` to turn
it off while leaving the API available. `PGLENS_UI_ENABLED=false` disables the
static assets only: the API still requires the agent bearer token or a valid
session cookie, and a server with no `PGLENS_UI_PASSWORD` configured answers
`503 ui_password_not_configured` to browser requests rather than serving them
anonymously. The published container image includes
the web assets. A local binary built with `make build` uses the committed
fallback page; run `make web-build` before `make build` when building the
interface into that binary.

**Binary:**

Export `PGLENS_DB_PASSWORD` and `PGLENS_BOOTSTRAP_TOKEN` first, as in the Docker Compose commands above. The password goes into the DSN as it is, so the same rule applies: use only letters, digits and - _ . ~ in it.

```sh
PGLENS_DSN=postgres://pglens:$PGLENS_DB_PASSWORD@localhost:5432/pglens?sslmode=disable \
PGLENS_BOOTSTRAP_TOKEN=$PGLENS_BOOTSTRAP_TOKEN \
PGLENS_LISTEN=:8080 \
./bin/pglens-server
```

`/healthz` returns 200 once listening; `/readyz` returns 200 when migrations are applied and the pool answers `SELECT 1`. On `SIGTERM` the server lets the requests and the engine passes in progress finish for up to 5 seconds (waiting command polls end at once), then closes its database connections: it stops within the 10 seconds `docker stop` allows.

### Signing in

Open `http://<host>:8080/` in a browser to see the sign-in form. Enter the
password configured through `PGLENS_UI_PASSWORD`; a successful sign-in creates
a session that lasts for `PGLENS_UI_SESSION_TTL`. The session does not survive
a server restart, and signing out clears it.

### Web interface

After signing in, the interface provides shared navigation, a time-range
control, freshness and connection status, and a theme toggle. Every data table
has a search box, filters on its categorical columns, ascending/descending sort
buttons on its sortable columns and 20 rows per page (50 or 100 on request);
the table state is kept in the URL, so a filtered, sorted page can be shared.
The supported screen is Full HD (1920×1080 full screen, about 1920×950 with the
browser chrome): from 1600 px wide a table page shows its toolbar, its
20-row table and its pager without a page scrollbar when the rows take one line
(a long finding wraps to two), and a table of 50 or 100
rows scrolls inside its card under a sticky header. The layout is also checked
at 2560×1440 (no horizontal scrollbar). Narrower screens keep the responsive
layout described in [docs/LIMITS.md](docs/LIMITS.md#18-screens-below-1600-px).
Every card, section, table and chart has a one-line caption saying what it
shows, and a small circled ⓘ that opens a tooltip with the source, the unit,
the time window and how to read it; it opens on hover or keyboard focus and
closes on Escape. Table columns that are hard to read carry an ⓘ in the
header. Technical terms (WAL, bloat, vacuum, tiers…) are explained on hover
from one glossary. A summary card shows one figure with its unit; any other
number on the card is followed by what it counts, and a state is written as
text, never shown by colour alone.
The search box filters the rows already loaded, except on Slowest queries,
Query Inspector and Findings, where it searches on the server, and in the
Search everything panel of Index analysis (see
[Queries](#queries), [Advisor](#advisor) and
[Index analysis](#index-analysis) below). The pages are:

#### Fleet

Fleet Overview groups monitored instances by cluster and health, showing
firing alerts, replication lag, stale agents, and identity warnings. Missing
lag is shown as `Unknown`, never as zero.

#### Cluster

Cluster Detail brings together topology, replication lag, slot health,
configuration drift, and the event timeline. A failover keeps the same
`cluster_id`, so the cluster remains one continuous story. Lag charts name each
end of an edge by its monitored instance's address, and a standby that is not
monitored by the `application_name` its primary reports. Each standby in the
topology graph shows its replay lag now, and selecting an edge opens its lag
chart. A range longer than about 4 hours is charted in steps, each point being
the highest lag of its step. A dashed topology
edge is not live: the standby is not streaming, or has not reported for more
than 60 seconds, and the edge shows its last known upstream. Under each standby's
lag chart, "Replay lag (bytes)" shows how much WAL the standby has still to
replay, as the primary reports it; it reads `Unknown` when the newest sample is
missing or older than 60 seconds. The slot table lists
every replication slot the cluster's instances report (latest reading of each):
its owner, type, activity, WAL status, retained WAL, the WAL it can still
retain before `max_slot_wal_keep_size` invalidates it (`Unlimited` when no
limit is set, and none for a slot whose WAL status is already `lost`), and how
long an inactive slot has been idle.

#### Instance

Instance Detail scopes metrics by database and makes unmonitored databases
visible. It labels measured, stale, unavailable, and truncated data; shows
counter-reset gaps, host-metric availability, pending settings restarts,
redacted `archive_command` values, and relation-budget notices.
On a standby, the Tables and indexes section and every Index analysis tab
carry one note: activity statistics (scans, row changes, dead rows,
vacuums) are counted on each server, so they are the standby's own, while
sizes, definitions and row estimates match the primary.

The Settings section lists the settings of the latest agent scrape, from
`GET /api/v1/instances/{id}/settings` (`web/src/features/instance/SettingsSection.tsx`,
`internal/server/api_settings.go`): name, value, unit, source, context, changed
time and pending-restart state. The `autovacuum_*` settings are in the agent's
allowlist (`internal/check/settings.go`) and show with the same columns. The
table lists settings changed since the selected range start, while the
durability summary always uses the full scrape. The Dead rows "Vacuum due"
estimate is approximate when the settings are not reported
(`web/src/features/indexes/DeadRowsPanel.tsx`).

After an agent start, the four instance dashboards — Instance Detail,
Wait-event analysis, Query Inspector, and Locks and Activity — show a data
collection banner while some checks of the instance have no current result
(the [coverage endpoint](#get-apiv1instancesidcoverage)): "Collecting data: 5
of 30 checks have a current result — the rest are expected within 8 min", or
"are overdue" once the expected time has passed. The banner goes away once
every check has reported. A check whose newest result failed keeps it: the
banner turns into a warning that names the check ("Failed on its last run:
…"), and reads "Incomplete data" when no check is still pending. From 1600 px
wide the banner is one line in the header row (the "5/30 checks" count, with
the full sentence in its ⓘ hint), so it adds no height to the page; narrower,
it sits above the page. A query's detail page, the cluster page and the
fleet-level pages do not show it.

The overview mixes two scopes, and says which is which. Transactions, cache
hits, temporary bytes and deadlocks are per database (the selected one);
connections, checkpoints and WAL are instance-wide and ignore the database
selector. Counters are stored as per-second rates, so a tile such as "WAL
generated in range" integrates the rate over the range rather than
differencing raw counters.

Below the summary tiles, a separate chart area groups the time series under an
anchor nav (sticky on wide screens): **Workload** (transactions, connections,
deadlocks and conflicts), **Memory & I/O** (cache hit ratio, blocks read vs hit, temporary
files and bytes), **WAL & checkpoints** (WAL generation, checkpoints and their
write/sync time per query step), **Queries** (calls, execution time, rows,
block reads and temporary blocks of the tracked statements) and **Tables &
indexes** (sequential vs index scans, tuple churn, dead tuples, index scans
and index size of the tracked relations); the nav also links the Host section.
Query, table and index charts are instance-wide and count only the statements
and relations the agent tracks (`top_n`), sampled every minute (statements) or
every five minutes (tables and indexes). Every chart states its range and
query step; empty buckets stay gaps (no sample, or a counter reset) with no
marker on the chart, and the range line of a counter chart names how many
gaps it holds.

The **Host** section (`web/src/features/instance/HostCharts.tsx`) charts the
agent's host readings over the selected range, each with its own pointer and
zoom: **CPU used (%)**, **Load average** (1, 5 and 15 minutes; compare it with
the CPU count of the host readings), **Memory** and **Swap** (bytes), and
**Filesystem** (used bytes and
free %, of the PostgreSQL data directory). Filesystem needs the data directory
mounted read-only at the same path in the agent container; without it a note
replaces the chart. A host with no swap shows a note instead of the Swap chart.

The relation tables show, per database, live and dead tuples, size, sequential
and index scans per second, and the latest vacuum and analyze (whichever of
the manual or automatic one is newer, labelled as such). Their budgets are the
`checks.table_stats.top_n`, `checks.index_stats.top_n` and
`checks.bloat_estimate.top_n` agent keys. Bloat rows are statistical estimates
of tables; at T1 a table row offers **Measure exactly**, which queues a
`pgstattuple` command: the agent measures the table inside a read-only
transaction bounded to 50 seconds, and the result is stored as a bloat row
with method `pgstattuple`. The `pgstattuple` extension must already be
installed in that database; pglens never installs it, and the agent rejects
the command when it is missing.

#### Wait-event analysis

The Wait-event analysis page charts sampled activity with one chart per wait
group, in this order: **CPU**, **I/O**, **Locks and contention** (Lock,
LWLock, BufferPin, Buffer), **Client and inter-process** (Client, IPC) and
**Other waits** (Timeout, Activity, Extension, and unknown types). Each chart
has its own y axis and legend, with one sentence per wait event type; empty
groups are left out (`web/src/lib/ashGroups.ts`). It supports drill-down
from wait-event type to wait event and query. Each drill-down level is
filtered by the server, and the top-query list under a wait event ranks the
queries seen in that wait event only. It reports under-sampling, a disabled
ASH check, missing query attribution, and the `other` aggregate explicitly; a
bucket with no sample is drawn as a gap, never as zero.

#### Queries

Query Inspector lists statements collected by `pg_stat_statements`, ranked by
total or mean time, calls, rows, shared blocks read, temporary blocks written
or WAL bytes. When the agent skips the check (no view it can read; see
[Troubleshooting](#troubleshooting)), the page says so with the agent's
reason and still lists statements collected earlier. Operators can request a
plan-only `EXPLAIN` at T1; the interface offers `EXPLAIN ANALYZE` at T2, after
confirmation, and the agent still requires the target's
`allow_explain_analyze` policy (see
[On-demand operations](#on-demand-operations)). Plan history contains only
explicit requests and comparisons stay within one cluster.

On Slowest queries and Query Inspector the search box searches on the server
(the statements' `q`), so it finds statements beyond the rows on screen: it
matches the query text, `queryid` or database, ignoring case, waits 300 ms
after the last keystroke and needs at least 2 characters. The term is kept in
the URL as `q`, the typed text stays in the box while results load, the
matches are highlighted in the query text, and the count says when more
statements match than the page lists (`has_more`). It searches what the agent
collected (its `top_n` statements), not every statement PostgreSQL ran. An
older link that carried the table search (`slow.q` on Slowest queries,
`statement-statistics.q` on Query Inspector) still works: on load its term
moves to `q`, unless the link already has a `q`.

#### Comparing two periods

Query Inspector and Wait events have a **Compare periods** mode (URL
`mode=compare`). Period B is the page's time range; period A is the previous
period of the same length, the same hours yesterday, the same hours a week
earlier, or a custom range (`compare=previous|yesterday|week|custom`, a custom
period in `a_from` and `a_to`). The table lists each statement, or each group
of active sessions, with its value in A and B, the change B − A and the ratio
B / A; a row seen only in B is `new`, only in A `gone`, and a ratio of ×2.0 or
more is marked. Statement figures are per second of their own period (the
mean time stays per call), so periods of different length compare fairly;
Wait events compares average active sessions under the page's filters. The
views read `GET /api/v1/statements/compare` and `GET /api/v1/ash/compare`
(`a_from`, `a_to`, `b_from`, `b_to`, each period at most 31 days and not in
the future); they do not poll.

#### Locks and activity

Locks and Activity shows the latest blocking-tree sample and session activity,
with clear empty, stale, and unavailable states. At T2, and only when
`allow_signal` permits it, an operator can confirm cancellation or termination
of a target client backend; the result is recorded in command audit.

Sessions are split by origin into two tables, **Application sessions** and
**pglens monitoring sessions** (`web/src/features/locks/SessionsTable.tsx`).
The server classifies each session; the rule is in
[docs/LIMITS.md](docs/LIMITS.md#17-session-origin-is-classified-by-name-and-role-not-by-intent).
An older server that sends no origin keeps the single list. The connection
summary (`web/src/features/locks/ConnectionSummary.tsx`) has tabs for counts
and shares by origin, application, user, client, database and state. When the
session sample is cut, its counts cover every client connection of the
instance. Raw statement text is shown only when the agent opt-in
`checks.locks.session_query_text` is `true` (default `false`); otherwise the
normalised text is shown when `pg_stat_statements` has captured the statement.

The **Captured incidents** tab lists the lock waits, deadlocks, long queries and
open transactions the agent caught between two scrapes; see
[Captured incidents](#captured-incidents).

#### Advisor

Advisor ranks findings and explains whether each rule is open, degraded, muted,
or resolved. Its rule catalogue shows inputs, scope, severity, affected
targets, and the minimum permission tier. Muting requires a reason and expiry.

The search box of the Findings page searches on the server (the findings'
`q`) over every finding, whatever its state: rule, title, detail,
remediation, object, database, mute reason and evidence. As on Slowest
queries, it waits 300 ms after the last keystroke, needs at least 2
characters and keeps the term in the URL as `q`. Matches are highlighted.
While a term is entered an All states button shows the muted and resolved
matches too, and when the state filter hides every match the empty result
offers Search all states.

#### Monitoring readiness

The console shows [monitoring readiness](docs/MONITORING_READINESS.md) as a
banner on the instance pages, a badge on the fleet cards and a "Monitoring
readiness" section (`web/src/features/readiness/`).

#### Index analysis

Index analysis has Indexes, Missing indexes, Cleanup, Dead rows and Index tax tabs for
one server. Expanding an index on the Indexes tab shows whether it is valid,
primary or unique, when it was last scanned, and two charts of its scan rate
and size over the page's time range (at most 30 days, `GET
/api/v1/instances/{id}/indexes/history`, buckets of 10 minutes or more because
the statistics are sampled every 5 minutes). A bucket with no stored sample is
a gap: nothing is interpolated, and an index with no stored sample at all says
"No history yet". The Index tax tab (`?tab=tax`) lists each table with its number of indexes, the index
size, the heap size, the index-to-table ratio, the size of the indexes that look
unused (advisor verdict, or the raw counter when none; unique and primary key
indexes are never counted), the table's writes per second and its write
amplification (inserts, deletes and non-HOT updates per second times the number
of indexes). Every figure is an estimate, computed in the browser from the
statistics already collected, over the indexes the agent reports (the largest
ones per database, `checks.index_stats.top_n`, 50 by default; the tab says so
when the list is cut, and a table can have more indexes than it shows). The
table size is the heap, without TOAST. The 500 largest tables have table
figures, the others show "Not measured". Each row links to the Cleanup tab narrowed to that
table. The Missing indexes tab (`?tab=missing`, window 1h, 6h, 24h or 7d in
`?window=`) shows the result of the index suggestions API described under
"Index suggestions": each row gives the key columns, the weight (share of the
database's statement time involving the key, an upper bound of the saving),
an estimated size (`~`, from planner statistics), the table's write rates, a
verdict (Strong, Moderate or Write-heavy, from the read/write ratio) and the
statements behind it; expanding a row shows a `CREATE INDEX CONCURRENTLY`
statement to copy. The suggestions are estimates from heuristics. The coverage
line says how many statements were analysed and, per reason, how many were
skipped (a statement can have several reasons, so they do not add up to the
rest). A table with no index writes is never called write-heavy, and pglens never
creates an index. The agent lists every valid index of each table (the
`table_indexes` fact, with the table's columns, hourly), so an index that
exists is never suggested again; a relation that is not an ordinary table
(a view) is skipped as `not_table`, and a table whose index definition pglens
cannot read as `index_unparsed`. The agent reports the 1000 largest tables of
each database, hourly: a database that reaches that limit may have more, so a
relation outside its list is analysed as before and the response carries a note;
a table created since the last report is skipped as `not_table` for up to an
hour. An older agent only reports some index
definitions: the response then carries a note saying an existing index may be
suggested again.

##### Validating an index suggestion

An expanded suggestion has a **Validate with hypopg** button (tier T1, like
EXPLAIN; disabled with the reason below T1). It enqueues an `index_check`
command for the suggestion's heaviest statement with the key's schema, table
and columns. The agent opens a read-only transaction, costs the statement
(generic plan; before PostgreSQL 16 a recent execution when one is visible), creates a
hypothetical index with `hypopg_create_index` in its own session, costs it
again, resets hypopg and rolls back: nothing is created on the database and no
lock is taken on the table. The result shows "Planner would use it" or
"Planner would not use it", the planner cost before and after with their
ratio (planner units, not milliseconds), the size hypopg estimates and the
time of the validation; a key with a descending column is costed in ascending
order and marked approximate. The server keeps the newest result per database,
statement and key (`index_validations`, migration 0040) and returns it as the
suggestion's `validation` field, so it shows again on the next visit.
The `hypopg` extension must be installed in the database by its owner
(`CREATE EXTENSION hypopg;`); pglens never installs it, and without it the
command fails with `hypopg_missing` and the console says which database needs
it. An agent older than this command answers `unknown command kind`, shown as
the failure.

The page's Search everything panel searches all that pglens collected for the
server in the selected range (`GET /api/v1/instances/{id}/search`), grouped as Indexes,
Tables, Columns and Queries, with at most 50 matches per group and the total
of each; a group with more matches than it lists says "Showing N of M". Like
the other server searches it waits 300 ms after the last keystroke, needs at
least 2 characters and keeps the term in the URL as `q`. From 1600 px wide
each group's list is at most 160 px high and scrolls, so the tab's table
stays in view. An index link opens the index, expanded, on the Indexes tab; a
table or column link opens the table on the Dead rows tab; a query link opens
the statement search on Slowest queries in the same range.

#### Alerts

Alerts shows firing and suppressed alerts, editable rules where permitted,
silences with their preview, and the fleet-wide event timeline. Suppression
does not resolve an alert; delivery to Slack, Google Chat, a generic webhook, Teams, PagerDuty or email
is configured in the server environment or from the Notifications tab of
Settings, which shows its state and sends a test message.

#### Settings

Settings has seven tabs, in this order. `?tab=` in the URL names the open tab
(`inventory`, `preferences`, `retention`, `advisor`, `notifications`, `names`,
`audit`); without it, or with an unknown value, Settings opens on Inventory.

| Tab | Holds |
|-----|-------|
| Inventory | instances, permission tiers and available actions, agents, databases by instance (read-only) |
| Preferences | theme, default time range, refresh interval, table page size, time zone and language of this browser |
| Data retention | days of history kept per metrics family |
| Advisor rules | rule on/off switches and the two observation windows |
| Notifications | state of the six channels (Slack, generic webhook, Google Chat, Microsoft Teams, PagerDuty, email), a write-only address per channel, and a test send |
| Names | cluster names and instance display names |
| Audit & server | the command audit and the server information (read-only) |

The Preferences tab sets the console's theme (light, dark, or system, which
follows the operating system; the theme button in the header changes the same
preference), the default time range pages open with when the URL names none
(1, 2, 4, 6, 8 or 24 hours, 3 or 7 days), the refresh interval, and the table page
size (20, 50 or 100 rows) used when the URL sets none. The refresh interval is
Automatic by default, which keeps each page's own interval; 15, 30 or 60
seconds, or Off, applies only to the pages that refresh every 15 seconds or
slower and moves their stale-data warning with it; Off stops their refresh and
hides the warning. Locks, activity, metric charts, events and running commands
keep their faster refresh. A range
or page size in a link still wins over the preference. Preferences are stored
in the browser's local storage (`pglens.preferences`), apply at once to every
open page, and are not sent to the server: other browsers and other users keep
their own. Reset to defaults restores all six.

Time zone and Language default to the server's (`PGLENS_TZ`, `PGLENS_LANG`,
read from `/api/v1/session`); This browser follows the browser's own zone or
languages, or a fixed choice applies. Console times are shown in that zone;
links, exports and the API stay in UTC. The language changes every page, the
inline help, and the advisor findings and readiness texts the server renders
for this browser (header `X-Pglens-Lang`); what is stored stays English, and
vacuum, WAL, checkpoint, deadlock, ctid, xmin, `pg_*`, setting names and SQL
stay English in every language. The language of alert notifications is set per
channel on the Notifications tab (Server default follows `PGLENS_LANG`); the
test message stays English.

The Data retention tab shows how many days of history each metrics family
keeps (`metrics`, `metrics_statements`, `metrics_ash`, `metrics_replication`,
`metrics_tables`, `metrics_indexes`, `metrics_bloat`, `log_events`,
`plan_samples`, `autovacuum_runs`, `metrics_processes`) and changes it, reading
and rewriting the TimescaleDB retention policy of the family's hypertable
(`GET /api/v1/settings/retention`, `GET /api/v1/settings/retention/preview`,
`PUT /api/v1/settings/retention/{family}`). The days are a whole number from
the family's minimum (3; 8 for bloat estimates, one day past their 7-day
compression delay) to 365.
Preview counts the chunks and bytes a shorter retention would drop; a
shortening, or a policy for a family that has none, is applied only after
the confirmation (`"confirm": true`), and the chunks are deleted by
TimescaleDB at the next run of the policy, not at once: take a backup first.
A change keeps the policy's daily schedule, so the new value applies at its
next daily run, at most a day later and sooner when that run is near: a run
already in progress finishes with the old value, and a policy whose last run
failed keeps its retry, minutes away. A policy given to a family that had none
first runs one day after it is created.
A lengthening deletes nothing. A retention policy set outside the console
without a `drop_after` is shown and is not replaced. The 90-day purges of
events, unseen query texts, resolved alerts (with their deliveries and expired
silences) and resolved findings are fixed and are not part of this tab; see
[docs/LIMITS.md](docs/LIMITS.md#14-history-is-deleted-by-retention-policies-and-fixed-purges).

#### Retention and rollups

The tab has two views. **Raw data** is every sample the agents send, kept
30 days by default (90 for bloat estimates and autovacuum runs, 14 for log
lines, 7 for per-process metrics), at most 365. **Hourly rollups**
are three TimescaleDB continuous aggregates that condense raw data to one row
per hour and outlive it:

| Rollup family | Built from | Keeps |
|---|---|---|
| `metrics_1h` | `metrics` | per series: average, maximum, minimum, sample count |
| `metrics_statements_1h` | `metrics_statements` | per statement: average rates, scraped seconds |
| `metrics_ash_1h` | `metrics_ash` | per wait event and query: samples, ticks, window seconds |

A rollup keeps 730 days by default, at least 31 and at most 1825 (five years);
its policy refreshes the last three days every 30 minutes, so the newest hour
appears about an hour late. When a request range starts before the raw
retention horizon plus one hour, the statements list (`/api/v1/statements`),
Wait events (`/api/v1/ash`, `/api/v1/ash/top`) and the statements charts of the
instance Overview (`/api/v1/instances/{id}/workload/series`) are answered
entirely from the rollup: the response carries `"resolution": "1h"`, the step is
at least one hour, and the console notes "Hourly averages (older than raw
retention)". The ASH rollup keeps no user, client address, application or
session state: on such a range the server refuses those groupings and filters
(400) and the console disables them. Instance metric, table, index and
replication charts and period comparison read raw data only (`metrics_1h` has
no reader yet), so a range past the raw retention shows them empty.

The Advisor rules tab lists every advisor rule with its category, severity,
scope and minimum permission tier, and an Enabled switch per rule
(`GET /api/v1/advisor/rules`, which reports `enabled` and `overridden` for each
rule; `PUT /api/v1/advisor/rules/{id}/override` with `{"enabled": false}` or
`{"enabled": true}`). Disabling a rule stores an override in the pglens
database, shared by every console user. At the next evaluation the advisor
skips the rule and resolves its open, degraded and muted findings, adding
`"resolved_reason": "rule_disabled"` to their evidence; the resolved findings
then follow the 90-day purge like any other. Enabling the rule deletes the
override, and its findings reopen at the following evaluation if the condition
still holds. The evaluation runs every `PGLENS_ADVISOR_INTERVAL` (15 minutes by
default). Rule thresholds cannot be edited. The Observation windows view sets
`window.unused_index` and `window.backup_history` (`GET` and
`PUT /api/v1/settings/advisor-windows`, values in seconds, from 1 hour to 90
days; `null` resets a window to its 7-day default). The advisor reads the
stored windows at most every 30 seconds and judges with them from its next
evaluation: `window.unused_index` is the history `index.unused` needs, and
`window.backup_history` the monitoring history after which the backup rules
stop being degraded. On PostgreSQL 16 and later an index never scanned since
a statistics reset older than `window.unused_index`, or whose `last_idx_scan`
is older than the window with no scan pglens recorded inside it, is judged at
once, without that history, unless pglens saw the index being created (see
[Advisor findings](#advisor-findings)).
pglens's own index history is bounded by the retention of `metrics_indexes`
(30 days by default): with a longer window, an index judged on that history
alone stays degraded, and the reason names the window and the kept history;
a standby's scans are read from the same kept history. A base backup still
counts as recent for a fixed seven days, and as a backup strategy for a fixed
30 days, whatever the window.

The Notifications tab lists the six alert delivery channels — Slack,
generic webhook, Google Chat, Microsoft Teams, PagerDuty and email (see
[Alerting](#alerting) for each one's address) — with whether each is
configured, where its address comes from (Environment or Console), the host
name of its address (`events.pagerduty.com` for PagerDuty, `N recipients` for
email), and the environment variable that sets it
(`GET /api/v1/notification-channels`, `source` being `env` or `ui`). An address
comes from the server environment (`PGLENS_ALERT_SLACK_WEBHOOK_URL`,
`PGLENS_WEBHOOK_URL`, `PGLENS_GOOGLE_CHAT_WEBHOOK_URL`,
`PGLENS_TEAMS_WEBHOOK_URL`, `PGLENS_PAGERDUTY_ROUTING_KEY`, their `_FILE`
forms, and the legacy
`PGLENS_SLACK_WEBHOOK_URL[_FILE]`; see [Configuration](#configuration) and
`deploy/server.example.env`), read at start, so a change there needs a
restart; or it is stored from the console. Save / Replace
(`PUT /api/v1/notification-channels/{kind}` with `{"url": …}`) stores the
address in the pglens database (`notification_channels`), where it overrides
the environment, and the next alert and test of the channel use it without a
restart. A webhook address must be `https`, or `http` only for `localhost` or a
literal loopback or private address, with a host, no fragment, no spaces, tabs
or line breaks and at most 2048 characters. A console user can therefore make
the server post to any `https` endpoint and to private `http` addresses; no
channel follows a redirect (a redirect answer is a failed delivery), so it
never posts to a host that was not checked. It is write-only: the field is a
masked text field outside any form, so no password manager offers to save it,
that is never filled and is cleared once saved, and no response, page or
pglens log line holds the address, only its host; the log names the channel,
the requester and the host. PostgreSQL's own statement logging on the pglens
database (`log_statement = all`, `log_min_duration_statement`, `auto_explain`,
pgaudit) can log the parameters of the write, the address with them. Remove stored value
(`DELETE /api/v1/notification-channels/{kind}`, after a
confirmation) deletes the stored address, and the channel goes back to the
environment's address, or to not configured. The address is stored without
encryption at rest (see `docs/LIMITS.md`). Only the server process that took
the change switches at once; another replica on the same database uses it from
its next start. Send test
(`POST /api/v1/notification-channels/{kind}/test`, `kind` being `slack`,
`webhook`, `google_chat`, `teams`, `pagerduty` or `email`) posts the message "pglens test notification"
(rule `pglens.test`, severity `info`) through the same channel the alerts use
and waits at most 10 seconds; a fast failure (a server error or an unreachable
host) may be retried within them.
The answer carries `delivered`, a `status` of `delivered`, `failed` or
`timeout`, and on failure the `error` with the webhook address redacted; a
failed delivery is still a 200. Nothing is recorded as a delivery, and the
server log notes only the channel, the requester and the outcome, with the
redacted error on failure. One test per
channel runs at a time: a second request while one is in flight is refused with
429. A channel that is not configured answers 409.

The Names panel gives a cluster a name and an instance a display name
(`PATCH /api/v1/clusters/{id}` with `{"name": …}`, `PATCH
/api/v1/instances/{id}` with `{"display_name": …}`). A name has 1–64
characters, no control or invisible characters, and is unique without regard
to case (a duplicate is refused with 409); an empty name restores the default
labels (`Cluster <id>`, or `address:port` for an instance). The names then
replace the identifiers wherever the console labels a cluster or an instance —
fleet cards, page titles, breadcrumbs, server pickers, the findings filters,
the alert and event tables and the topology graph — with the identifier or
address in the tooltip, and they survive restarts and inventory refreshes.

The Audit & server tab has two views. Command audit has one entry per event
of a command — its request, its result (`ok`, `error` or `rejected`) or its
expiry — with the arguments, the time and any detail. `requested_by` names
the credential that asked (`api-token`, or `ui-session` with a short hash of
the session) and the client address; it does not identify a person, since
pglens has no user accounts. Server info shows the interface build, the API
contract, the session expiry and the product limits.

Not configurable from the console, and why:

- The 90-day purges of events, unseen query texts, alert history and resolved
  findings, and the notification retries (3 attempts of 10 seconds, 45
  seconds in all) are code constants, not settings. The compression delays
  and chunk intervals are set by the schema migrations. Queued commands, the
  command audit and captured query plans have no purge and are kept.
- The UI password is a secret of the deployment; changing it from the console
  would need a credential store and weaken it.
- The agent bearer token is not rotated from the console: rotating it needs a
  change on every agent.
- Webhook addresses can be stored from the console but never read back: they
  are secrets, so the console and the API only ever show their host.
- The other server environment variables and flags (`PGLENS_DSN`,
  `PGLENS_LISTEN`, `PGLENS_UI_ENABLED`, `PGLENS_UI_SESSION_TTL`,
  `PGLENS_UI_COOKIE_SECURE`, `PGLENS_ALERT_INTERVAL`,
  `PGLENS_ADVISOR_INTERVAL`, `PGLENS_COMMAND_TTL`) are read once at start; a
  change needs a restart.
- `agent.yaml` (targets, checks and intervals, buffer, host metrics, commands)
  stays on the agent: there is no channel from the server to configure an
  agent, and the agent stays read-only.
- Advisor thresholds and the advisor's fixed windows, including the base-backup
  age limits: the advisor exposes none.
- Alert rules, silences and finding mutes are edited on the Alerts and Advisor
  pages, not in Settings.

The selected time range is reflected in the URL, so a view can be shared as a
link. Keyboard shortcuts are available for the main destinations and filters:

- `g f` — Fleet
- `g q` — Slowest queries
- `g a` — Alerts
- `g s` — Settings
- `/` — focus the primary filter
- `?` — open the shortcut sheet; Escape closes it

When `PGLENS_UI_PASSWORD` is configured, sign in to obtain a session cookie and
use the authenticated HTTP API examples below. The agent's bearer token also
authenticates API requests. `/healthz`, `/readyz` and `/metrics` remain open for
probes and monitoring.

### Configuration

| Env | Type | Default | Meaning |
|-----|------|---------|---------|
| `PGLENS_DSN` | DSN | — | TimescaleDB connection (required) |
| `PGLENS_LISTEN` | `host:port` | `:8080` | HTTP listen address |
| `PGLENS_BOOTSTRAP_TOKEN` | string | — | shared secret for agent auth (**required**: the server exits at startup if neither this nor the `_FILE` form resolves to a non-empty token) |
| `PGLENS_BOOTSTRAP_TOKEN_FILE` | path | — | file containing the token (trailing newline trimmed); an unreadable or empty file is a startup failure, not a fallback |
| `PGLENS_UI_PASSWORD` | string | unset | shared password that enables browser/API session authentication |
| `PGLENS_UI_PASSWORD_FILE` | path | unset | password file; trailing newline trimmed and takes precedence over the inline value |
| `PGLENS_UI_SESSION_TTL` | duration | `24h` | session-cookie lifetime; accepted range is `5m` to `720h` |
| `PGLENS_UI_ENABLED` | bool | `true` | serves the UI assets; `false` disables the static assets only — the credential gate on the API stays installed, so requests still need the agent token or a session cookie |
| `PGLENS_UI_COOKIE_SECURE` | bool | `auto` | sets cookie `Secure` for TLS/`X-Forwarded-Proto: https`; `true`/`false` force the attribute |
| `PGLENS_ALERT_INTERVAL` | duration | `30s` | alert evaluation interval |
| `PGLENS_ADVISOR_INTERVAL` | duration | `15m` | advisor finding evaluation interval |
| `PGLENS_COMMAND_TTL` | duration | `5m` | lifetime of an on-demand command before expiry |
| `PGLENS_LANG` | language code | `en` | default language of the console, of the server texts it shows (advisor findings, readiness) and of alert notifications; `it`, `it-IT` and `IT_it` all select Italian, a code with no catalog falls back to English. Languages: `en`, `it` (see [Adding a language](#adding-a-language)) |
| `PGLENS_TZ` | IANA zone | `UTC` | time zone of notification times and the console's default zone (for example `Europe/Rome`); an unknown zone logs a warning and stays UTC |
| `PGLENS_MCP_ENABLED` | bool | `false` | serves the read-only [MCP server](#mcp-server) at `POST /mcp`; any value other than empty, `true` or `false` stops the server at start |
| `PGLENS_MCP_ALLOWED_ORIGINS` | list | unset | comma-separated browser origins (`https://host[:port]`) allowed to call `/mcp` besides the server's own; requests without `Origin` are not affected |
| `PGLENS_ALERT_SLACK_WEBHOOK_URL` | URL | unset | enables Slack notifications (preferred name) |
| `PGLENS_ALERT_SLACK_WEBHOOK_URL_FILE` | path | unset | reads the Slack URL; takes precedence over the inline URL |
| `PGLENS_SLACK_WEBHOOK_URL[_FILE]` | URL/path | unset | legacy Slack aliases, still accepted |
| `PGLENS_WEBHOOK_URL` | URL | unset | enables generic webhook notifications |
| `PGLENS_WEBHOOK_URL_FILE` | path | unset | reads the generic webhook URL; takes precedence over the inline URL |
| `PGLENS_GOOGLE_CHAT_WEBHOOK_URL` | URL | unset | enables Google Chat notifications (incoming webhook of a space; the URL carries its key and token, keep it secret) |
| `PGLENS_GOOGLE_CHAT_WEBHOOK_URL_FILE` | path | unset | reads the Google Chat URL; takes precedence over the inline URL |
| `PGLENS_TEAMS_WEBHOOK_URL` | URL | unset | Microsoft Teams workflow URL for alert delivery (Adaptive Card) |
| `PGLENS_TEAMS_WEBHOOK_URL_FILE` | path | unset | reads the Teams URL; takes precedence over the inline URL |
| `PGLENS_PAGERDUTY_ROUTING_KEY` | key | unset | PagerDuty Events API v2 routing key (32 letters or digits; invalid stops the start) |
| `PGLENS_PAGERDUTY_ROUTING_KEY_FILE` | path | unset | reads the routing key; takes precedence over the inline key |
| `PGLENS_SMTP_HOST` | host | unset | mail server of the email channel; unset turns email off |
| `PGLENS_SMTP_PORT` | 1–65535 | `587` | mail server port |
| `PGLENS_SMTP_USERNAME` | text | unset | SMTP user; set together with the password |
| `PGLENS_SMTP_PASSWORD` | text | unset | SMTP password; never logged |
| `PGLENS_SMTP_PASSWORD_FILE` | path | unset | reads the SMTP password; takes precedence over the inline one |
| `PGLENS_SMTP_FROM` | address | unset | sender address; required with `PGLENS_SMTP_HOST` |
| `PGLENS_SMTP_TLS` | `starttls`, `tls`, `none` | `starttls` | `starttls` requires STARTTLS; `tls` is implicit TLS (465); `none` is plain and sends credentials only to localhost |
| `PGLENS_TRACE_URL_TEMPLATE` | URL | unset | `http(s)` URL containing `{trace_id}`; the console links each trace id to your tracing tool; an invalid template stops the server at start; see [Linking queries to services](#linking-queries-to-services) |

The bootstrap token is a shared secret; this release has no token rotation, no mTLS, and no approval queue. Revocation is supported: `UPDATE agents SET revoked_at = now()` makes the next push return 401.

### Adding a language

A language is one code (`de`, `fr`, …) added in the same change to the console,
the help, the server and the tests; English defines every key and the others
follow it.

1. Registry: add `{ "code", "name", "intl", "status" }` to
   `web/src/i18n/locales.json` (`name` in the language itself, `intl` the BCP 47
   tag for numbers and dates, `status` `beta` until reviewed, then `stable`).
2. Console texts: copy `web/src/i18n/messages/en/` to `messages/<code>/` and
   translate every area file, typed `Translation<typeof en>`; keep keys,
   `{placeholders}` and ICU plural forms. The catalog loads lazily as chunk
   `i18n-<code>` (budget 64 KiB gzip, `make web-budget`).
3. Domain texts: `web/src/i18n/domain/<code>/` (captions, column hints, rule
   sentences, glossary, units, events), shaped like `domain/it/`.
4. Inline Help: `web/src/lib/help/topics/<code>/`, one file per topic plus
   `index.ts`; add the code to `HELP_LANGS` (`web/src/lib/help/types.ts`) and
   the chapter titles to `catalog.ts`. Keep the English skeleton: section ids,
   blocks, SQL, `code`, links and `{{ui:key}}` marks. A language without a help
   folder reads the English guide.
5. Server: `internal/i18n/locales/<code>.json` (notifications),
   `advisor_<rules file>.<code>.json` (findings) and `readiness.<code>.json`,
   same keys and placeholders as English; a decimal-comma language also goes in
   `decimalComma` (`internal/i18n/i18n.go`). `PGLENS_LANG=<code>` and the
   notification channel languages accept it once the catalog exists.
6. Terms: add the language to `docs/i18n/glossary.md`; vacuum, WAL,
   checkpoint, deadlock, ctid, xmin, `pg_*`, setting names and SQL stay English.
7. Tests: add cases to `web/src/i18n/testdata/format-cases.json` (run by vitest
   and by Go), clear `web/node_modules/.vitest-cache` (new catalogs are found by
   `import.meta.glob`), then run `make i18n-check`, the gates of
   [Running the checks](#running-the-checks) and `make web-coverage-gate web-budget`.
   They check key, placeholder and plural parity (I18N-001, `TestCatalogParity`),
   the help skeleton (I18N-005/006, HELP-001…011) and the literal-text guard
   (I18N-002). The live spec `web/e2e/i18n_it.spec.ts` (I18N-E2E-001) is the
   model for a check of the new language on a running stack.

## On-demand operations

On-demand commands use a pull channel: the server queues a command and the
agent polls for work. The server never opens an inbound PostgreSQL connection
to an agent target. Supported commands are `explain`, `cancel`, `terminate`,
`pgstattuple` and `index_check`; every request, result, rejection, error and expiry is
recorded in the command audit stream, with the credential that requested the
command. A claim is visible in the command's state, not in the audit.

The pull channel is available by default, but each target is deny-by-default
for mutating or potentially expensive operations:
`targets[].allow_explain_analyze` and `targets[].allow_signal` default to
`false`. Set `commands.enabled: false` for a strictly read-only agent.

```sh
INSTANCE_ID=11111111-1111-1111-1111-111111111111

# Run the HTTP API sign-in block once first; these commands reuse cookies.txt.

# Queue EXPLAIN (the command carries queryid and options, never SQL text).
COMMAND_ID=$(curl -s -b cookies.txt -X POST "http://localhost:8080/api/v1/instances/$INSTANCE_ID/commands" \
  -H 'Content-Type: application/json' \
  -d '{"kind":"explain","args":{"queryid":1234,"datname":"app","analyze":false}}' \
  | jq -r .command_id)

# Poll state/result, then inspect the persisted plan history and audit trail.
curl -s -b cookies.txt "http://localhost:8080/api/v1/commands/$COMMAND_ID" | jq .
curl -s -b cookies.txt "http://localhost:8080/api/v1/plans?instance_id=$INSTANCE_ID&queryid=1234&datname=app" | jq .
curl -s -b cookies.txt "http://localhost:8080/api/v1/instances/$INSTANCE_ID/command-audit" | jq .
```

`explain` resolves the query through `pg_stat_statements`, in the database
named by `datname` (the statement recorded there, never another database's
text with the same `queryid`); when that database has no view, the text is
read through the database the agent reads statements through, and the plan is
still made in `datname`. Plan-only `EXPLAIN` requires permission tier
T1. `pg_stat_statements` replaces constants with `$n` placeholders, so a
normalised statement is planned with `GENERIC_PLAN` on PostgreSQL 16 or later;
before 16 with the constants of a recent execution `pg_stat_activity` shows, or
else as a prepared statement planned with `plan_cache_mode = force_generic_plan`.
`EXPLAIN ANALYZE` executes the statement: the agent accepts it at T1 only
when the target sets `allow_explain_analyze: true`, only for a read-only
statement (`SELECT`, `VALUES`, `WITH`, `TABLE`) whose plan passes the guard
described below, and runs it inside a `READ ONLY`
transaction that is rolled back, bounded to 30 seconds (15 seconds for
plan-only). A statement with placeholders needs their values: the ones the
operator types (`args.params`, bound as parameters and never spliced into the
text), or else those of a recent execution `pg_stat_activity` shows; with
neither it is refused. Plan-only `EXPLAIN` of `INSERT`, `UPDATE`, `DELETE` or `MERGE`
needs the write privilege on the table, which a read-only monitoring role does
not hold, so PostgreSQL refuses it. The web interface additionally offers ANALYZE
only at T2 and after explicit confirmation. A plan shows the constants of the
statement and of the views and functions the planner expanded (a view over
`dblink` shows its connection string), so the agent applies the credential
rule of the statement texts (see [Known limits](#known-limits)) to
both: a statement whose text would be withheld is not explained, and a plan
with a sign of a credential is not sent. The error a command returns is sent
as a fixed text when it has such a sign, since a database error can quote the
statement it ran.
`cancel` and `terminate` require T2 and `allow_signal: true`, and only target
client backends. On a standby they act on the standby's own sessions; grant
`pg_signal_backend` on the primary (roles replicate) and the agent re-reads the
tier before each command, and PostgreSQL still refuses to signal a superuser's
session (the command then fails with its error). `pgstattuple` requires T1 and the `pgstattuple` extension
already installed in the relation's database; it runs inside a `READ ONLY`
transaction bounded to 50 seconds, and the server files the result as that
table's bloat measurement (method `pgstattuple`). pglens never installs
extensions. Command results are immutable, and expired commands reject late
results.

Security and operational boundaries:

- pglens's own statements do not write to a monitored database. Every
  connection the agent opens sets `default_transaction_read_only = on` before
  first use, so every transaction — from a check, from ASH or from a command —
  starts read-only and PostgreSQL itself refuses `INSERT`/`UPDATE`/`DELETE`,
  DDL and `nextval()`. Some effects lie outside a transaction: a rollback does
  not undo them and the read-only setting does not refuse them. They are a
  `dblink` call, a session advisory lock, a WAL message, a signal to another
  backend, and a transaction ID. The checks never make them. Only the opt-in
  commands can: `EXPLAIN ANALYZE` refuses a statement whose plan reaches one
  before it runs, and cancel and terminate are the signals themselves, which
  need the T2 grant and `allow_signal`.
  [docs/LIMITS.md](docs/LIMITS.md#4-explain-analyze-executes-the-statement)
  lists the effects that remain. The checks read catalog views and statistics
  functions covered by `pg_monitor` (for example `pg_ls_archive_statusdir()`
  for the archiver's backlog); `explain` and `pgstattuple` additionally open
  an explicit `READ ONLY` transaction and roll it back. The agent sets only
  session parameters (`application_name`, `statement_timeout`, `lock_timeout`,
  `idle_in_transaction_session_timeout`, `search_path`, `jit`).
- Every agent session searches `pg_catalog` alone, whatever `search_path` the
  database or the role sets, and names the objects of `pg_stat_statements` and
  `pgstattuple` with the schema the extension was installed in. A database
  owner can therefore not put a function of their own in place of a built-in
  the agent calls and have it run with the monitoring role's privileges.
  `EXPLAIN` alone plans the user's statement with the database's own
  `search_path`, so that its tables resolve as they did for the application,
  behind the guard described below.
- The `monitoring_role` check reports, every ten minutes, what would let the
  role the agent connects as write if a session of it left read-only mode
  (an attribute, a membership, owned objects) and whether the role defaults
  to read-only transactions; the `security.*` advisor rules raise it.
  `pglens-agent check` prints the same and exits 1 for a role that could write.
- The catalog checks read the system catalogs only. `trigger_inventory`
  reports, every five minutes and for each monitored database, every user
  trigger with its state, timing, events and function, and each internal
  trigger a constraint relies on once it is disabled (`ALTER TABLE ...
  DISABLE TRIGGER ALL` stops enforcing foreign keys). A partition's
  inherited trigger is reported only when its state differs from its
  parent's. `fk_indexes` reports, every fifteen minutes, the foreign keys no
  valid, non-partial index leads with, so that deleting a referenced row
  scans the referencing table. `table_columns` reports, hourly and for each
  monitored database, the columns of its largest tables (up to 1,000), with their
  type, width and NOT NULL, and the planner's `n_distinct`, `null_frac` and
  `avg_width` where the role may read `pg_stats` (T1); the server uses them to
  size and rank index suggestions. The same check reports each of those
  tables' valid index definitions (`pg_get_indexdef`), so a suggestion never
  repeats an index that exists. `extensions` reports, hourly, each
  database's extensions with their version and the version the server's
  installed packages would update them to; `postgis_columns` reports, hourly,
  the geometry and geography columns of each database that has PostGIS, with
  their subtype and SRID (decoded from the column's type modifier, without
  calling a PostGIS function), whether `spatial_ref_sys` defines the SRID,
  and the GiST, SP-GiST or BRIN index that serves spatial searches. pglens
  never runs `ALTER EXTENSION` or `postgis_extensions_upgrade()`; the advisor
  only suggests them. `sequences` reports, every ten minutes, each
  sequence with the column it feeds (OWNED BY, identity or a default) and
  how much of its range it has used, counted up to the nearer of its own
  bound and the bound of that column's integer type. It reads a sequence's
  value with `pg_sequence_last_value()` only where the role has SELECT on
  it (tier 1 has it on every sequence), a hundred sequences per statement
  so the locks a read takes stay few; it never calls `nextval()`. Grant
  SELECT on a sequence, never USAGE: USAGE allows `nextval()`, which
  advances it. `partitions` reports, every ten minutes, each partitioned
  table with its whole tree: leaf partitions and depth, estimated size and
  rows, the default partition and its rows, the partitioned indexes that are
  not valid, when the table was last analyzed, and, for a table
  range-partitioned on a date or timestamp column, how far its partitions
  reach. It takes no lock on any table: the tree is walked through
  `pg_inherits`, sizes come from `relpages`, and bounds and the partition
  key are read without the functions that lock each partition
  (`pg_partition_tree`, the size functions, `pg_get_partkeydef`), so a
  partition held by `ALTER TABLE` or `VACUUM FULL` does not stop it.
  `function_stats` reports, every five minutes, the calls and time of the
  tracked functions with the most time in their own body and the most calls
  (overloads apart), and the `track_functions` value of each database's
  sessions: with the default `none`, `pg_stat_user_functions` is empty.
  `pl` tracks functions in a procedural language at little cost; `all`
  also tracks SQL and C functions at a higher one, and an SQL function the
  planner inlines is never tracked. pglens never changes the setting, and
  never resets statistics. `function_security` reports, every fifteen
  minutes, each SECURITY DEFINER function or procedure outside extensions,
  with the role it runs as, the `search_path` it pins and whether PUBLIC may
  execute it. `logical_replication` reports, every minute, each subscription
  of the instance with its database, slot, publications, whether its apply
  worker runs and when it last heard from its publisher, and its error and
  conflict counters, and the decoding counters of each logical slot (spilled
  and streamed transactions). It reads `pg_subscription` column by column
  and never `subconninfo`, which holds the connection string and its
  password. `wal_directory` sizes `pg_wal` every minute with
  `pg_ls_waldir()`, which `pg_monitor` may execute; without that grant the
  sizes are left out. `database_size` sizes each database every fifteen
  minutes with `pg_database_size`, which adds up its files without reading
  them or taking a lock; the instance page shows each database's growth over
  24 hours and 7 days from that history. `slru` reports, every minute, the counters of each
  SLRU cache (commit log, subtransactions, multixacts, ...), named as 17
  and later name them on every version so an upgrade keeps one series.
  `recovery` reports, every 30 seconds on a standby and nothing on a
  primary, the standby queries replay cancelled by database and conflict
  reason, whether replay is paused, and the WAL prefetcher's counters;
  `database_stats` also counts temporary files. The instance page lists
  them under "Logical replication" and "Server internals", and
  the catalog objects under "Schema objects"; the `trigger.*` rules
  raise disabled triggers, `index.fk_unindexed` the foreign keys, the
  `extension.*` and `postgis.*` rules outdated extensions, unindexed spatial
  columns and undefined or mixed SRIDs, the `sequence.*` rules sequences
  near their limit and columns narrower than their sequence, and the
  `partition.*` rules partitions about to run out, rows in default
  partitions, invalid partitioned indexes and partitioned tables never
  analyzed, the `function.*` rules SECURITY DEFINER functions that do
  not pin `search_path` and databases whose function calls are not
  tracked, the `subscription.*` and `logical_slot.*` rules disabled,
  stalled or failing subscriptions and slots that spill decoding to disk,
  the `standby.*` rules standby queries cancelled by replay and paused
  replay, and `wal.directory_large` WAL held back in `pg_wal`.
- The integration suite proves the boundary: INT-RO-001 runs every check and
  command at T2 and asserts that the database and the shared catalogs are
  unchanged and that every statement the role sent, as `pg_stat_statements`
  recorded it, reads. INT-RO-002 does the same on the PostGIS images, with
  spatial columns in the fixture.
- With `commands.enabled: false` the agent does not poll or execute on-demand
  commands at all.
- The server validates authentication, envelope shape, command state and expiry;
  the agent is authoritative for capability, target-policy and execution gates.
- `EXPLAIN ANALYZE` executes the selected statement. The read-only transaction
  stops it from changing this database's data; effects outside the transaction
  (a `dblink` call, a signal, a session advisory lock) are not undone by it,
  so the agent first inspects the statement, the database and the `EXPLAIN
  (VERBOSE)` plan and refuses ANALYZE when anything could have such an effect:
  a user-defined function, a function of an extension that is not known to
  only compute, a volatile built-in that is not known to only read, a foreign
  or custom scan, or a user-defined operator, cast, domain or aggregate whose
  calls a plan can hide. A session holding `pg_signal_backend` plans as
  `pg_read_all_data`, and every `EXPLAIN` connection is closed after use. The
  statement still consumes database resources and takes locks; see
  [docs/LIMITS.md](docs/LIMITS.md#4-explain-analyze-executes-the-statement)
  for what remains outside these checks. Keep `allow_explain_analyze: false`
  unless this is acceptable for the target.
- Query text is never sent in a command payload. Plan history stores the plans
  requested here and, with the log reader on, those `auto_explain` writes (see
  [Automatic plans](#automatic-plans)); placeholders may prevent a useful plan
  for parameter-sensitive statements.
- Plan-history comparison is valid only within the same cluster; the UI does
  not compare plans from different clusters.

## Alerting

The server evaluates eleven built-in Tier 0 rules: `agent_down`, `instance_unreachable`, `check_failing`, `no_primary_in_cluster`, `agent_buffer_full`, `clock_skew`, `cardinality_budget_exceeded`, `failover_detected`, `split_brain_detected`, `slot_inactive`, and `slot_lost`. Tier 0 rules are always enabled. The Tier 1 rules are seeded with the store and editable from the Alerts page or the alert-rules endpoint: `conn.near_max`, `conn.idle_in_transaction`, `txn.long_running`, `txn.wraparound_risk`, `txn.multixact_wraparound_risk`, `db.deadlock_rate`, `archive.failing`, `disk.free_low`, `replica.lag_high`, `replica.all_standbys_lagging`, `replica.no_sync_standby`, `replica.redundancy_reduced`, `log.panic`, `log.corruption`, `log.disk_full` and `log.out_of_memory`.

Four of those rules watch the collector itself rather than PostgreSQL, and the
series they compare are derived at ingest instead of being scraped from a
database. They are written to `metrics` like any other gauge, per instance, on
every push — so they also carry the zero sample that resolves the alert:

| Metric | Rule | Produced by |
|--------|------|-------------|
| `pglens_check_error_rate` | `check_failing` | server, fraction of the push's checks that reported an error |
| `pglens_cardinality_truncated_rate` | `cardinality_budget_exceeded` | server, fraction of the push's results truncated by a cardinality budget |
| `pglens_agent_clock_skew_seconds` | `clock_skew` | server, unsigned difference between the push's `sent_at` and the receive time |
| `pglens_samples_dropped_rate` | `agent_buffer_full` | agent, samples per second lost to a full disk buffer since the previous push |

The two cluster-scoped Tier 1 replication rules (seeded with the store) are aggregated across the
cluster's standbys, not per standby: `replica.all_standbys_lagging` compares
the *smallest* replay lag among them (so it fires only when every standby is
above the threshold), and `replica.no_sync_standby` counts the standbys whose
`sync_state` is `sync` or `quorum`. Each opens one alert per cluster.
`replica.no_sync_standby` applies only to a cluster whose primary sets
`synchronous_standby_names`; an asynchronous cluster is not evaluated, and a
synchronous primary that has lost every standby fires with a count of zero.

`replica.redundancy_reduced` (warning, cluster scope) fires when a cluster
streams to fewer standbys than it has members: its derived metric
`pg_missing_standby_count` is the number of instances of the cluster seen in
the last hour (revoked agents excluded), less the primary, less the standbys
with a stream reported in the last 60 seconds (a sender row of an upstream, or
the standby's own receiver row while streaming). A down, disconnected or not
yet rejoined standby, or an old primary left down after a failover, raises it
about one to two minutes after the loss; it resolves when every member streams
again. A member silent for more than one hour is no longer counted, so the
alert resolves then even if that node is still down (`agent_down` keeps
firing for it). A single-node cluster is not evaluated. Limits: the walsender
state is not stored, so a standby still in `catchup`, a logical walsender
and a WAL client such as `pg_receivewal` count as streaming and can hide a lost
standby (`pg_basebackup` walsenders do not count); an instance re-registered
under a new id counts twice for one hour. The 60-second freshness bound
assumes the default 10-second replication check interval and a push delay or
agent clock skew well below 50 seconds; beyond that the alert reads a live
stream as missing.

The per-instance replication rules (`replica.lag_high`) are evaluated per
standby: each standby a primary reports is a separate alert, labelled with its
name, so one lagging standby cannot hide behind a healthy one. `agent_down`
skips instances whose agent was revoked: a revoked agent stops pushing by
design.

`db.deadlock_rate` fires on any deadlock, per database: its default threshold
is a rate above 0 with no duration. `pg_deadlocks_total` is stored as a
per-second rate over one scrape interval, so a single deadlock reads as about
0.033 per second at the default 30-second interval; the original default (above
0.1 per second for 300 seconds) never fired on real, sporadic deadlocks, and
store migration 0026 resets it when it still has those values (a rule edited
through the API is left alone). The alert source keeps the newest deadlock of
its lookback window (two minutes at the default evaluation interval), and once
none is left the engine holds the episode for its ten-minute metric grace: the
alert resolves about twelve minutes after the last deadlock, and deadlocks that
recur within that hold extend the open alert instead of notifying again.

Event rules come in two kinds. A *spell* (`instance_unreachable`,
`no_primary_in_cluster`, `slot_inactive`, `slot_lost`) is written once, when
its condition begins, so its alert closes on the state the event describes,
not on the event: on every pass the engine asks whether each open spell still
holds (the instance reports again, a primary reports, no slot of the instance
is inactive or lost in its latest reports) once the alert is two passes old,
and resolves it on the first pass that says no, even while its event is still
in the lookback window. One event opens at most one alert: an event stamped no
later than the newest event of the alert just closed opens nothing, and a
server that restarts or takes over the evaluation reads the alerts resolved
within the lookback for that. A new outage writes a
new event, so it opens a new alert of the same key with its own start and
notifies again. Every other event type is a *pulse*: its alert closes on the
first pass whose lookback holds no occurrence of it, so two occurrences closer
than the lookback plus one pass share one alert (`split_brain_detected` is
written every minute while it lasts and must not page every minute). Limits: a
stored spell rule with a duration (`for`) counts it only while its event is in
the window; the check reads the database clock, so a skew between it and the
event writer above two passes can close an alert as it opens; after a restart,
an event that came while the closed alert was open, after its start, may
reopen it once.

Configure the delivery channels with the variables above or from Settings → Notifications (table below). A silence suppresses notification while the alert remains visible and continues to be evaluated.

Alerts are persisted and evaluated even when no delivery channel is configured.
There are six delivery channels. Each one's address comes from the server
environment or is stored from Settings → Notifications, which overrides the
environment; the console and the API show only the host (I-7) and never the
address, and send a test message through each channel (see [Settings](#settings)).

| Channel | Address | Server environment |
|---------|---------|--------------------|
| Slack | incoming-webhook URL | `PGLENS_ALERT_SLACK_WEBHOOK_URL` or `_FILE` (legacy `PGLENS_SLACK_WEBHOOK_URL`, `_FILE`) |
| Generic webhook | any HTTPS URL (http only for a private host) | `PGLENS_WEBHOOK_URL` or `_FILE` |
| Google Chat | space webhook URL | `PGLENS_GOOGLE_CHAT_WEBHOOK_URL` or `_FILE` |
| Microsoft Teams | workflow URL ("Post to a channel when a webhook request is received"); posts an Adaptive Card | `PGLENS_TEAMS_WEBHOOK_URL` or `_FILE` |
| PagerDuty | Events API v2 routing key, 32 letters or digits; a firing alert triggers an incident, its resolution resolves it (dedup key = alert); shown as `events.pagerduty.com` | `PGLENS_PAGERDUTY_ROUTING_KEY` or `_FILE` (an invalid key stops the start) |
| Email | 1 to 20 comma-separated recipients, set only from the console; shown as `N recipients` | mail server: `PGLENS_SMTP_HOST` (enables it), `PGLENS_SMTP_FROM` (required), `PGLENS_SMTP_PORT` (587), `PGLENS_SMTP_USERNAME` + `PGLENS_SMTP_PASSWORD` or `_FILE` (both or neither), `PGLENS_SMTP_TLS` = `starttls` (default, mandatory STARTTLS), `tls` or `none` (plain; credentials only to localhost) |

Without `PGLENS_SMTP_HOST`, storing email recipients answers 409
`smtp_not_configured`. Webhook paths, routing keys, recipients and the SMTP
password are removed from delivery errors and never logged.

A notification names the rule, the cluster and the instance and, where pglens
knows them, the table, the row (`ctid`), the sessions and read-only SQL to look
further. Its language is the server's (`PGLENS_LANG`), or the one chosen for the
channel in Settings → Notifications
(`PUT /api/v1/notification-channels/{kind}/language`); its times are in
`PGLENS_TZ`. The test message is always English.

Run the HTTP API sign-in block once before these examples; reuse its
`cookies.txt` for every protected request.

```sh
curl -s -b cookies.txt http://localhost:8080/api/v1/alerts | jq .
curl -s -b cookies.txt -X POST http://localhost:8080/api/v1/silences \
  -H 'Content-Type: application/json' \
  -d '{"matchers":[{"name":"severity","value":"warning"}],"reason":"maintenance","starts_at":"2030-08-29T10:00:00Z","ends_at":"2030-08-29T11:00:00Z"}'
curl -s -b cookies.txt http://localhost:8080/api/v1/alert-rules | jq .
curl -s -b cookies.txt -X DELETE http://localhost:8080/api/v1/silences/<silence-id>
```

An alert listing contains objects such as `{"alert_key":"agent_down/...","state":"firing","severity":"critical","cluster_id":"7381927364512345678","suppressed":false}`. The API returns cluster identifiers as strings and timestamps in RFC 3339 format.

## Advisor findings

Advisor findings are durable, ranked statements about the current state of an
instance. Unlike alerts, they are not one-time events: `open` means the rule is
currently firing, `degraded` means a required metric, check, permission tier or
host view is unavailable, `muted` means an operator has temporarily hidden the
finding, and `resolved` means a later pass no longer reproduced it. Muting does
not delete the finding; the next pass restores its real state after the mute
expires or is removed.

Run the HTTP API sign-in block once before these examples; reuse its
`cookies.txt` for every protected request.

```sh
curl -s -b cookies.txt 'http://localhost:8080/api/v1/findings?severity=critical&limit=100' | jq .
curl -s -b cookies.txt 'http://localhost:8080/api/v1/advisor/rules' | jq .
curl -s -b cookies.txt -X POST http://localhost:8080/api/v1/findings/<finding-id>/mute \
  -H 'Content-Type: application/json' \
  -d '{"reason":"accepted risk","until":"2030-08-29T11:00:00Z"}' | jq .
```

The findings listing returns a JSON array, for example:

```json
[{"finding_id":"query.slow_mean/11111111-1111-1111-1111-111111111111","rule_id":"query.slow_mean","severity":"warning","state":"open","scope":"instance","title":"High mean query latency"}]
```

Mute returns the changed state and expiry; remove it with
`DELETE /api/v1/findings/<finding-id>/mute` (which returns `204`):

```json
{"finding_id":"query.slow_mean/11111111-1111-1111-1111-111111111111","state":"muted","muted_until":"2030-08-29T11:00:00Z","mute_reason":"accepted risk"}
```

The rule catalogue is available from `/api/v1/advisor/rules`; it is the
authoritative list of rule IDs, severity, scope, required inputs and minimum
permission tier. Findings are based on collected statistics, not query plans,
so index recommendations are candidates rather than certainties.
`index.unused` and the backup rules need an observation window of history
(`window.unused_index` and `window.backup_history`, seven days each by
default, set in Settings → Advisor rules) and stay degraded until it exists,
except as described below; host-memory rules are unavailable for remote
instances.

The catalogue response is a JSON array, for example:

```json
[{"id":"query.slow_mean","severity":"warning","scope":"instance","needs":["Statements"],"min_tier":"T0"}]
```

Findings are based on collected statistics, while index recommendations remain
candidates for review. The Advisor page described above exposes the same ranked
results and their freshness state.

A finding's ID is `<rule>/<subject>`: the subject is `<database>/<object>` for
a finding about an object in a database (for example
`table.bloat_high/app/public.orders` or `query.slow_mean/app/queryid:42`),
the database alone, or the instance or cluster the finding is about. Escape
the slashes (`%2F`) when you put an ID in a URL path. The listing returns open
and degraded findings first, then by severity and recency, so a `limit` cuts
muted and resolved findings first; resolved findings are kept for 90 days.

How the rules read the collected data:

- The statement rules (`query.*`) total each statement's calls, time and
  blocks over the last 15 minutes. `query.regression` compares its mean with
  the median mean of the previous week.
- `txn.high_rollback_ratio` is evaluated per database: the share of that
  database's transactions rolled back since its statistics were reset.
- `index.unused` waits until pglens has watched the index for its window
  (`window.unused_index`, seven days by default) and uses its peak scan rate
  within that window, so an index that was merely idle for a few minutes is
  not a candidate, and one scanned only before the window is; primary-key and
  unique indexes never are, nor is an index of 10 MiB or less, and those get
  no degraded finding while the history is short either. A scan pglens
  recorded inside the window keeps the index in use, however short the
  history. On PostgreSQL 16 and later, PostgreSQL's own statistics shorten or
  settle the wait: an index PostgreSQL saw scanned inside the window is not a
  candidate, and an index never scanned since a statistics reset older than
  the window (or at an unknown time), or last scanned before the window with
  no scan pglens recorded inside it, is a candidate at once, without waiting
  for pglens's history. An index created while pglens was already watching
  (first sampled at least an hour after monitoring began and inside the kept
  history) is the exception: PostgreSQL's statistics then cover only its own
  short life, so it waits for pglens's history of it to span the window.
  The finding's evidence carries `observed_source`
  (`pglens` or `postgres_stats`), `observed_for_seconds` (the longer of
  pglens's history and PostgreSQL's statistics, counted from the last scan
  when PostgreSQL recorded one) and `window_seconds`; a candidate never
  scanned since the reset also carries `window: "since statistics reset"` and
  `stats_reset`, one last scanned before the window carries `last_scan`.
  `peak_scan_rate` is the peak within the window, `history_days` the whole
  stored history. PostgreSQL 15 and earlier have no `last_idx_scan`, so there
  only pglens's history counts (see `docs/LIMITS.md`). The Cleanup tab of Index analysis states what each
  verdict rests on, for example "PostgreSQL statistics cover 9 days; the
  window is 7 days". A primary judges its indexes with the scans its standbys
  report; while a standby reports none the finding is degraded. A primary that
  no standby streams from needs no such report.
- The bloat rules read the latest bloat row of each relation: an exact
  `pgstattuple` measurement from the last seven days wins over an estimate,
  and an estimate counts for 13 hours (the estimate runs every six hours).
  Of the indexes, only btree ones that are valid, not partial and without
  expressions are estimated, so `index.bloat_high` judges those alone.
- `config.drift` opens one finding per setting that differs between cluster
  members. The agent reports a fixed list of settings and every other setting
  that is not at its built-in default, so a member that does not report a
  setting another member changed counts with that default (same major version,
  and an agent with at least the same permission tier). The rule ignores the
  settings expected to differ: where an instance lives (`data_directory`,
  `config_file`, `hba_file`, `ident_file`, `external_pid_file`, `port`,
  `listen_addresses`, `cluster_name`), how a standby follows and recovers
  (`hot_standby`, `primary_conninfo`, `primary_slot_name`,
  `synchronous_standby_names`, `restore_command`, `archive_cleanup_command`,
  `recovery_end_command`, `recovery_min_apply_delay`, `recovery_target*`), and
  internal settings — the same list the settings-drift view hides.
- The archive and backup rules are cluster-wide. A standby archives only with
  `archive_mode=always`; a standby whose cluster archives is covered; and a
  cluster-wide finding is raised once, on the primary when the primary is
  monitored. A base backup is seen while it runs, in
  `pg_stat_progress_basebackup` on any member of the cluster, by the archiver
  check (every minute): a backup shorter than that can go unseen, and backups
  taken outside the replication protocol (file-level tools, storage
  snapshots) are never seen. Until a base backup has been seen,
  `backup.no_basebackup_seen` and `backup.no_strategy` stay degraded for the
  first `window.backup_history` of monitoring (seven days by default). The
  recency of a backup that has been seen is fixed, whatever the window:
  `backup.no_basebackup_seen` counts a base backup as recent for seven days,
  and `backup.no_strategy` accepts one seen in the last 30 days as a backup
  strategy.

### Advisor rule catalogue

| Rule ID | Severity | Meaning |
|---|---|---|
| `query.slow_mean` | warning | A frequently executed query has a high mean execution time. |
| `query.total_time_share` | warning | One query consumes more than 30% of execution time, and at least 45 s of the 15-minute window. |
| `query.regression` | critical | A query is materially slower than its seven-day baseline. |
| `query.temp_bytes_high` | warning | A query writes unusually large temporary volumes per call. |
| `query.cache_miss_high` | info | A high-volume query has an excessive shared-buffer read ratio. |
| `index.unused` | warning | A large index, neither primary key nor unique, has no recorded scan within its observation window (`window.unused_index`, seven days by default). |
| `index.duplicate` | warning | Multiple valid indexes share the same definition on one table. |
| `index.redundant_prefix` | info | A shorter non-unique btree index is a prefix of another valid one that also holds its `INCLUDE` columns. |
| `index.invalid` | critical | An invalid index is still present and maintained on writes. |
| `index.bloat_high` | warning | An index exceeds the configured bloat ratio and size thresholds (no index bloat source exists yet; see above). |
| `index.divergence` | warning | An index definition is absent from a sibling cluster member that lists every index of that database, or differs there. |
| `table.dead_tuples_high` | warning | Dead tuples exceed the ratio and count thresholds. |
| `table.never_autovacuumed` | warning | A large table has no recorded vacuum or autovacuum. |
| `table.autoanalyze_stale` | info | Table modifications since the last analyze exceed 20% of the rows and the autovacuum trigger `autovacuum_analyze_threshold` + `autovacuum_analyze_scale_factor` × rows (50 + 10% by default; per-table storage parameters are not read). |
| `table.wraparound_risk` | critical | A relation's frozen transaction ID age is dangerously high. |
| `table.bloat_high` | warning | A table exceeds the configured bloat ratio and size thresholds. |
| `bloat.estimate_blind` | info | Tables whose column statistics the monitoring role cannot read, so no bloat is estimated for them. |
| `table.seq_scan_heavy` | info | A large table is dominated by sequential scans and may need review. |
| `vacuum.starvation` | critical | More than ten tables are past the autovacuum trigger (`autovacuum_vacuum_threshold` + `autovacuum_vacuum_scale_factor` × rows; per-table storage parameters are not read) and past 20% dead rows while all autovacuum workers are busy. |
| `vacuum.disabled` | critical | Autovacuum is disabled. |
| `config.work_mem_oversized` | warning | The work_mem and connection budget can exceed usable memory. |
| `config.work_mem_low` | info | work_mem is low while queries are writing temporary data. |
| `config.shared_buffers_low` | warning | shared_buffers is below the recommended share of usable memory. |
| `config.shared_buffers_high` | warning | shared_buffers consumes an excessive share of usable memory. |
| `config.effective_cache_size_mismatch` | info | effective_cache_size is far outside the usable-memory range. |
| `config.maintenance_work_mem_low` | info | maintenance_work_mem is low for a large host. |
| `config.max_connections_high` | warning | Many configured connections appear unnecessary without a pooler. |
| `config.track_io_timing_off` | info | I/O timing collection is disabled. |
| `config.checkpoints_too_frequent` | warning | Requested checkpoints are occurring too frequently. |
| `config.wal_keep_size_low` | warning | Replication lag exceeds wal_keep_size without slot protection. |
| `config.fsync_off` | critical | fsync is disabled and committed data may be lost after a power failure. |
| `config.full_page_writes_off` | critical | Full-page writes are disabled, reducing crash-recovery protection. |
| `config.drift` | warning | A shared configuration setting differs between cluster members. |
| `conn.saturation` | warning | Connection usage is above the saturation threshold. |
| `conn.idle_share_high` | info | More than 70% of connections are idle. |
| `txn.long_running` | warning | A transaction has been open for more than 15 minutes. |
| `txn.idle_in_transaction` | warning | A session has been idle in transaction for more than 5 minutes. |
| `txn.prepared_orphan` | critical | A prepared transaction older than one hour can hold back vacuum. |
| `txn.wraparound_risk` | critical | A database's frozen transaction ID age is above one billion. |
| `txn.multixact_wraparound_risk` | critical | A database's oldest multixact ID age is above one billion. |
| `txn.high_rollback_ratio` | info | More than 10% of a database's transactions roll back. |
| `lock.long_wait` | warning | A session has waited for a lock longer than the limit; the finding names the root of its blocking chain. |
| `archive.disabled` | info | WAL archiving is disabled. |
| `archive.failing` | critical | Archive failures dominate the observed archive attempts. |
| `archive.stalled` | critical | The last successful archive is older than the allowed interval. |
| `backup.no_basebackup_seen` | warning | The cluster archives WAL, but no base backup has been seen running in the last seven days. |
| `backup.no_strategy` | critical | Neither archiving nor a visible base-backup strategy is configured: no member archives WAL and no base backup has been seen in the last 30 days. |
| `security.monitoring_role_can_write` | critical | The role pglens connects as could write if a session of it left read-only mode: an attribute, a membership or owned objects (the `monitoring_role` check). |
| `sequence.exhaustion_risk` | critical | A sequence has used 90% of its range, counted up to the nearer of its own bound and its column's integer type; a warning from 75%. A cycling sequence whose own bound applies is left out (the `sequences` check). |
| `partition.future_missing` | critical | The partitions of a table range-partitioned on a date or timestamp column ended, and it has no default partition, so inserts of rows since then fail; a warning when they end within seven days, or ended into a default partition. Left out 30 days after they ended (the `partitions` check). |
| `function.secdef_no_search_path` | critical | A SECURITY DEFINER function or procedure does not pin `search_path`, so it finds the objects its body names through the caller's: critical when a superuser owns it and PUBLIC may execute it, a warning otherwise (the `function_security` check). |
| `trigger.constraint_disabled` | critical | The internal triggers that enforce a foreign key (or another constraint) are disabled, so rows that violate it can be written (the `trigger_inventory` check). |
| `index.fk_unindexed` | warning | No index leads with a foreign key's columns, so deleting or re-keying a referenced row scans the referencing table; information below 10 MiB (the `fk_indexes` check). |
| `postgis.upgrade_available` | warning | The installed PostGIS packages carry a newer version of postgis or one of its companion extensions than the database runs; `SELECT postgis_extensions_upgrade();` updates them together (the `extensions` check). |
| `postgis.spatial_unindexed` | warning | No valid, non-partial GiST, SP-GiST or BRIN index leads with a geometry or geography column, so spatial predicates scan the table; information below 10,000 estimated rows (the `postgis_columns` check). |
| `postgis.srid_unknown` | warning | A spatial column is constrained to an SRID that `spatial_ref_sys` does not define (or to SRID 0), so transforms and geography casts on it fail. |
| `sequence.column_narrower` | warning | An integer column is fed by a sequence whose range is wider than the column's type, so inserts fail when the sequence passes the column's bound; found from the types alone, without reading the sequence. |
| `partition.default_has_rows` | warning | A partitioned table's default partition holds rows, so creating a partition for their range fails until they are moved, and attaching any partition scans the default one. |
| `partition.index_invalid` | warning | A partitioned index is not valid because a partition lacks it (`CREATE INDEX ... ON ONLY` never followed by `ALTER INDEX ... ATTACH PARTITION`); a unique one does not enforce uniqueness on those partitions. |
| `subscription.disabled` | warning | A subscription is disabled: it applies nothing, and its slot on the publisher keeps the WAL of the changes it has not confirmed (the `logical_replication` check). |
| `subscription.not_receiving` | warning | An enabled subscription has no apply worker running, or its worker has heard nothing from the publisher for five minutes, although the publisher sends keepalives. |
| `subscription.errors` | warning | A subscription's apply or synchronization workers failed since the previous scrape. |
| `standby.recovery_conflicts` | warning | WAL replay cancelled standby queries of a database since the previous scrape; the finding names each conflict reason (snapshot, lock, buffer pin, deadlock, tablespace, logical slot) and what avoids it (the `recovery` check). |
| `standby.replay_paused` | warning | WAL replay is paused on a standby (`pg_wal_replay_pause()`, or a recovery target with `recovery_target_action = 'pause'`), so it serves ever older data. |
| `wal.directory_large` | warning | `pg_wal` holds more than twice `max_wal_size` plus `wal_keep_size`: a slot, a failing `archive_command` or a standby keeps WAL the checkpoints would remove (the `wal_directory` check). |
| `trigger.user_disabled` | warning | A user trigger is disabled: writes to its table no longer run it. |
| `extension.upgrade_available` | info | The installed packages carry a newer default version of an extension than the database runs (`ALTER EXTENSION ... UPDATE`); PostGIS extensions are left to `postgis.upgrade_available`. |
| `sequence.value_hidden` | info | The monitoring role cannot read the values of a database's sequences (no SELECT on them), so their exhaustion is not monitored; one finding per database. |
| `partition.parent_not_analyzed` | info | A partitioned table with 10,000 or more estimated rows has never been analyzed; autovacuum never analyzes a partitioned table, so the planner has no statistics for the whole tree. |
| `function.untracked` | info | `track_functions` is `none` for a database's sessions and no function has statistics, although the database defines functions in a procedural language; one finding per database (the `function_stats` check). |
| `logical_slot.spill_high` | info | Decoding for a logical slot spills 1 MiB/s or more to disk, because transactions outgrow `logical_decoding_work_mem`. |
| `postgis.srid_mixed` | info | The constrained geometry columns of one database use more than one non-zero SRID, so joins between them need `ST_Transform`. |
| `security.monitoring_role_read_only_off` | warning | The role pglens connects as does not default to read-only transactions in the database it connects to. |

## Running the agent

The agent collects from each configured target, buffers samples to disk, and pushes to the server every 15 seconds (default). It stores its identity on disk and must run with a persistent `/var/lib/pglens` directory — without it, each container restart creates a new instance ID and duplicates the instance.

### Container (Docker)

```sh
docker run -d --name pglens-agent \
  -v agent-data:/var/lib/pglens \
  -v "$PWD/deploy/agent.example.yaml":/etc/pglens/agent.yaml:ro \
  -v /proc:/host/proc:ro -v /sys:/host/sys:ro \
  -e PGLENS_SERVER_URL=http://pglens-server:8080 \
  -e PGLENS_BOOTSTRAP_TOKEN=dev-token \
  ghcr.io/manprint/pglens-agent:dev run --config /etc/pglens/agent.yaml
```

**Persistent volume explanation:** The `-v agent-data:/var/lib/pglens` flag mounts a named volume at `/var/lib/pglens`. This directory holds `identity.json`, which contains the agent's instance UUID. **Without this persistent mount:**
- The agent generates a new UUID on every container start
- Each restart is reported as a different instance, leading to `duplicate_instance_suspected` events
- Instance and replication data appear fragmented across multiple "instances" with the same `addr:port`

**Always mount the volume** in production. Even in development, use a named volume rather than `--rm` to preserve identity across restarts.

### Docker Compose

Compose fragment for use in `docker-compose.yml`:

```yaml
services:
  # ... pglens-server, timescaledb, ...

  pglens-agent:
    image: ghcr.io/manprint/pglens-agent:dev
    depends_on: [pglens-server]
    volumes:
      - agent-data:/var/lib/pglens      # REQUIRED: persistent volume for identity.json
      - ./deploy/agent.example.yaml:/etc/pglens/agent.yaml:ro
      - /proc:/host/proc:ro              # read-only host introspection
      - /sys:/host/sys:ro                # read-only host introspection
    environment:
      PGLENS_SERVER_URL: http://pglens-server:8080
      PGLENS_BOOTSTRAP_TOKEN: dev-token
      PGLENS_CONFIG: /etc/pglens/agent.yaml
      HOST_PROC: /host/proc
      HOST_SYS: /host/sys
    healthcheck:
      test: ["CMD", "/usr/local/bin/pglens-agent", "--healthcheck"]
      interval: 5s
      timeout: 5s
      retries: 20

volumes:
  agent-data:                           # named volume persists across restarts
```

The proc/sys mounts are read-only; they are preferred to running the agent
container with `--privileged`.

### Binary with systemd

Install and run as a system service on Linux:

```sh
# Install the binary
sudo cp ./bin/pglens-agent /usr/local/bin/pglens-agent

# Create the config
sudo vi /etc/pglens/agent.yaml

# Install the systemd unit
sudo cp deploy/systemd/pglens-agent.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable pglens-agent
sudo systemctl start pglens-agent
```

The systemd unit (`deploy/systemd/pglens-agent.service`) provides:
- `StateDirectory=pglens` — creates `/var/lib/pglens` with proper permissions for the `pglens` user
- `DynamicUser=yes` — runs as a non-root dynamically allocated user (no manual account creation needed)
- `ProtectSystem=strict` — filesystem read-only outside `/var/lib/pglens` and `/var/tmp`
- `NoNewPrivileges=yes` — prevents privilege escalation
- `Restart=on-failure` — automatic restart if the service crashes

Check status:
```sh
sudo systemctl status pglens-agent
sudo journalctl -u pglens-agent -n 50  # last 50 lines of logs
```

### Agent configuration

The instance `settings` check records curated or operator-changed PostgreSQL
GUCs and exposes normalized byte/time gauges for advisory rules. For safety,
`archive_command` facts retain only the first command token; any remaining
arguments are emitted as `[redacted]` because they may contain credentials.
So is the value of a custom setting (`app.api_key`) whose name or value has a
sign of a credential, unless it is a number or a switch.

Collected checks include `locks` (10s, instance scope, Tier 0), which reports
sampled blocking trees and bounded wait-event gauges. The `activity` check also
reports connection use, per-database counts, state age, prepared transactions,
and frozen-XID age, and counts connections per application, per user, per client
address and per origin (`pglens` or `application`; the sessions pglens opens
itself are told from the application's), as the metrics `pg_connections_by_application`,
`pg_connections_by_user`, `pg_connections_by_client` and `pg_connections_by_origin`. `checks.activity.by_application` is
`true` by default; set it to `false` to turn the per-application counts off.
The agent sends no zero rows, so the console's breakdowns (per state, database
and application) count only the newest scrape of each metric: an application
whose sessions all closed leaves the list at the next sample (pglens's own
sessions keep every breakdown populated).
The session list of the `locks` check carries no statement text unless
`checks.locks.session_query_text` is `true` (default `false`); a text that may
hold a credential is withheld even then.

Maintenance checks include `table_stats` and `index_stats` (5m, database scope,
Tier 0), `vacuum_progress` (30s, instance scope, Tier 0), and `bloat_estimate`
(6h, database scope, Tier 0). Relation reporting is bounded per database by
each check's `top_n` budget (default 50 for tables, indexes and bloat
estimates); the API and the interface flag a truncated result.

The bloat estimate is a statistical estimate of table heaps and of btree
indexes, computed from `pg_stats`. PostgreSQL shows a column in `pg_stats` only
to a role that may `SELECT` it, so a table with any column the monitoring role
cannot read is not estimated at all: at T0 (`pg_monitor` alone) that is usually every table,
and useful estimates need T1's `pg_read_all_data`. Relations under 1 MiB and
never-analysed tables are not estimated either.

Durability checks are `settings` (1h, instance/Tier 0), `wal` (15s,
instance/Tier 0), `checkpointer` (30s, instance/Tier 0), `io` (30s,
instance/Tier 0, PostgreSQL 16+), and `archiver` (60s, instance/Tier 0).

Every check runs once soon after the agent starts, then on its interval. The
first run waits a random delay below the check's first-run bound: its
interval, capped at 30 seconds for an interval of up to 1 minute, 2 minutes
for one of up to 15 minutes, and 10 minutes for anything longer. An hourly
check therefore reports within 10 minutes of a start rather than an hour
later, and the random spread keeps the checks from all running at once. The
server uses the same bound for `expected_by` in the
[coverage endpoint](#get-apiv1instancesidcoverage), which the console shows as
its data collection banner.

Annotated `deploy/agent.example.yaml`:

```yaml
# Server connection (required)
server:
  url: http://pglens-server:8080     # string: HTTP URL to pglens server (required)
  token: dev-token                   # string: bootstrap token (use token_file instead for a file secret)
  token_file: /run/secrets/pglens    # string: path to file containing token; used when token is empty
  
# Identity persistence (required)
identity_path: /var/lib/pglens/identity.json  # string: path to identity file (must be on persistent mount)

# Host metrics (optional; enabled by default)
host:
  enabled: true
  interval: 30s
  proc_path: /proc                 # defaults to $HOST_PROC, then /proc
  sys_path: /sys                    # defaults to $HOST_SYS, then /sys
  processes:                        # per-process metrics of PostgreSQL (needs host.enabled)
    enabled: true                   # default true
    top_n: 20                       # 1-100: busiest processes by CPU and by memory, plus the postmaster

# Push scheduling (optional)
push_interval: 15s                   # duration: time between envelope deliveries (default 15s)

# On-demand operations (optional; disabled when false)
commands:
  enabled: true

# Disk buffer configuration (required)
buffer:
  path: /var/lib/pglens/buffer       # string: directory for buffer segments (required)
  max_size: 512MiB                   # size: maximum buffer size before deleting oldest segments (default 512MiB)
  max_age: 6h                        # duration: maximum segment age before deletion (default 6h)

# Monitoring targets (required, at least one)
targets:
  - name: pg-app                     # string: identifier for this target (required)
    dsn: postgres://pglens@pg-app:5432/postgres?sslmode=require
                                     # string: PostgreSQL connection DSN (required; password never logged)
    host_local: true                 # optional; otherwise inferred from localhost/loopback or Unix socket DSNs
    cluster_name: pg-prod-eu         # string: fallback cluster identity if pg_control_system() unavailable (default: the target name)
    allow_explain_analyze: false     # permit EXPLAIN ANALYZE for this target (default false)
    allow_signal: false              # permit cancel/terminate for this target (default false)
    databases:
      include: ["app_.*"]            # string array: regex patterns to include (default empty = all)
      exclude: ["^template\\d$", "^rdsadmin$", "^azure_.*$"]
                                     # string array: regex patterns to exclude (default excludes templates and managed dbs;
                                     # setting it replaces that default list)
      max: 10                        # integer: max databases per instance to monitor, busiest first (default 10; 0 keeps the default)
                                     # the choice is re-read every 30 s: a database created later is reported with
                                     # skip_reason=discovered_after_start until a free slot takes it, or db_budget
                                     # when every slot is held

# Per-check configuration overrides (optional)
# Every check runs once within its first-run bound after the agent starts (its
# interval, capped at 30 s, 2 min or 10 min; see below) and then on its interval.
checks:
  instance_info:    { interval: 60s }        # General instance metadata (mandatory)
  activity:        { interval: 10s, by_application: true }  # Session activity; by_application defaults to true, false turns the per-application counts off
  locks:           { interval: 10s, session_query_text: false } # Blocking tree (instance scope, T0); session_query_text defaults to false
  monitoring_role: { interval: 10m }        # What would let the monitoring role write (security.* rules)
  trigger_inventory: { interval: 5m }       # Triggers of each database and which are disabled (trigger.* rules)
  fk_indexes:      { interval: 15m }        # Foreign keys no index serves (index.fk_unindexed)
  table_columns:   { interval: 1h }         # Columns of each table, to size and rank index suggestions
  extensions:      { interval: 1h }         # Installed extensions and available updates (extension.*, postgis.upgrade_available)
  postgis_columns: { interval: 1h }         # PostGIS columns, SRIDs and spatial indexes (postgis.*)
  sequences:       { interval: 10m }        # How much of its range each sequence used (sequence.*)
  partitions:      { interval: 10m }        # Partition trees, default partitions and how far they reach (partition.*)
  function_stats:  { interval: 5m, top_n: 50 } # Calls and time of the busiest tracked functions (function.untracked)
  function_security: { interval: 15m }      # SECURITY DEFINER functions and their search_path (function.secdef_no_search_path)
  table_stats:     { interval: 5m, top_n: 50 }
  index_stats:     { interval: 5m, top_n: 50 }
  vacuum_progress: { interval: 30s }
  bloat_estimate:  { interval: 6h, top_n: 50 }
  settings:         { interval: 1h }
  wal:              { interval: 15s }
  checkpointer:     { interval: 30s }
  io:               { interval: 30s }        # PostgreSQL 16+
  archiver:         { interval: 60s }
  database_stats:  { interval: 30s }        # Per-database transaction, cache and temporary-file counters
  stat_statements: { interval: 60s, top_n: 50 }  # Top N queries (requires pg_stat_statements)
  ash:             { interval: 1s, dimensions: [usename, client_addr, application_name, service, endpoint] } # Activity sampling (ASH); a longer interval for sensitive instances; dimensions defaults to all five, [] turns them off
  watch:           { enabled: true }        # Captured incidents (locks, deadlocks, long queries and transactions); runs with ash
  replication_streaming:   { interval: 10s }  # Replication lag from primary
  replication_receiver:    { interval: 10s }  # Replication status on standby
  replication_slots:       { interval: 15s }  # Replication slot status
  logical_replication:     { interval: 1m }   # Subscriptions and logical decoding (subscription.*, logical_slot.*)
  wal_directory:           { interval: 1m }   # Size of pg_wal (wal.directory_large)
  database_size:           { interval: 15m }  # Size of each database
  slru:                    { interval: 1m }   # SLRU cache counters
  recovery:                { interval: 30s }  # Standby conflicts, replay pause, WAL prefetch (standby.*)
  logs:                    { enabled: false, interval: 15s, source: file, statement_text: false, plan_parameters: false, max_bytes_per_interval: 1048576 } # PostgreSQL log reader, off by default; see PostgreSQL logs
```

**Configuration rules:**
- Unknown keys are rejected (strict YAML validation) — a typo would silently leave an instance unwatched; the parser catches this
- An entry under `checks` that changes nothing — a name no check has, or a key its check does not read, such as `top_n` on `wal` — is not an error: the agent starts and logs one `agent config:` line for each
- `server.url` and either `server.token` or `server.token_file` are required
- `identity_path` must be on a persistent mount (not container root); use `pglens-agent check` to verify
- `targets` must be non-empty; each target requires `name` and `dsn`
- Duration format: `10s`, `1m`, `1h` (Go time.ParseDuration syntax)
- Size format: `512MiB`, `1GiB`, `512MB` or `512B` (binary/decimal units are parsed by the agent)

Relation endpoints are available at `/api/v1/instances/{id}/tables`,
`/indexes`, and `/bloat`; each response includes `truncated` when the relation
budget limits the result. For example: `curl -s -b cookies.txt localhost:8080/api/v1/instances/11111111-1111-1111-1111-111111111111/tables | jq .`.
Tables and indexes return the newest reading of each relation reported in the
last 15 minutes, with `seq_scan_rate` and `idx_scan_rate` in scans per second
and, for tables, the `last_vacuum_at`, `last_autovacuum_at`,
`last_analyze_at` and `last_autoanalyze_at` timestamps (absent when the table
was never processed that way). Bloat returns estimates from the last 13 hours
and `pgstattuple` measurements from the last 7 days.

Time series of the tracked statements, tables and indexes are available at
`/api/v1/instances/{id}/workload/series?source=statements|tables|indexes&series=<csv>`
(at most 8 names from the source's whitelist, for example `calls,exec_time`
for statements, `seq_scans,dead_tuples` for tables, `idx_scans,index_bytes`
for indexes), with optional `database`, `from`, `to` and `step`. Each series
is summed over the tracked rows of one scrape per database, averaged over the
scrapes in a bucket, then added across databases; empty buckets are `null`.
The step is raised to at least twice the source's sampling interval (120 s
for statements, 600 s for tables and indexes) and to at most 1000 buckets, and
the response states the effective `step_seconds` and each series' `kind`
(`rate` or `gauge`). For example: `curl -s -b cookies.txt 'http://localhost:8080/api/v1/instances/<instance-id>/workload/series?source=statements&series=calls,exec_time' | jq .`.

Index suggestions are available at
`/api/v1/instances/{id}/index-suggestions?window=24h&limit=20&database=<name>`
(window from 1h to 7d, limit 1 to 100). pglens parses the normalised text of
the tracked statements (at most 5000, heaviest first), and for each key that no
existing btree index already leads with (a unique btree index on the
key's equality columns counts as covering) reports its `weight_pct` (share of the
database's statement time involving it, an upper bound of the saving), an
estimated size, the write rates of the table, a `verdict` (`strong`,
`moderate`, `write_heavy`: ratio 10 or more, 1 or more, below 1; a table
that takes no index writes is at least `moderate`), a `confidence` and a
`CREATE INDEX CONCURRENTLY` text to review. Everything is an estimate and pglens never runs the statement;
`coverage` states how many statements were analysed and why the rest were
skipped.

Host metrics for a local target are available at:

```sh
curl -s -b cookies.txt http://localhost:8080/api/v1/instances/<instance-id>/host | jq .
```

The local response includes `available: true`, `source` (`host`, `cgroup_v1`,
or `cgroup_v2`) and only fields that were measurable. A remote target returns
`{"instance_id":"…","available":false,"reason":"target is not local to any agent"}`;
it never returns zeros for unavailable host metrics.

Filesystem total and free space (`host_disk_*`) are measured on the target's
data directory: the agent reads `SHOW data_directory` (Tier 0 is enough) and
measures that path once per distinct directory. The path must be visible in
the agent's container at the same location, so mount the PostgreSQL data
volume read-only there (for example `odoo-db-data:/var/lib/postgresql:ro`).
The path has to be that mount: an empty directory of the same name inside the
agent image is measured too, and reports the container's own filesystem.
When the path is not visible, or the role may not read the setting, the disk
fields are left out, CPU, load and memory are still reported, and the agent
logs one warning per target and reason:
`host disk metrics unavailable for target <name>: <reason> (mount the data directory read-only at the same path in the agent container)`.

Settings and cluster drift are available with:

```sh
curl -s -b cookies.txt 'localhost:8080/api/v1/instances/<instance-id>/settings' | jq .
curl -s -b cookies.txt 'localhost:8080/api/v1/instances/<instance-id>/settings?changed_since=2026-08-28T00:00:00Z' | jq .
curl -s -b cookies.txt 'localhost:8080/api/v1/clusters/<cluster-id>/settings-drift' | jq .
```

The settings response contains `name`, `value`, source, context, pending-restart
and observation timestamps. Drift returns only differing settings with their
instance IDs, roles and values. A value whose source is the client, the session
or a setting of the monitoring role itself describes the agent's connection
(its `statement_timeout`, `search_path`, read-only default), not the instance,
so it is not reported; what the instance uses for other roles cannot be read
from that connection.

**Environment overrides** (take precedence over the config file's own value):
- `PGLENS_SERVER_URL=http://...` — overrides `server.url`
- `PGLENS_BOOTSTRAP_TOKEN=...` — overrides `server.token`
- `PGLENS_BOOTSTRAP_TOKEN_FILE=/path/to/token` — overrides `server.token_file`
- `PGLENS_IDENTITY_PATH=/path/to/identity.json` — overrides `identity_path`
- `PGLENS_CONFIG=/path/to/agent.yaml` — path to the config file itself (default `/etc/pglens/agent.yaml`); the `--config` flag on `pglens-agent run` takes precedence over this
- `HOST_PROC=/host/proc` and `HOST_SYS=/host/sys` — override the host collector's proc/sys roots (use with read-only container mounts)
- `PGLENS_HEALTHZ_LISTEN=:9187` — bind address for the agent's own `/healthz` endpoint (default `:9187`); change this if running more than one agent on the same host

**Security notes:**
- The DSN password is never logged at any level
- Unknown keys in YAML cause a validation error, not a silent skip
- The `identity_path` must be on a persistent volume; without it, each container restart creates a new instance ID

### `pglens-agent check`

Diagnostic command to verify database connectivity and readiness for collection. Run this first when debugging why data is not appearing. Exit code 0 when every mandatory check is enabled, the server version is supported and the monitoring role cannot write, 1 otherwise (usable in provisioning scripts).

```sh
./bin/pglens-agent check --dsn postgres://pglens:password@host:5432/postgres
```

Sample output from a PostgreSQL 18 primary, as a role with `pg_monitor` and
the `pg_control_system()` grant:

```
pglens agent check
  server version   : 18.2  (server_version_num 180002) — supported
  role             : primary
  system_identifier: 7688462038932361259
  permission tier  : T0 (pg_monitor)
  monitoring role  : pglens — read-only
  extensions       : pg_stat_statements=no
  databases        : 1 found, 1 monitored, default selection

checks
  activity           enabled
  archiver           enabled
  ash                enabled
  bloat_estimate     enabled
  checkpointer       enabled
  database_size      enabled
  database_stats     enabled
  extensions         enabled
  fk_indexes         enabled
  table_columns      enabled
  function_security  enabled
  function_stats     enabled
  index_stats        enabled
  instance_info      enabled
  io                 enabled
  locks              enabled
  logical_replication enabled
  monitoring_role    enabled
  partitions         enabled
  postgis_columns    enabled
  recovery           enabled
  replication_receiver disabled  — role primary not allowed
  replication_slots  enabled
  replication_streaming enabled
  sequences          enabled
  settings           enabled
  slru               enabled
  stat_statements    disabled  — missing extension pg_stat_statements
  table_stats        enabled
  trigger_inventory  enabled
  vacuum_progress    enabled
  wal                enabled
  wal_directory      enabled

warnings
  - identity path /var/lib/pglens/identity.json is not on a persistent mount:
        instance ids will change on restart and instances will be duplicated
```

**How to read the output:**

- **server version** — PostgreSQL version; `— NOT SUPPORTED` means it is outside 13–19
- **role** — `primary`, `standby`, or `read-only replica`; determines which replication checks run
- **system_identifier** — stable cluster identity; if it says `N/A (requires pg_control_system privilege)`, the agent's read of `pg_control_system()` failed, which in practice means `EXECUTE` on it has been revoked from `PUBLIC` for this role; the grant from `monitoring_user.sql` fixes it
- **permission tier**:
  - `T0 (pg_monitor)` — minimum, enables all core monitoring
  - `T1 (pg_monitor + pg_read_all_data)` — enables plan-only `EXPLAIN` and on-demand `pgstattuple` measurement, and lets the bloat estimate see tables whose columns `pg_monitor` alone cannot read; with `allow_explain_analyze`, the agent also accepts `EXPLAIN ANALYZE` (the interface asks for T2)
  - `T2 (pg_monitor + pg_read_all_data + pg_signal_backend)` — enables query cancellation and termination, with `allow_signal`
  - The tier counts direct grants of these roles to the monitoring role only; a grant through an intermediate role is not seen
- **monitoring role** — `read-only`, or `COULD WRITE:` followed by what would let the role change data if a session of it left read-only mode: an attribute (`SUPERUSER`, `CREATEDB`, `CREATEROLE`, `REPLICATION`, `BYPASSRLS`), a membership, direct or through another role, in any role but the read-only predefined ones, or objects it owns in any database. pglens never leaves read-only mode, but anyone holding its credentials could. `deploy/sql/monitoring_user.sql` lists the statement that removes each problem. A warning also names a role whose `default_transaction_read_only` is not `on` in this database
- **extensions** — `pg_stat_statements=yes` is required for the `stat_statements` check. When the DSN's database has no view, the check looks in the monitored databases, as the agent does, and names the one it found (`pg_stat_statements=yes (in database app)`); databases without the view are read through it. `pgstattuple` is checked when a measurement runs, in the database that holds the table
- **databases** — connectable databases found, how many the agent monitors, and how many are excluded or skipped (`db_budget`). The check does not read the agent configuration, so it applies the default selection: the default excludes (`template0`–`template9`, `rdsadmin`, `azure_*`) and the ten busiest databases by commit count

**Mandatory checks** (must be enabled for exit code 0):
- `instance_info` — general metadata
- `activity` — session activity
- `database_stats` — per-database counters

**Exit codes:**
- `0` — all mandatory checks enabled and the monitoring role read-only; safe to deploy this target
- `1` — one or more mandatory checks disabled, or the monitoring role could write; fix the permission tier, the role or the configuration before deploying

**Warnings:**
- The persistent-mount warning indicates that `/var/lib/pglens` is not on a persistent volume. This is the #1 container misconfiguration and causes instance duplication on restart. Always mount the identity directory on a persistent volume (e.g., `docker run -v agent-data:/var/lib/pglens ...` or in compose: `volumes: ["agent-data:/var/lib/pglens"]`).

## HTTP API

Every `/api/v1` endpoint except `POST /api/v1/session` requires a session
cookie or an agent bearer token; `/healthz`, `/readyz` and `/metrics` are the
unauthenticated operational endpoints.

Authenticate once before running the protected examples below; the cookie jar
authenticates every subsequent request:

```sh
# sign in once; the cookie jar authenticates the examples below
curl -s -c cookies.txt -X POST localhost:8080/api/v1/session \
  -H 'Content-Type: application/json' -d '{"password":"'"$PGLENS_UI_PASSWORD"'"}'
```

For scripts, `-H "Authorization: Bearer $PGLENS_BOOTSTRAP_TOKEN"` is the
equivalent credential and can replace `-b cookies.txt` on protected requests.

All responses carry `cluster_id` as a **decimal string** — `uint64` exceeds IEEE-754 exact integer range and would be rounded by `jq` or any JS consumer. Missing intervals are `null`, never `0` or interpolated.

### `GET /api/v1/clusters`

```sh
curl -s -b cookies.txt localhost:8080/api/v1/clusters | jq '.[0]'
```

```json
{
  "cluster_id": "7381927364512345678",
  "name": "pg-prod-eu",
  "id_source": "system_identifier",
  "primary": "11111111-1111-1111-1111-111111111111",
  "instance_count": 2,
  "health": "ok",
  "standby_count": 1,
  "sync_standby_count": 0,
  "max_replay_lag_seconds": 0.12,
  "topology": [
    {
      "from": "22222222-2222-2222-2222-222222222222",
      "to": "11111111-1111-1111-1111-111111111111",
      "type": "streaming",
      "sync_state": "async",
      "confidence": "high"
    }
  ],
  "instances": [
    {
      "instance_id": "11111111-1111-1111-1111-111111111111",
      "addr": "pg-primary",
      "port": 5432,
      "role": "primary",
      "pg_version": 170006,
      "perm_tier": "T0",
      "last_seen": "2026-08-27T02:00:00Z",
      "up": true
    },
    {
      "instance_id": "22222222-2222-2222-2222-222222222222",
      "addr": "pg-standby",
      "port": 5432,
      "role": "standby",
      "pg_version": 170006,
      "perm_tier": "T0",
      "last_seen": "2026-08-27T02:00:00Z",
      "up": true
    }
  ]
}
```

**Fields explained:**
- `health` is one of:
  - `ok` — primary exists, all instances up, and replay lag is within 30 seconds (`max_replay_lag_seconds <= 30`, or no lag reported)
  - `degraded` — primary exists but at least one instance is down OR a replica's replay lag is above 30 seconds (`max_replay_lag_seconds > 30`)
  - `critical` — no primary found in the cluster, **or more than one** (split-brain)
- `standby_count` — number of instances in standby role (omitted if zero)
- `sync_standby_count` — number of synchronous replicas per `sync_state` (omitted if zero)
- `max_replay_lag_seconds` — largest replay lag from all active standby replicas; omitted if no lag data or all are caught up
- `topology` — replication graph edges (omitted if empty); see below
- Low-confidence edges carry a `note`: `"The standby is not streaming from this upstream right now; check connectivity"` when its WAL receiver is not streaming, or `"The standby has not reported for more than 60 s; this is its last known upstream"` when the standby itself has gone silent

### `GET /api/v1/clusters/{id}/topology`

```sh
curl -s -b cookies.txt localhost:8080/api/v1/clusters/7381927364512345678/topology | jq .
```

```json
{
  "cluster_id": "7381927364512345678",
  "topology": [
    {
      "from": "22222222-2222-2222-2222-222222222222",
      "to": "11111111-1111-1111-1111-111111111111",
      "type": "streaming",
      "sync_state": "async",
      "confidence": "high"
    }
  ],
  "events": [
    {
      "event_id": 1,
      "ts": "2026-08-27T01:45:23Z",
      "type": "failover_detected",
      "cluster_id": "7381927364512345678",
      "instance_id": "22222222-2222-2222-2222-222222222222",
      "payload": {
        "old_primary": "11111111-1111-1111-1111-111111111111",
        "new_primary": "22222222-2222-2222-2222-222222222222"
      }
    }
  ]
}
```

**Topology edges:**
- `from`, `to` — instance IDs (UUIDs as strings); `from` is the standby that reported the edge, `to` its upstream (the primary, or the standby it cascades from). Only standbys report edges, from their WAL receiver; an upstream address that matches no instance of the cluster is dropped, except that a standby whose agent also monitors exactly one primary is linked to that primary
- `type` — replication type; currently always `streaming` for streaming replication
- `sync_state` — `sync` (synchronous replica) or `async` (asynchronous); null if not yet known
- `confidence` — `high` while the standby's WAL receiver is streaming or catching up and the standby has reported within the last 60 seconds (the `up` rule), `low` when it is not streaming or has gone silent, and the edge points at the last upstream it reported; low-confidence edges carry a `note` field saying which. A silent standby's edge is kept for up to 1 hour (then purged), so the topology still shows its last known upstream (drawn dashed); when the primary reports no sync state, a silent standby's edge no longer counts as a synchronous standby

**Events:**
- Listed here are `failover_detected` events only (see Events section for the complete event taxonomy)

### `GET /api/v1/clusters/{id}/replication`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/clusters/7381927364512345678/replication?from=2026-08-27T00:00:00Z&to=2026-08-27T01:00:00Z" | jq .
```

```json
{
  "cluster_id": "7381927364512345678",
  "step_seconds": 0,
  "edges": [
    {
      "from": "22222222-2222-2222-2222-222222222222",
      "to": "11111111-1111-1111-1111-111111111111",
      "standby_name": "pg-standby",
      "metric": "replay_lag_sec",
      "sync_state": "async",
      "series": [
        {"ts": "2026-08-27T00:00:00Z", "value": 0.0},
        {"ts": "2026-08-27T00:01:00Z", "value": null},
        {"ts": "2026-08-27T00:02:00Z", "value": 0.05}
      ]
    },
    {
      "from": "22222222-2222-2222-2222-222222222222",
      "to": "11111111-1111-1111-1111-111111111111",
      "standby_name": "pg-standby",
      "metric": "write_lag_sec",
      "sync_state": "async",
      "series": [
        {"ts": "2026-08-27T00:00:00Z", "value": 0.001},
        {"ts": "2026-08-27T00:01:00Z", "value": null},
        {"ts": "2026-08-27T00:02:00Z", "value": 0.002}
      ]
    }
  ]
}
```

**Time range query parameters:** `from` and `to` are required, in RFC3339 format (e.g., `2026-08-27T00:00:00Z`). Missing intervals are `null`, never `0` or interpolated. The response includes four series per edge: `write_lag_sec`, `flush_lag_sec`, `replay_lag_sec`, and `replay_lag_bytes` (WAL bytes not yet replayed, `pg_wal_lsn_diff` of the primary's current WAL position and the standby's `replay_lsn`; on a cascading standby, its last received position). `step_seconds` is 0 when every reading of the range is returned; a longer range is cut into at most 1000 steps, each holding the largest lag read in it, so a short spike is not lost.

Like a topology edge, a lag edge runs from the standby to its primary: `to`
is the primary's instance ID, and `from` is the standby's instance ID when it
resolves to a monitored instance, or otherwise the `application_name` the
primary reports it under (also returned as `standby_name`). A primary with
several standbys returns one edge per standby.

### `GET /api/v1/clusters/{id}/slots`

```sh
curl -s -b cookies.txt localhost:8080/api/v1/clusters/7381927364512345678/slots | jq .
```

Returns the latest reading of every replication slot reported by the
cluster's instances: `instance_id`, `slot_name`, `slot_type`, `active`,
`wal_status`, `retained_bytes`, `safe_wal_size_bytes` (`null` when
`max_slot_wal_keep_size` is unlimited, and for a slot whose WAL is already
`lost`), `last_active_at` and `ts`.

### `GET /api/v1/instances/{id}`

```sh
curl -s -b cookies.txt localhost:8080/api/v1/instances/11111111-1111-1111-1111-111111111111 | jq .
```

Returns the instance plus its databases with `monitored`, `skip_reason`, and `databases_not_monitored` count.

### `GET /api/v1/locks`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/locks?instance_id=11111111-1111-1111-1111-111111111111" | jq .
```

Returns the latest sampled blocking tree. An instance with no stored tree still
returns 200: `{"instance_id":"…","sampled_at":null,"stale":true,"nodes":[]}`.

Each entry of `sessions` carries `origin` (`application` or `pglens`, classified by
the server from `application_name` and the instance's monitoring role) and, when
known, `query_text` with `query_text_source` (`normalised`, resolved from the
session's `query_id`, or `raw` when the agent has `checks.locks.session_query_text`
on). `connections` summarises the same sessions by origin, application, user,
client, database and state; with `truncated: true` it adds `totals` from the latest
activity scrape.

### `GET /api/v1/instances/{id}/activity`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/instances/11111111-1111-1111-1111-111111111111/activity" | jq .
```

The response groups recent activity metrics, including database connection
counts and age gauges, for example `{"stale":false,"metrics":{"pg_connections_by_database":[{"value":3,"labels":{"datname":"app"}}]}}`.

### `GET /api/v1/instances/{id}/coverage`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/instances/11111111-1111-1111-1111-111111111111/coverage" | jq .
```

How complete the picture of an instance is since its agent last started. The
agent reports its start time and the interval of every check it schedules on
each push; every check is `reported` once a result of the current agent run is
stored, `failed` when its newest result carried an error (for a check that runs
in every database, its newest result in any one database), and `pending` until
then, with `expected_by` set to the agent start plus the check's first-run
bound (its interval, at most 30 seconds, 2 minutes or 10 minutes for intervals
up to 1 minute, 15 minutes and longer) plus 30 seconds. `expected_by` counts
from the start of the agent process, so a check scheduled later — after a
schedule reconcile, once an extension it needs is installed, or for a target
that was unreachable at start — can be `pending` with an `expected_by` already
past. An agent older than this endpoint reports neither: `agent_started_at`
and `expected_by` are `null` and the states come from the stored results alone.
The agent must not be newer than the server: a server that predates these
fields refuses its pushes. The console shows this endpoint as the data
collection banner of the instance dashboards (see [Instance](#instance)).

```json
{
  "instance_id": "11111111-1111-1111-1111-111111111111",
  "agent_started_at": "2026-10-30T02:00:00Z",
  "generated_at": "2026-10-30T02:03:00Z",
  "checks": [
    {"check": "activity", "interval_seconds": 15, "state": "reported", "first_result_at": "2026-10-30T02:00:12Z", "last_result_at": "2026-10-30T02:02:57Z", "expected_by": null},
    {"check": "settings", "interval_seconds": 3600, "state": "pending", "first_result_at": null, "last_result_at": null, "expected_by": "2026-10-30T02:10:30Z"}
  ],
  "reported": 1,
  "total": 2
}
```

### `GET /api/v1/instances/{id}/readiness`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/instances/11111111-1111-1111-1111-111111111111/readiness" | jq .
curl -s -b cookies.txt "localhost:8080/api/v1/readiness/summary" | jq .totals
```

Whether the instance is monitored in full. `level` is `full`, or `partial` when
at least one item is a warning; each item names what is lost (`impact`), the
evidence, and one or more fixes with the channel to make them through (the
console, `agent.yaml`, SQL, `postgresql.conf` or the host), a snippet to copy
and whether a restart is needed. Infos are features that are off, often by
design (cancel and terminate, for one), and never change the level. The report
is evaluated on read from the stored facts of the last 24 hours and cached for
30 seconds per instance; the summary lists every instance. Every rule and fix
is in [docs/MONITORING_READINESS.md](docs/MONITORING_READINESS.md).

The agent reports its own switches (`commands.enabled`, `allow_signal`,
`checks.activity.by_application` (default `true`), `checks.locks.session_query_text`
(default `false`), the log reader's state, whether it runs next to PostgreSQL
and can read its data directory) in an `agent_flags` fact at start, hourly and when the
data directory's readability changes. It holds no address, path or secret.

### `GET /api/v1/metrics/query`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/metrics/query?metric=pg_backends&instance_id=11111111-1111-1111-1111-111111111111&from=2026-08-27T00:00:00Z&to=2026-08-27T01:00:00Z&step=60s" | jq .
```

```json
{
  "series": [
    {"ts": "2026-08-27T00:00:00Z", "value": 12},
    {"ts": "2026-08-27T00:01:00Z", "value": null},
    {"ts": "2026-08-27T00:02:00Z", "value": 15}
  ]
}
```

A counter reset yields `null` for that bucket, never a negative or a spike above 10x the pre-reset rate. `step` producing >10000 points returns 422.

Counters (`*_total`, `pg_wal_lsn_bytes`) are stored and returned as per-second
rates, computed at ingest; multiply by the bucket width to get a count. With
`database`, only series labelled with that database are returned: per-database
metrics (transactions, blocks, temporary bytes, deadlocks) carry it, while
instance-wide metrics (connections, checkpoints, WAL) are stored without a
database, so query them without the parameter.

### `GET /api/v1/events`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/events?cluster_id=7381927364512345678&type=failover_detected&limit=10" | jq .
```

Newest first, `limit` capped at 1000. `cluster_id` and `instance_id` narrow the
list, and `type` takes one type or several separated by commas; the types are
listed under [Events](#events). Events are kept for 90 days.

### `GET /api/v1/statements`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/statements?instance_id=11111111-1111-1111-1111-111111111111&database=app&from=2026-08-27T00:00:00Z&to=2026-08-27T01:00:00Z&order_by=total_exec_time&limit=20" | jq .
```

Returns top queries joined to `query_texts`, with `truncated` and `comparable_scope: "cluster"` (`queryid` is comparable only within one cluster, not across clusters or major versions).

An optional `q` keeps the statements whose query text, `queryid` (as text) or
database contains the term, before they are ranked by `order_by` and cut to
`limit`. The match ignores case, the term is trimmed and must then be 2 to 200
characters (otherwise `400`), and `%`, `_` and `\` match themselves; the term
reaches the database only as a bound parameter. With `q` the response adds
`has_more`: `true` when more statements match in the window than `limit`
returned. It says nothing about what the agent collected; `truncated` does.
Without `q` the response is unchanged.

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/statements?instance_id=11111111-1111-1111-1111-111111111111&q=orders&limit=20" | jq '{has_more, n: (.statements | length)}'
```

`GET /api/v1/findings` takes the same `q`: it keeps the findings whose
`rule_id`, title, detail, remediation, object name, database, mute reason or
evidence (as its `jsonb` text) contains the term, within the state asked for
and before `limit`.

### `GET /api/v1/instances/{id}/search`

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/instances/11111111-1111-1111-1111-111111111111/search?q=orders" | jq .
```

Searches what pglens collected for one instance in a range, not only what a
page shows: statements with samples in the range (matched on their newest
query text, `queryid` and database, ranked by execution time), indexes on
their `index_def` facts (qualified name, table, definition), and tables and
columns on their `table_columns` facts (a table on its qualified name, a
column on `schema.table.column` or its type, so a table's name finds its
columns). `q` is required and follows the rules above. Optional parameters:
`kinds` (a comma-separated subset of `statements,indexes,tables,columns`, all
by default; an unknown kind is a `400`), `database`, `from` (default 24 hours
before `to`), `to` (default now) and `limit` (hits per kind, at most 50). The
response has one group per kind with `total` (every match), `truncated` (fewer
hits than `total`) and its `hits`; each hit carries a title, a subtitle, a
snippet of at most 160 characters split into parts with the matches marked,
and the console link that shows the object. What the agent does not collect —
statements and tables beyond its per-check limits — cannot be found.

The three searches (`/statements` with `q`, `/findings` with `q`, and
`/instances/{id}/search`) run under a 5-second database timeout, as do these
endpoints without `q`. A search that runs out of time answers `500` with the
usual error body, `{"error": ..., "detail": ...}`, the detail being the
database driver's error: `error` is `query failed` (or `rows error`, when the
time runs out while the rows are read) on `/statements`, `finding query
failed` on `/findings`, and `search failed` on `/instances/{id}/search`
(`query failed` if it is the instance lookup that runs out). Narrow the term,
the range or `kinds` and search again.

```json
{
  "q": "orders",
  "groups": [
    {"kind": "indexes", "total": 1, "truncated": false, "hits": [
      {"key": "app.public.orders_pkey", "title": "public.orders_pkey", "subtitle": "app · public.orders",
       "snippet": [{"text": "CREATE UNIQUE INDEX ", "match": false}, {"text": "orders", "match": true}, {"text": "_pkey ON public.", "match": false}, {"text": "orders", "match": true}, {"text": " USING btree (id)", "match": false}],
       "link": "/indexes?instance=11111111-1111-1111-1111-111111111111&tab=indexes&focus=app.public.orders_pkey"}
    ]}
  ]
}
```

### `GET /api/v1/ash` and `/api/v1/ash/top`

Grouped by wait event:

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/ash?instance_id=11111111-1111-1111-1111-111111111111&from=2026-08-27T00:00:00Z&to=2026-08-27T00:30:00Z&group_by=wait_event_type" | jq .
```

```json
{
  "resolution_seconds": 10,
  "statistical": true,
  "buckets": [
    {
      "ts": "2026-08-27T00:00:00Z",
      "wait_event_type": "CPU",
      "samples": 42,
      "ticks": 10,
      "avg_active_sessions": 4.2
    },
    {
      "ts": "2026-08-27T00:00:00Z",
      "wait_event_type": "Lock",
      "samples": 8,
      "ticks": 10,
      "avg_active_sessions": 0.8
    }
  ]
}
```

With `group_by`, the range (the last hour by default) is aggregated into time
buckets of `resolution_seconds` — a multiple of the agent's 10-second window,
at most 180 buckets per range — with one row per bucket and group, carrying
only the group column. `ticks` is the instance's sampling ticks in the bucket,
whatever the filters, so `avg_active_sessions` is the group's share of the
instance's time. The largest groups of the range are kept (at most 24, fewer
when `limit` rows cannot hold them for every bucket: pass `limit=5000` for a
full answer) and the others are folded into one group named `other`, so the
total is conserved. `wait_event_type` and `wait_event` narrow the samples for
a drill-down and are echoed on every row:

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/ash?instance_id=11111111-1111-1111-1111-111111111111&group_by=wait_event&wait_event_type=Lock&limit=5000" | jq .
```

Without `group_by`, the stored rows are returned unaggregated, newest first.

Grouped by query (needs query ids: `compute_query_id = on`, or `auto` with `pg_stat_statements` loaded):

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/ash?instance_id=11111111-1111-1111-1111-111111111111&from=2026-08-27T00:00:00Z&to=2026-08-27T00:30:00Z&group_by=queryid" | jq .
```

Returns `queryid` grouped rows; use `/api/v1/ash/top` for queries joined to their text (it takes the same `wait_event_type` and `wait_event` filters, and ranks by samples):

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/ash/top?instance_id=11111111-1111-1111-1111-111111111111&from=2026-08-27T00:00:00Z&to=2026-08-27T00:30:00Z" | jq .
```

```json
{
  "resolution_seconds": 1,
  "statistical": true,
  "entries": [
    {
      "queryid": "1234567890",
      "query_text": "SELECT * FROM users WHERE id = $1",
      "samples": 45,
      "ticks": 10,
      "avg_active_sessions": 4.5
    }
  ]
}
```

Notes: `avg_active_sessions = samples / ticks`; when `ticks == 0`, `avg_active_sessions` is `null` (never division by zero). `queryid` is a decimal string, since an int64 exceeds the integers JSON consumers keep exact. When the instance's agent reports ASH disabled (`checks.ash.enabled: false`), `/api/v1/ash` answers `"enabled": false` with no buckets rather than an ambiguous empty result. Fewer than 60 total samples in the range returns a `"warning"` field.

### `POST /api/v1/push`

Agent ingest. `401` when the agent is revoked; `400` for a `protocol_version` outside the supported range, 1 to 3 (the body names the range), or stale `sent_at` (>12h); `413` for body >32 MiB.

### `GET /metrics`

Prometheus-format metrics exposition (port 8080). Exposes server-side monitoring metrics:
- `pglens_up` — gauge, 1 if an agent is currently reachable, 0 otherwise (by `instance_id`)
- `pglens_agent_last_seen_seconds` — gauge, unix timestamp of the last accepted push (by `instance_id`)
- `pglens_series_total` — gauge, distinct metric series tracked per instance (used to monitor cardinality budget compliance)
- `pglens_ingest_envelopes_total` — counter, envelopes accepted by `/api/v1/push` (by `result`)
- `pglens_ingest_rejected_total` — counter, envelopes, facts and topology edges rejected by `/api/v1/push` (by `reason`)
- `pglens_check_error_total` — counter, check scrapes that reported an error (by `instance_id` and `check` name)
- `pglens_check_ok_total` — counter, check scrapes that completed without an error (by `instance_id` and `check` name). The pair is what makes a broken check distinguishable from a briefly unreachable target: a check that has errored *and never once succeeded* produced no data at all, while a check that errored during a failover and succeeded on either side of it is behaving correctly.
- `pglens_samples_too_old_total` — counter, envelopes refused because they were built more than 12 hours ago
- `pglens_cardinality_truncated_total` — counter, stored envelopes in which a check left something out because its cardinality cap was reached
- `pglens_agent_clock_skew_seconds` — gauge, most recently observed agent/server clock skew (useful for diagnosing timestamp misalignment)

`pglens_ingest_rejected_total` emits these reasons for a whole envelope:
`decompressed_too_large` (a gzipped push that expands past 256 MiB),
`inventory_error` and `pipeline_error` (the database failed; the agent sends the
envelope again), and `store_refused` (a value no table can hold; the agent drops
it). `invalid_fact` and `invalid_edge` count one refused fact or topology edge:
the rest of the envelope is stored.

```sh
curl -s localhost:8080/metrics | head -20
```

Use this endpoint to monitor pglens itself — feed it into Prometheus, Datadog, or your favorite metrics backend. The E2E suite scrapes it too: `pglens_series_total` backs invariant I-8 (cardinality within budget), and `pglens_check_error_total` together with `pglens_check_ok_total` backs the "no unexpected check errors" invariant at the end of every scenario.

### `GET /healthz`, `/readyz`

```sh
curl -s localhost:8080/healthz
curl -s localhost:8080/readyz
```

The complete machine-readable API contract is [`api/openapi.yaml`](api/openapi.yaml),
with an offline rendered reference at [`docs/api.md`](docs/api.md). The OpenAPI
document is authoritative for parameters, defaults, response shapes, and error
codes; regenerate the reference with `make api-docs`.

### Endpoint index

The API is authenticated with the configured bearer token where applicable.
The complete route surface is:

```text
GET    /api/v1/clusters
PATCH  /api/v1/clusters/{id}
GET    /api/v1/clusters/{id}/topology
GET    /api/v1/clusters/{id}/replication
GET    /api/v1/clusters/{id}/settings-drift
GET    /api/v1/clusters/{id}/slots
GET    /api/v1/instances
GET    /api/v1/instances/{id}
PATCH  /api/v1/instances/{id}
GET    /api/v1/instances/{id}/activity|databases|host|settings|tables|indexes|bloat|command-audit|coverage
GET    /api/v1/instances/{id}/host/processes
GET    /api/v1/instances/{id}/host/processes/top
GET    /api/v1/instances/{id}/workload/series
GET    /api/v1/instances/{id}/index-suggestions
GET    /api/v1/instances/{id}/indexes/history
GET    /api/v1/instances/{id}/tables/history
GET    /api/v1/instances/{id}/triggers
GET    /api/v1/instances/{id}/unindexed-foreign-keys
GET    /api/v1/instances/{id}/extensions
GET    /api/v1/instances/{id}/spatial-columns
GET    /api/v1/instances/{id}/sequences
GET    /api/v1/instances/{id}/partitioned-tables
GET    /api/v1/instances/{id}/functions
GET    /api/v1/instances/{id}/security-definer-functions
GET    /api/v1/instances/{id}/logical-replication
GET    /api/v1/instances/{id}/internals
GET    /api/v1/instances/{id}/search
GET    /api/v1/instances/{id}/readiness
GET    /api/v1/readiness/summary
GET    /api/v1/locks
GET    /api/v1/metrics/query
GET    /api/v1/events
GET    /api/v1/logs|logs/classes
GET    /api/v1/statements
GET    /api/v1/statements/compare
GET    /api/v1/ash|ash/top|ash/compare
POST   /api/v1/push
GET    /api/v1/plans
GET    /api/v1/plans/samples
GET    /api/v1/plans/stats
DELETE /api/v1/plans/samples/parameters
GET    /api/v1/workbooks
POST   /api/v1/workbooks
GET    /api/v1/workbooks/{id}
PATCH  /api/v1/workbooks/{id}
DELETE /api/v1/workbooks/{id}
POST   /api/v1/workbooks/{id}/variants
PUT    /api/v1/workbooks/{id}/variants/{variant_id}
DELETE /api/v1/workbooks/{id}/variants/{variant_id}
POST   /api/v1/workbooks/{id}/variants/{variant_id}/run
GET    /api/v1/autovacuum/runs
GET    /api/v1/autovacuum/summary
GET    /api/v1/settings/retention|settings/retention/preview
PUT    /api/v1/settings/retention/{family}
GET    /api/v1/settings/advisor-windows
PUT    /api/v1/settings/advisor-windows
GET    /api/v1/notification-channels
POST   /api/v1/notification-channels/{kind}/test
PUT    /api/v1/notification-channels/{kind}
PUT    /api/v1/notification-channels/{kind}/language
DELETE /api/v1/notification-channels/{kind}
POST   /api/v1/instances/{id}/commands
GET    /api/v1/commands/{id}
GET    /api/v1/agents/{agent_id}/commands
POST   /api/v1/commands/{id}/result
GET    /api/v1/alerts|alerts/{alert_key}
GET    /api/v1/alert-rules
PUT    /api/v1/alert-rules/{rule_id}
GET    /api/v1/silences
POST   /api/v1/silences
DELETE /api/v1/silences/{id}
GET    /api/v1/findings|findings/{finding-id}
POST   /api/v1/findings/{finding-id}/mute
DELETE /api/v1/findings/{finding-id}/mute
GET    /api/v1/advisor/rules
PUT    /api/v1/advisor/rules/{id}/override
GET    /api/v1/session
POST   /api/v1/session
DELETE /api/v1/session
GET    /healthz
GET    /readyz
GET    /metrics
POST   /mcp                      (only with PGLENS_MCP_ENABLED=true)
```

The agent-only command poll and result routes are listed for operators
debugging the pull channel; normal users enqueue commands through the instance
route and read them through the command status route.

## MCP server

pglens can expose its data to an AI assistant through the
[Model Context Protocol](https://modelcontextprotocol.io). The server answers
JSON-RPC messages at `POST /mcp` (Streamable HTTP, protocol versions
`2025-11-25` and `2025-06-18`) and offers one tool per read-only REST route.
Every tool call is served by the REST route itself, in process, so the REST
credential, validation and limits apply unchanged. No tool writes: there is no
tool for silences, overrides, commands or settings.

It is off by default. Set `PGLENS_MCP_ENABLED=true` to serve it; while it is
off, `/mcp` answers 404. A browser-based client on another origin must be
listed in `PGLENS_MCP_ALLOWED_ORIGINS` (a request with any other `Origin` gets
403); desktop and command-line clients send no `Origin` and need nothing.

**Credential.** The same one as the REST API: the server's bearer token
(`PGLENS_BOOTSTRAP_TOKEN`) sent as `Authorization: Bearer <token>`, or a console
session cookie. Without it every message gets 401 and no tool runs.

**Client configuration.** Any client that speaks Streamable HTTP and can send a
custom header works. A generic example:

```json
{
  "mcpServers": {
    "pglens": {
      "type": "http",
      "url": "https://pglens.example.com/mcp",
      "headers": { "Authorization": "Bearer <token>" }
    }
  }
}
```

The console shows the endpoint URL of the server it runs on in Settings ›
Audit & server.

**Tools.** Start with `pglens_list_instances`: the other tools take the
instance ids it returns. Times are RFC 3339. `TestMCP014` checks this table
against the registry (`internal/server/mcp_tools.go`).

<!-- mcp-tools:begin -->
| Tool | Title | REST route |
|------|-------|------------|
| `pglens_list_instances` | Instances | `GET /api/v1/instances` |
| `pglens_get_instance` | Instance | `GET /api/v1/instances/{id}` |
| `pglens_list_clusters` | Clusters | `GET /api/v1/clusters` |
| `pglens_cluster_topology` | Cluster topology | `GET /api/v1/clusters/{id}/topology` |
| `pglens_cluster_replication` | Replication history | `GET /api/v1/clusters/{id}/replication` |
| `pglens_list_findings` | Advisor findings | `GET /api/v1/findings` |
| `pglens_list_alerts` | Alerts | `GET /api/v1/alerts` |
| `pglens_list_events` | Events | `GET /api/v1/events` |
| `pglens_activity` | Active session history | `GET /api/v1/ash` |
| `pglens_activity_top` | Top activity | `GET /api/v1/ash/top` |
| `pglens_activity_compare` | Activity comparison | `GET /api/v1/ash/compare` |
| `pglens_top_statements` | Top statements | `GET /api/v1/statements` |
| `pglens_statements_compare` | Statements comparison | `GET /api/v1/statements/compare` |
| `pglens_locks` | Locks | `GET /api/v1/locks` |
| `pglens_query_plans` | Query plans | `GET /api/v1/plans` |
| `pglens_plan_samples` | Plan samples | `GET /api/v1/plans/samples` |
| `pglens_plan_stats` | Plan statistics | `GET /api/v1/plans/stats` |
| `pglens_logs` | Logs | `GET /api/v1/logs` |
| `pglens_log_classes` | Log classes | `GET /api/v1/logs/classes` |
| `pglens_autovacuum_runs` | Autovacuum runs | `GET /api/v1/autovacuum/runs` |
| `pglens_autovacuum_summary` | Autovacuum summary | `GET /api/v1/autovacuum/summary` |
| `pglens_instance_tables` | Tables | `GET /api/v1/instances/{id}/tables` |
| `pglens_instance_indexes` | Indexes | `GET /api/v1/instances/{id}/indexes` |
| `pglens_index_suggestions` | Index suggestions | `GET /api/v1/instances/{id}/index-suggestions` |
| `pglens_instance_bloat` | Bloat | `GET /api/v1/instances/{id}/bloat` |
| `pglens_instance_settings` | Settings | `GET /api/v1/instances/{id}/settings` |
| `pglens_instance_readiness` | Readiness | `GET /api/v1/instances/{id}/readiness` |
| `pglens_instance_host` | Host metrics | `GET /api/v1/instances/{id}/host` |
| `pglens_host_processes` | Host processes | `GET /api/v1/instances/{id}/host/processes` |
| `pglens_metrics_query` | Metric series | `GET /api/v1/metrics/query` |
<!-- mcp-tools:end -->

**Limits.** Each message is answered with one JSON response: no streaming, no
server-sent events, no session id, no prompts or resources, no tool-list change
notifications. A message is at most 1 MiB. A tool result over 262 144 bytes is
not sent: the call returns an error asking for a narrower time range or a lower
limit.

**Security.** The assistant sees everything the token can read: instance names
and addresses, statement texts, plans (with parameters when collected), PostgreSQL
log messages, host processes and settings. Use it only with an assistant you
would show the console to, and send the credential only over HTTPS.

## Monitoring a replicated cluster

**Setup:** Point the agent at each instance (primary and all standbys) in your configuration. Instances are grouped into a cluster automatically by `system_identifier`, which is read from `pg_control_system()` during each agent check. No manual clustering is needed.

### How cluster identity is determined

The agent reports a `system_identifier` from each instance, which is stable across:
- Failover (promote a standby to primary)
- Rename or reconfiguration of the server
- IP address changes
- Restart of the database

This stable identifier is how pglens proves that a promoted standby is the same cluster, not a new one — the `cluster_id` remains byte-identical across the failover event. **Invariant I-1 of the project:** a cluster identity never changes, even after a promote.

### The `pg_control_system()` grant

Membership in `pg_monitor` does not grant `pg_control_system()`, but on PostgreSQL 13 to 19 `PUBLIC` holds `EXECUTE` on it by default, so every role can read `system_identifier`. The grant is needed only where that default has been revoked:

```sql
GRANT EXECUTE ON FUNCTION pg_control_system() TO pglens;
```

This is applied by `deploy/sql/monitoring_user.sql`. **Where `PUBLIC` has lost `EXECUTE` and the monitoring role has no grant, the agent cannot read `system_identifier` and falls back to the configured `cluster_name` as the identity.** If you then promote a standby, the primary and standby will report different `cluster_name` values, causing the system to see them as two separate clusters — `cluster_id` will appear to change.

**Best practice:** keep the grant that `monitoring_user.sql` applies, so the identity does not depend on the `PUBLIC` default. If you cannot grant it (e.g., on some managed PostgreSQL services), explicitly set `cluster_name` to the same value on all instances in the cluster and ensure it survives failover.

The fallback raises no event. To see that it happened, read `id_source` on the cluster in `GET /api/v1/clusters`, or look at the cluster card on the Fleet page: a value other than `system_identifier` (in practice `manual`) means the identity came from `cluster_name`, and the card links to the grant instructions.

### What the agent does

On each target instance, the agent runs:

1. **Replication streaming check** (primary only) — every 10 seconds
   - Reports write, flush, and replay lag (in bytes and seconds) for each connected standby
   - Shows standby state and sync mode (synchronous or asynchronous)
   - Empty result if no standbys are connected; lag values are `null` until the standby has replayed at least once

2. **Replication receiver check** (standby only) — every 10 seconds
   - Reports the WAL receiver's status (`streaming`, `starting`, `waiting`, …, or `disconnected` when no receiver runs)
   - Shows the sender's host and port
   - Reports replay lag; reads `0` on an idle primary (no lag) rather than drifting upward

3. **Replication slots check** (both primary and standby) — every 15 seconds
   - Reports each slot's state, WAL status, and how many bytes of WAL are being retained
   - Detects inactive slots (standby crashed or disconnected) and growing retention

These checks are only emitted when applicable (e.g., replication streaming only runs on the primary), so you will see a `replication_*` section under `checks` that says `disabled` when a check is not applicable to the instance's current role. After `pg_ctl promote`, a standby becomes a primary and the replication checks automatically switch roles.

### Viewing replication state

**Cluster overview:**
```sh
curl -s -b cookies.txt localhost:8080/api/v1/clusters | jq '.[] | {name, primary, standby_count, max_replay_lag_seconds, health}'
```

**Topology graph and failover history:**
```sh
curl -s -b cookies.txt localhost:8080/api/v1/clusters/7381927364512345678/topology | jq .
```

**Replication lag over time (e.g., last hour):**
```sh
curl -s -b cookies.txt "localhost:8080/api/v1/clusters/7381927364512345678/replication?from=$(date -u -d '1 hour ago' +%Y-%m-%dT%H:%M:%SZ)&to=$(date -u +%Y-%m-%dT%H:%M:%SZ)" | jq '.edges[] | select(.metric=="replay_lag_sec")'
```

The `cluster_id` returned by these endpoints is byte-identical before and after a failover or promote, proving invariant I-1 is honored.

### High-availability clusters

pglens observes an HA cluster; it never promotes, fences or reconfigures a
node. With every node in the agent configuration it shows:

- the current primary and each standby edge on the cluster page; an edge is
  dashed (not live) when its standby stops streaming or has not reported for
  60 seconds, and keeps its last known upstream;
- a `failover_detected` event when a different node becomes primary, under the
  same `cluster_id`;
- `no_primary_in_cluster` while no node reports itself primary, and
  `replica.redundancy_reduced` while a member seen in the last hour is not
  streaming; each outage is its own alert episode with its own notification;
- per-standby write, flush and replay lag in seconds, and replay lag in bytes;
- on a standby, a note that activity statistics are the standby's own while
  sizes and definitions match the primary;
- on-demand commands against the standby itself: `explain` runs there, and
  `cancel`/`terminate` signal the standby's own sessions (see On-demand
  operations for the T2 grant and `allow_signal`).

The HA lab is a test fixture, not part of the product: the repository holds
its controller (`test/ha/hactl`, one proxy that elects the leader), and an
external lab stack runs it in front of three PostgreSQL 18 nodes for the
`HA-DRILL` end-to-end drills (switchover, hard failover, standby loss, rejoin,
commands on a standby). Its limits and pglens's are in
[docs/LIMITS.md](docs/LIMITS.md#19-high-availability-is-observed-not-managed).

## Wait-event analysis

What it answers: where the database is spending its time, right now and historically. It samples `pg_stat_activity` once per second, aggregates into 10-second windows, and stores the sample counts by wait event. No extension or restart required — it works on managed PostgreSQL including Amazon RDS.

The sampler holds one dedicated connection. When the target is down, at agent
start or later, it retries that connection every 5 seconds and resumes on its
own; the seconds it could not sample are gaps, never zeros.

Samples carry a query id when `compute_query_id` is `on`, or `auto` (the default) with `pg_stat_statements` loaded. Without one they cannot be attributed to a query and ASH loses much of its value; PostgreSQL 13 has no query id in `pg_stat_activity` at all. The agent logs the setting once per target, naming the consequence.

Query by wait event type:

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/ash?instance_id=11111111-1111-1111-1111-111111111111&from=2026-08-27T00:00:00Z&to=2026-08-27T01:00:00Z&group_by=wait_event_type" | jq .
```

Query by query (needs query ids, see above):

```sh
curl -s -b cookies.txt "localhost:8080/api/v1/ash/top?instance_id=11111111-1111-1111-1111-111111111111&from=2026-08-27T00:00:00Z&to=2026-08-27T01:00:00Z" | jq .
```

Configuration: `checks.ash.interval` (default `1s`); a longer one, such as `5s`, samples a sensitive instance less often. See [Agent configuration](#agent-configuration).

Each sample also keeps text dimensions: the user (`usename`), the client address (`client_addr`, the host without netmask, empty for a Unix socket), the application (`application_name`), each cut to 64 bytes, and the `service` and `endpoint` of [sqlcommenter tags](#linking-queries-to-services). `checks.ash.dimensions` lists the ones to keep (default all five); `[]` turns them all off, and an unknown name is a configuration error. A dimension that is off, or a value that is unknown, sends no label, so those samples merge.

`/api/v1/ash` takes `group_by=usename`, `client_addr` or `application_name`, and both `/api/v1/ash` and `/api/v1/ash/top` take the filters `usename=`, `client_addr=` and `application_name=`; the value `-` selects the samples whose dimension is empty. In the console, Wait events › Group by offers User, Client address and Application; an empty value reads `(unknown)`, and selecting a series filters the page on it (a removable chip, kept in the URL).

## Captured incidents

The locks check reads the blocking tree every 10 seconds, so a short wait or a
deadlock falls between two readings. A watcher in the agent closes that gap: it
runs with the activity sampler, once per second and on its connection, reads
only `pg_stat_activity`, `pg_locks` and `pg_stat_database`, and files each
incident as an event:

| Event | Captured when |
|-------|---------------|
| `lock_wait_captured` | a session has waited on a lock for 500 ms or more: table, row (`ctid`), every session of the wait and what it holds |
| `deadlock_captured` | the waits form a cycle; or PostgreSQL counted a deadlock (`pg_stat_database.deadlocks`) that no reading caught, rebuilt from the sessions seen waiting in the last 2 minutes |
| `long_query_captured` | a statement has run for more than 5 minutes |
| `idle_in_transaction_captured` | a transaction has been open and idle for more than 1 minute |
| `long_transaction_captured` | a transaction has been open for more than 10 minutes |

The last three are looked for every 10 ticks of the sampler. The thresholds are
fixed. The same lock wait is filed again only after a minute, and at most 12
incidents are sent per minute per target. A statement text is cut at 2048 bytes
and withheld when it may hold a credential.

In the console they are in Locks and activity › **Captured incidents**, and
alert notifications for locks quote them. In the API they are events:
`GET /api/v1/events?instance_id=&type=lock_wait_captured,deadlock_captured`.
`checks.watch.enabled: false` turns the watcher off; it also stops when
`checks.ash.enabled` is `false`.

## Linking queries to services

[sqlcommenter](https://google.github.io/sqlcommenter/) is a convention, with
libraries for common stacks, that appends the caller's context to every SQL
statement as a comment:
`/*application='shop',route='/cart',traceparent='00-<trace id>-<span id>-01'*/`.
pglens reads these tags; the application only needs to turn sqlcommenter on.

- **Python**: the sqlcommenter integrations for Django, SQLAlchemy and psycopg2,
  or the OpenTelemetry instrumentations with `enable_commenter`; see the
  sqlcommenter documentation, section Python.
- **Java**: the sqlcommenter integrations for Spring and Hibernate; see the
  sqlcommenter documentation, section Java.

What pglens does with the tags:

- **Wait events**: the agent reads the tags of every sampled statement and
  keeps two dimensions, `service` (the `application` tag) and `endpoint`
  (`route`, else `controller#action`, else `controller` or `action`). Values are
  cut to 128 bytes; the statement text never leaves the agent.
  `checks.ash.dimensions` turns them off like the other dimensions.
  `/api/v1/ash` takes `group_by=service|endpoint` and the filters `service=` and
  `endpoint=` (`-` selects untagged samples). In the console, Group by offers
  Service and Endpoint; an empty value reads `(untagged)`. Hourly rollups do
  not keep these dimensions.
- **Trace id**: a valid `traceparent` gives log events and automatic plans a
  `trace_id` (32 lowercase hex characters). `/api/v1/logs` and
  `/api/v1/plans/samples` take `trace_id=` as a filter.
- **Trace link**: set `PGLENS_TRACE_URL_TEMPLATE` on the server, for example
  `https://tracing.example.com/trace/{trace_id}`, and the console shows each
  trace id as a link to your tracing tool (new tab, `rel="noopener noreferrer"`).
  The template must be an `http(s)` URL with a host and contain `{trace_id}`;
  an invalid template stops the server at start. Without it the console shows
  the first 8 characters with a copy button.

**Limit**: PostgreSQL keeps only the first `track_activity_query_size` bytes of
a statement (1024 by default) in `pg_stat_activity`. sqlcommenter appends the
comment at the end, so a longer statement loses its tags and counts as
untagged. Raise `track_activity_query_size` (restart required) or keep the
comment short.

## PostgreSQL logs

The agent can read the PostgreSQL server log, keep its notable lines and ship them to the server. The console shows them under **PostgreSQL logs** on each instance (`/instances/<id>/logs`), and four alert rules fire on the severe ones. The reader is off by default.

**What it reads.** Only structured logs: `jsonlog` (PostgreSQL 15 or later) or `csvlog`. Each line gets a class; ordinary lines are dropped and auto_explain plans go to the plan history (see [Automatic plans](#automatic-plans)). The shipped classes are `auth.failed`, `autovacuum.run`, `checkpoint`, `checkpoint.frequent`, `connection.limit`, `corruption`, `disk.full`, `error.statement`, `fatal.other`, `idle_tx.timeout`, `lock.deadlock`, `lock.timeout`, `lock.wait`, `memory.out`, `panic`, `replication.conflict`, `serialization.failure`, `server.crash`, `server.recovery`, `server.start`, `slow.statement`, `statement.canceled`, `statement.timeout`, `temp_file`, `warning.other`, `wraparound.warning`.

**Server settings.**

```sql
ALTER SYSTEM SET logging_collector = on;      -- restart required
ALTER SYSTEM SET log_destination = 'jsonlog'; -- or 'csvlog'
ALTER SYSTEM SET lc_messages = 'C';           -- checkpoint, autovacuum, slow-statement and temp-file lines are matched by their English text
```

**Agent configuration** (`checks.logs`):

```yaml
checks:
  logs: { enabled: true, interval: 15s, source: file, statement_text: false, max_bytes_per_interval: 1048576 }
```

| Source | How it reads | Needs |
|--------|--------------|-------|
| `file` | `log_directory` on the database host | the agent user can read the directory |
| `sql` | the current log file through `pg_read_binary_file`, from any host | the grants below |

```sql
GRANT EXECUTE ON FUNCTION pg_read_binary_file(text, bigint, bigint, boolean) TO <monitoring_role>;
GRANT EXECUTE ON FUNCTION pg_current_logfile(text) TO <monitoring_role>;  -- PostgreSQL 15
```

| Key | Default | Meaning |
|-----|---------|---------|
| `enabled` | `false` | turns the reader on |
| `interval` | `15s` | read interval |
| `source` | `file` | `file` or `sql` (table above) |
| `path` | `log_directory` | directory of the log files, when the agent sees it at another path |
| `statement_text` | `false` | ships `detail`, `hint`, `context` and `statement` |
| `plan_parameters` | `false` | ships the parameters of auto_explain plans (see [Automatic plans](#automatic-plans)) |
| `max_bytes_per_interval` | `1048576` | bytes read per interval, 65536 to 16777216 |
| `state_path` | `pglog-state.json` beside `identity_path` | file that keeps the read position |

The agent saves its position in each file (`state_path`), so a restart neither repeats nor skips lines; on its first run it starts at the end of the current file, so older lines are not read. Delivery is at most once: lines read just before a crash, and not yet pushed, are lost. Each interval it reads at most `max_bytes_per_interval` bytes and ships at most 200 lines; above that the rarer classes (a deadlock, a crash, a full disk) are kept before the common ones.

**What is never shipped.** A message is cut at 2000 bytes. `detail`, `hint`, `context` and `statement` are shipped only with `statement_text: true`. A text that may hold a credential is always replaced by `[withheld: may hold a credential]`. Reading the log never writes to the server.

**Alert rules.** `log.panic` (classes `panic`, `server.crash`), `log.corruption` and `log.disk_full` are critical, `log.out_of_memory` is a warning; each fires on the first matching line, and its notification quotes up to three of the latest matching lines.

**When it does not work.** The readiness report shows `RDY-LOG-01` with the agent's note and its fix (`logs_no_structured_format`, `logs_sql_denied`, `logs_file_unreadable`, `logs_messages_not_english`, `logs_timezone_unknown`); see [docs/MONITORING_READINESS.md](docs/MONITORING_READINESS.md).

API: `GET /api/v1/logs?instance_id=&from=&to=&class=&severity=&database=&q=&before=&limit=` (newest first, `limit` up to 500) and `GET /api/v1/logs/classes?instance_id=&from=&to=` (lines per class).

## Automatic plans

With `auto_explain`, PostgreSQL writes the plan of every slow statement to its log. The log reader (`checks.logs`, see [PostgreSQL logs](#postgresql-logs)) takes these plans: the server stores each new shape once in the plan history (`source: auto_explain`, beside `command` for the plans you request) and one sample per slow execution (`plan_samples`, 30 days by default). The query detail shows the samples of a selected automatic capture.

**Server settings.** Load the library for new sessions (`session_preload_libraries`, a reload) or for every backend (`shared_preload_libraries`, a restart), then:

```sql
ALTER SYSTEM SET session_preload_libraries = 'auto_explain';
ALTER SYSTEM SET auto_explain.log_min_duration = '500ms';
ALTER SYSTEM SET auto_explain.log_format = 'json';  -- other formats are not read: RDY-AEX-01
SELECT pg_reload_conf();
```

`auto_explain.log_analyze = on` measures every statement, not only the slow ones, and can slow the whole server: use it only for a short investigation.

**Parameters.** `checks.logs.plan_parameters: true` ships the `Query Parameters` of each plan (cut at 4096 bytes; a text that may hold a credential is never shipped). Off by default: values can hold personal data. They are shown only on request (`include_parameters=true`); `DELETE /api/v1/plans/samples/parameters?instance_id=` clears them for an instance, keeps the samples and writes an audit row.

API: `GET /api/v1/plans/samples?instance_id=&queryid=&plan_hash=&database=&from=&to=&limit=&include_parameters=` (newest first, `limit` up to 1000, last 7 days by default).

## Plan history

The console's Plan history (statement page) compares the plans of one statement, each identified by its shape fingerprint (`plan_hash`: operations, tables, indexes and conditions with their constants masked, not costs). The table of captures lists stored plans; with `auto_explain` samples, Statistics per plan shows for each plan the executions, average and p95 duration (`percentile_cont(0.95)`), first and last seen, and a line `Plan changed at <time>` for each sample whose plan differs from the previous sample in the same database (at most 100, newest first). Ticking two plans compares their trees operation by operation and their statistics side by side; a plan whose body was not captured has statistics but cannot be ticked. Plan insights (slowest node, misestimates, spills, lossy bitmaps, missing parallel workers, join filter discards, JIT and trigger time) are computed in the console from the plan JSON.

API: `GET /api/v1/plans/stats?instance_id=&queryid=&database=&from=&to=` (`queryid` required, last 7 days by default) returns `plans` (newest-seen first) and `changes`.

## Tuning workbook

A workbook tries variants of one statement side by side: planner settings, `pg_hint_plan` hints and parameter values, each run as an EXPLAIN (optionally `ANALYZE`) in a read-only transaction, compared against the variant `Baseline` (created with the workbook, no setting and no hint). Open it from the statement page (button `Tuning workbook`); the table shows per variant the changed settings, hints, parameter count, status, total cost, planning and execution time, plan hash and the cost and time ratios to `Baseline`. Ticking two variants that ran opens the same plan comparison as Plan history. Limits: 100 workbooks per server, 20 variants per workbook.

Settings are applied with `SET LOCAL`, so they last only for that transaction. A variant changes at most 16 of: `enable_seqscan`, `enable_indexscan`, `enable_indexonlyscan`, `enable_bitmapscan`, `enable_tidscan`, `enable_nestloop`, `enable_hashjoin`, `enable_mergejoin`, `enable_hashagg`, `enable_sort`, `enable_incremental_sort`, `enable_material`, `enable_memoize`, `enable_gathermerge`, `enable_parallel_append`, `enable_parallel_hash`, `enable_partition_pruning`, `enable_partitionwise_join`, `enable_partitionwise_aggregate`, `jit` (on/off); `work_mem` (64–262144 kB), `effective_cache_size` (8–1073741824 kB); `random_page_cost`, `seq_page_cost`, `cpu_tuple_cost`, `cpu_index_tuple_cost`, `cpu_operator_cost` (0–9999.999999); `hash_mem_multiplier` (1–1000); `join_collapse_limit`, `from_collapse_limit` (1–100); `max_parallel_workers_per_gather` (0–8); `plan_cache_mode` (`auto`, `force_generic_plan`, `force_custom_plan`). The server and the console refuse anything else.

Hints: at most 1024 bytes of letters, digits, space and `_ , ( ) # + - . "`; no `*` (so no comment markers) and no `Set` hint (use the settings). Hints need `pg_hint_plan` in `shared_preload_libraries` or `session_preload_libraries`; pglens never loads it, and a run without it fails with `hint_plan_inactive` (`hint_plan_disabled` when `pg_hint_plan.enable_hint` is off).

Parameters: up to 100 values (each at most 8 KiB, or NULL) bound to `$1`, `$2`, …; they are stored with the variant in the server database (`workbook_variants.params`), so do not use secrets. `ANALYZE` executes the statement and needs tier T2; plain EXPLAIN needs T1. A run with settings or hints is kept on its variant only and never written to Plan history; one without (such as `Baseline`) is stored there like any EXPLAIN.

API: `GET|POST /api/v1/workbooks` (`instance_id`, `queryid`), `GET|PATCH|DELETE /api/v1/workbooks/{id}`, `POST /api/v1/workbooks/{id}/variants`, `PUT|DELETE /api/v1/workbooks/{id}/variants/{variant_id}`, `POST /api/v1/workbooks/{id}/variants/{variant_id}/run` (409 `variant_pending` while it runs, 409 `limit_reached`).

## Autovacuum history

With the log reader on (`checks.logs.enabled: true`), the agent turns each autovacuum and autoanalyze log line into one run: table, kind (`vacuum` or `analyze`), the `aggressive` and "to prevent wraparound" flags, pages, rows removed and not removable, buffers, WAL, CPU and elapsed time (PostgreSQL 15 and 18 formats). The server stores them in `autovacuum_runs` (90 days, retention family `autovacuum_runs`); a run seen twice is stored once. At most 500 runs ship per scrape; `pg_log_autovacuum_dropped` counts the rest.

PostgreSQL logs only runs longer than `log_autovacuum_min_duration` (default 10 minutes, but `-1`, which logs none, on PostgreSQL 13 and 14; readiness rule `RDY-AV-01`). `ALTER SYSTEM SET log_autovacuum_min_duration = '10s'; SELECT pg_reload_conf();` is a common choice.

Console: Instance › Tables and indexes › Autovacuum activity sums the last 7 days per table (runs, total and longest time, rows removed, runs to prevent wraparound), most autovacuum time first; a row opens the runs of that table.

API: `GET /api/v1/autovacuum/runs?instance_id=&database=&schema=&relation=&kind=&from=&to=&order_by=ts|elapsed_seconds|tuples_removed&limit=` (always descending, `limit` up to 1000, default 200, last 7 days by default) and `GET /api/v1/autovacuum/summary?instance_id=&from=&to=&limit=`.

## Per-process metrics

With host metrics on, the agent also reads `/proc` for the PostgreSQL postmaster and its children every host interval: CPU (share of one core, so a parallel query can pass 100 %), resident memory and disk read and write bytes per second. It joins each pid to `pg_stat_activity` (process type, database, user, application, state, query id) and ships the `top_n` busiest processes by CPU and by memory, plus the postmaster.

Requirements:

- The agent runs on the database host and sees PostgreSQL in its PID namespace (`host_local` target; a container needs `pid: host` or the same PID namespace as PostgreSQL). A process the agent cannot place is skipped, with one stderr line per hour.
- Read and write rates need the agent to run as the PostgreSQL operating-system user or as root; otherwise `/proc/<pid>/io` is not readable and the console shows `—`.
- `host.processes.enabled: false` turns it off.

Only the pid, the session labels (cut to 64 bytes) and the numbers leave the agent: never a command line, an environment or a path. The server stores them in `metrics_processes` (7 days, retention family `metrics_processes`).

Console: Instance › Host › Processes lists the newest sample, sortable, with a link to the query when the process runs one; the group selector switches to averages over the selected range per process type, database, user or application.

API: `GET /api/v1/instances/{id}/host/processes?at=&order_by=cpu|rss|read|write&limit=` (newest sample at most 5 minutes before `at`, `limit` 1-200, default 40) and `GET /api/v1/instances/{id}/host/processes/top?from=&to=&group_by=backend_type|datname|usename|application_name&limit=` (averages over every sample time in the range; `max_rss_bytes` is the largest single process).

## Events

Events are the system's way of notifying you of changes in replication topology and cluster health. Access them via `GET /api/v1/events?cluster_id=...&type=...`.

| Type | What it means | What to check |
|------|---------------|---------------|
| **Failover & topology** | |
| `failover_detected` | a standby became primary while another instance held primary within the last 120 seconds | Payload has `old_primary` and `new_primary` instance IDs; check if this was planned (e.g., a controlled switchover) or unplanned (e.g., primary crash requiring failover) |
| `split_brain_detected` | two or more instances are reporting primary role in the same cluster, outside the 30-second grace window after a failover | This is a serious condition: network partition or a manual promote without stopping the old primary. Investigate which instance is the authoritative primary and demote the other. |
| `orphan_standby` | a standby's upstream cannot be resolved for more than 60 seconds | Primary is down but the standby has not been promoted. Either the primary is recovering, or you need to promote the standby and reconnect it. |
| `role_change` | any instance changed role (except failovers, which emit `failover_detected` instead) | Expected during planned promotion or recovery. Check the instance's new role via `/api/v1/clusters`. |
| `cluster_identity_conflict` | an instance reported its configured `cluster_name` while the cluster is already known by its system identifier (`pg_control_system()` became unreadable, for example); the existing cluster is kept | Apply `deploy/sql/monitoring_user.sql` again so the agent can read the identifier, then align `cluster_name`. |
| **Replication slots** | |
| `slot_inactive` | a replication slot has been inactive (not actively feeding a standby) for more than 30 seconds; the window is fixed and is not read from the configuration | Standby is down or disconnected. Check if the standby needs to be restarted or reconnected. After a switchover, an old primary that now runs as a standby can keep the slots it served as primary: they stay inactive and retain WAL, so drop them on that standby (`pg_drop_replication_slot`). |
| `slot_lost` | a slot lost WAL its consumer still needs (`wal_status = 'lost'`) | The consumer cannot resume from the slot. Rebuild a physical standby, or recreate a logical slot and resynchronise its subscriber, then size `max_slot_wal_keep_size`. |
| **Cluster health** | |
| `no_primary_in_cluster` | no instance in the cluster has reported the primary role for about 135 to 165 seconds: a primary counts for 90 seconds after its last push, then the event follows 60 seconds later | Critical: the cluster has no leader. Investigate why all instances went down or why none are reporting as primary. Promote a standby if needed. |
| `instance_unreachable` | one instance has sent nothing for more than 90 seconds; filed beside `agent_down` | Check the agent, the target and the network between them. |
| `instance_reachable` | the instance reports again | Recovery; check that the instance is operating normally. |
| **Captured incidents** | |
| `lock_wait_captured`, `deadlock_captured`, `long_query_captured`, `idle_in_transaction_captured`, `long_transaction_captured` | the agent caught a short-lived incident between two scrapes; see [Captured incidents](#captured-incidents) | The payload names the sessions, their statements, the table and the row. |
| **Other** | |
| `counter_reset_detected` | a counter (e.g., transaction or connection count) went backwards or `pg_stat_reset()` was called | Expected after `pg_stat_reset()` or an unexpected instance restart; not usually a sign of a problem. |
| `cardinality_truncated` | a check left objects out because it reached its budget (`top_n`) | The payload names the check and the database. Raise the budget if the objects left out matter. |
| `agent_down` | the agent has not reported for more than 90 seconds; the threshold is three times the fixed 30-second expected interval and does not follow the configured check interval | Agent container crashed, network unreachable, or server unreachable. Check agent logs and connectivity. |
| `agent_up` | the agent resumed reporting after being down | Recovery; check that the instance is operating normally. |
| `duplicate_instance_suspected` | the agent is generating a different `instance_id` for the same `addr:port` on restart | The agent lost its persistent identity. Verify the container has a persistent volume at `/var/lib/pglens` (in Docker) or the systemd service's `StateDirectory` (in systemd). Without persistence, the agent regenerates its identity on restart and instances are duplicated. |
| `cluster_id_changed` | an envelope from an agent claimed a different `cluster_id` for the same `system_identifier` | This should never happen under normal circumstances. It indicates a violation of invariant I-1 (cluster identity must never change). The system rejects such envelopes. If you see this, review the agent logs and the instance's `system_identifier`. |

## Running the checks

```sh
make fmt-check        # verify formatting (gofmt -l must be empty)
make lint             # run golangci-lint (v2.16.0+, built with the toolchain go.mod names)
make vet-tags         # go vet with no tags, -tags=integration, and -tags=e2e
make test             # unit tests with -race -shuffle=on
make stress           # repeat the concurrency-sensitive packages, new shuffle seed per round
make coverage-gate    # enforce per-package and global coverage floors
make tidy-check       # go.mod/go.sum are tidy, and every module verifies
make vuln             # govulncheck against the pinned toolchain and dependencies
make api-docs         # regenerate the offline HTTP API reference from OpenAPI
make test-integration # integration tests against real PostgreSQL (requires Docker)
make test-e2e-unit    # unit tests of the E2E harness and scenarios, plus the TimescaleDB invariant checks (requires Docker)
make test-e2e         # E2E smoke subset (requires Docker, ~20m)
make test-e2e-full    # full E2E suite (requires Docker, ~66-79m when it passes; longer if a scenario hits its poll deadline)
make test-e2e-full-evidence # full E2E suite with a durable log and captured exit status (requires Docker, ~66-79m when it passes)
make test-ui-e2e      # Playwright UI acceptance against a real stack (requires Docker)

make ci-local-unit     # everything CI runs in its fast lane, Go and web
make ci-local-security # tidy-check + vuln
make ci-local          # the fast lane, then security, then the full L2 matrix
```

`make vuln` needs `govulncheck` on `PATH`
(`go install golang.org/x/vuln/cmd/govulncheck@latest`); `make lint` needs
`golangci-lint`. Both targets say so rather than silently passing when the tool
is missing.

### What CI runs

| Workflow | Trigger | Jobs |
| --- | --- | --- |
| `ci.yml` | pull request, push to `main`, manual, and reused by the release workflow | web, format/lint/vet-tags, supply chain (`tidy-check` + `govulncheck`), unit + coverage, repeated race stress (not on pull requests), container image build and `--version` smoke, integration across PostgreSQL 13–19 × `vanilla`/`rds-like`, and a `CI gate` job that aggregates them |
| `e2e.yml` | pull request to `main`, nightly, manual | the full E2E suite and the Playwright UI acceptance suite, each across `AGENT_MODE` `container` and `binary` |
| `release-alpha.yml` | a `v*-alpha.*` tag, manual | the whole of `ci.yml`, then multi-arch images pushed to ghcr.io with SBOM and provenance, a `--version` smoke test against the published images, and a GitHub prerelease |

`CI gate` is the single check to require in branch protection: it fails if any
job failed or was cancelled, so a job added to `ci.yml` is covered without
touching the branch rule.

### Test levels

- **L1 — Unit** (`make test`): fast, isolated Go tests for pure logic and component behavior; no Docker or external PostgreSQL is required.
- **L2 — Integration** (`make test-integration`): agent, wire and storage tests against real PostgreSQL versions; requires Docker and takes roughly 15 minutes.
- **L3 — E2E system** (`make test-e2e` or `make test-e2e-full`): operator-style multi-container scenarios and failure recovery; requires Docker, with the smoke subset taking roughly 18 to 19 minutes and the full suite 66 to 79 minutes when it passes; a scenario that hits its poll deadline makes the run longer.
- **L4 — Frontend component** (`make web-test`, `make web-coverage-gate`): Vitest and MSW against the React components and API layer, including contract validation of `api/openapi.yaml` through the generated types. Floors are in `scripts/coverage_gate_ui.sh` and the rationale is in `TESTING.md` §6.
- **L5 — Frontend E2E** (`make test-ui-e2e`): Playwright driving a real browser against a real stack, sharing L3's scenario library. The `SYS-UI-*` acceptance scenarios live here. See `TESTING.md` §7.

Performance and profiling work — workload benchmarks, resource-budget
investigation — is an explicitly scoped exercise rather than a numbered level or
a correctness gate.

**L3 E2E tests**

L3 requires Docker and the following host ports:
- Port `8080` (server HTTP)
- Ports `5432+` (PostgreSQL instances, typically 5432-5435)
- Port `8474` (Toxiproxy fault injection)

`make build-images` must precede any L3 run. Each test uses a unique compose project name and dynamically allocated ports, so concurrent runs and cleanup are safe.

L2 tests inside one container run serially by design (`postgres.Restore()` needs exclusive access); parallelism comes from the version matrix only. `make test-e2e` uses `-count=1` (cached E2E pass is a lie).

**Invariants**

Every L3 scenario ends with `AssertInvariants`, which checks the properties no
individual scenario was looking for: no duplicate `(series_id, ts)`, no negative
rates, no orphaned `instance_id`, no `cluster_id_changed` event, per-instance
series count within budget, and no unexpected `pglens_check_error_total`. The
last two read the server's own `/metrics`; the parsing and assertions behind
them live in `test/harness/metrics.go` with no build tag, so `make test` covers
them.

Goroutine leaks are asserted in-process instead: `internal/leaktest` snapshots
the live goroutines, and every component with a `Start`/`Stop` pair has a
lifecycle test that proves `Stop` actually stops it.

## Troubleshooting

**No data appearing in the API**

First, run the diagnostic check:
```sh
./bin/pglens-agent check --dsn postgres://pglens:password@host:5432/postgres
```

If the check exits 0 and all mandatory checks show `enabled`, the target is configured correctly. The issue is either:
1. Agent not running — verify container is up (`docker ps`) or systemd service is active (`systemctl status pglens-agent`)
2. Agent not connecting to server — check network connectivity and `PGLENS_SERVER_URL`
3. Token mismatch — ensure `PGLENS_BOOTSTRAP_TOKEN` on agent matches the server's token
4. Server not accepting pushes — check server logs for errors on `/api/v1/push`

**`permission denied` on `pg_control_system()`**

This error means `EXECUTE` on the function has been revoked from `PUBLIC` and not granted to the monitoring role. `pg_monitor` does not cover it, so grant it explicitly. As superuser on the target:

```sql
GRANT EXECUTE ON FUNCTION pg_control_system() TO pglens;
GRANT EXECUTE ON FUNCTION pg_control_checkpoint() TO pglens;
```

Or re-run the setup script:
```sh
export PGLENS_DSN='postgres://postgres@<target-host>/postgres'
export PGLENS_MONITORING_PASSWORD='<password>'
psql "$PGLENS_DSN" -v pglens_password="$PGLENS_MONITORING_PASSWORD" \
  -v dbname=postgres -f deploy/sql/monitoring_user.sql
```

Until the grant is in place, the agent falls back to `cluster_name` for cluster identity, and a failover can split the cluster into two in the UI.

**Agent reports `revoked` and stops scheduled collection**

The agent has been explicitly revoked in the server. Check the database:

```sql
SELECT agent_id, revoked_at FROM agents WHERE revoked_at IS NOT NULL;
```

To re-enroll:
```sql
UPDATE agents SET revoked_at = NULL WHERE agent_id = '...';
```

After the update, the agent's next accepted push (about one push interval, ~15 seconds) sets its health back to `ok` and sends the records it still holds. Its scheduled checks (activity, locks, `pg_stat_statements` and the rest) do not come back with it: the scheduler stops once, when the agent sees the revocation, and nothing starts it again in the same process. Restart the agent with an accepted token to resume them. Keep the agent running until then, because its logs and health check show the `revoked` state. ASH sampling and host collection are not stopped by a revocation.

**Ingest returns HTTP 400 for an unsupported protocol**

A response such as `{"error":"unsupported protocol_version 3, supported range 1-2"}` comes from a server that predates protocol version 3 and means the agent is newer than that server. Upgrade the server first, then retry the agent.

**Databases missing or showing `skip_reason=db_budget`**

By default, the agent monitors the 10 most active databases per instance (measured by `xact_commit`). If you have more databases:

Option 1: Increase the budget in the config:
```yaml
targets:
  - name: my-target
    databases:
      max: 20                    # raise from default 10
```

Option 2: Monitor specific databases only:
```yaml
targets:
  - name: my-target
    databases:
      include: ["^app_.*", "^analytics_.*"]  # only these databases
```

Run `pglens-agent check --dsn <dsn>` to see which databases the default selection monitors and which it excludes or skips; a target's `databases` block can change that choice.

The agent reads its databases again every 30 seconds, and the budget ranks
them by commits at each read. A database it collects stays collected while it
exists, even when it drops out of the busiest ten, so a swap in the ranking
does not restart its checks. A database created afterwards is collected at the
next read that finds a free slot, within `databases.max`; until then it is
reported with `skip_reason=discovered_after_start`, or `db_budget` once every
slot is held.

**No statements in Query Inspector**

The `stat_statements` check needs the `pg_stat_statements` module in
`shared_preload_libraries` and the extension created (`CREATE EXTENSION
pg_stat_statements`) in at least one database: the one the agent's DSN names,
or any monitored database. The statistics cover every database, so the agent
reads a database without the view through one that has it. It looks again
every 30 seconds, so an extension created later is picked up without a
restart. While the check is skipped, Query Inspector says so and gives the
agent's reason.

**Buffer filling / `agent_buffer_bytes` metric keeps growing**

The agent's disk buffer grows when samples cannot be delivered to the server. Check:

1. Server connectivity:
   ```sh
   curl -s http://server:8080/healthz
   ```
   If this fails, the agent cannot reach the server.

2. Agent configuration:
   ```sh
   # Verify the URL
   grep PGLENS_SERVER_URL /path/to/config
   # Verify the token is correct
   curl -s -H "Authorization: Bearer <token>" http://server:8080/healthz
   ```

3. Firewall/network:
   - Agent container: check DNS resolution and network connectivity to server
   - Binary deployment: check firewall rules and routing

After the server becomes reachable, the buffer is replayed automatically, in order. Delivery is at least once: a record sent twice is absorbed by the server's dedup index. Buffer overflow after 512 MiB deletes the oldest (least recent) segments, and those samples are counted as dropped. Some losses are not counted; Known limits describes the ones documented so far.

**Agent container restarting or marked as down**

1. Check the logs:
   ```sh
   docker logs pglens-agent      # last 100 lines
   docker logs -f pglens-agent   # follow logs
   ```

2. Check the health endpoint:
   ```sh
   curl -s localhost:9187/healthz | jq .
   ```
   Health returns 503 in the `revoked`, `unauthorized`, or `incompatible` states. Otherwise it returns 200 with buffer stats and clock skew, also in the `unreachable` state: the last push failed on the network, or the server answered with an error or asked to come back later (5xx, 408, 425, 429), and the agent keeps the data in its buffer.

3. Verify the persistent volume is mounted:
   ```sh
   docker inspect pglens-agent | grep -A 5 Mounts
   # Look for: "Source": "agent-data", "Destination": "/var/lib/pglens"
   ```
   If the volume is missing, every restart will duplicate the instance.

**Multiple instances with same `addr:port` appearing**

The agent did not persist its identity across a restart. Verify:

1. The persistent volume is mounted:
   ```sh
   docker run -v agent-data:/var/lib/pglens ...     # correct
   docker run --rm ...                              # wrong: no persistence
   ```

2. The volume is not being wiped:
   ```sh
   docker volume inspect agent-data
   # Check "Mountpoint" exists on disk
   ```

3. Run the check to see the warning:
   ```sh
   ./bin/pglens-agent check --dsn <dsn>
   # Should show: "identity path /var/lib/pglens is not on a persistent mount"
   ```

To fix: mount the persistent volume and restart. Old duplicate instances will age out (last_seen more than 90 seconds old) and trigger `agent_down` events.

## Known limits

The authoritative, numbered list is [docs/LIMITS.md](docs/LIMITS.md). The
following is a short operational summary.

The server accepts agents speaking protocol versions 1 to 3. An agent newer than
the server is rejected, so upgrade the server before upgrading agents.

**Agent:**
- **No token rotation or mTLS** — the bootstrap token is a shared secret; revocation only (no key rotation, no mutual TLS, no approval queue, single-tenant)
- **A process kill can tear the record being written, and an OS crash can lose recent samples** — a kill (SIGKILL) does not discard records already written, because the kernel keeps them, but a kill during a write can leave a torn record at the tail of the current segment. That record is not delivered and is not counted as dropped. Samples are fsynced only at segment roll (every ~8 MiB), not per record, so an operating-system crash or power loss can lose everything written since the last roll. The trade-off is necessary: per-record fsync would make monitoring overhead unacceptable for busy instances. An ordinary stop (SIGTERM) does not lose them: the agent writes the results of the current push interval to the buffer and ends within the 10 seconds `docker stop` allows, even when a target no longer answers. Only the activity samples of the current 10-second window, and the results of a target that does not answer, are left out.
- **Maximum 10 databases per instance by default** — if you have more databases, increase `targets[].databases.max` in the config or use the `include` filter. Unmonitored databases are reported with `skip_reason=db_budget` to make this visible (not a silent degradation).
- **Oversized envelopes (>32 MiB) are dropped** — the agent does not split envelopes. The server answers 413, the agent drops that envelope instead of retrying it forever, and the drop is counted into `pglens_samples_dropped_rate`, the metric behind the `agent_buffer_full` alert rule. A gzipped envelope that expands past 256 MiB is rejected the same way, and is additionally visible server-side as `pglens_ingest_rejected_total{reason="decompressed_too_large"}`.

- **Buffer retention drops are labelled, not silent** — records rolled off by the disk buffer's size or age policy are counted per reason (`size_limit`, `age_limit`) in the buffer's own stats, reported as `buffer_stats.dropped` on `/healthz`, and folded into `pglens_samples_dropped_rate`. Records the buffer cannot read back, such as a torn write from a crash, are not in these counts; see the unclean shutdown limit above.

**Deployment:**
- **An agent container without a persistent volume duplicates its instances on restart** — `/var/lib/pglens` must be a persistent volume (not ephemeral). Without it, every container restart creates a new instance ID, causing `duplicate_instance_suspected` events and fragmenting instance history. The compose file and systemd unit handle this correctly; Docker `--rm` breaks it.
- **Host metrics are local-only** — they are attached only to targets declared or inferred as local to the agent. Remote targets report host metrics as unavailable, never as zero. In a container with a memory limit, the reported total is the cgroup limit rather than the machine's memory. Per-device IOPS, disk latency and network metrics are not collected.

**Server and replication:**
- PostgreSQL 13 to 19 only; on 13, tier 1 uses the `pglens_read_all_data` stand-in role (no `pg_read_all_data`), and ASH and locks have no query_id or waitstart
- Only streaming replication is supported; logical, Patroni, and Aurora topologies are not detected
- Raw retention is 30 days by default (bloat estimates 90 days), settable per metrics family from 3 days (8 for bloat estimates) to 365 days in Settings → Data retention; hourly rollups of metrics, statements and ASH keep 730 days by default (31 to 1825, see [Retention and rollups](#retention-and-rollups)); compression after 48h (`buffer 6h < sample_age 12h < compress_after 48h`). Events, unseen query texts, alert history and resolved findings are purged after a fixed 90 days; see [limit 14](docs/LIMITS.md#14-history-is-deleted-by-retention-policies-and-fixed-purges)
- **Every in-memory structure has a fixed ceiling and drops data past it** — 32 MiB per push on the wire and 256 MiB after gzip, 64 KiB of request headers, 2-minute read/write/idle timeouts, delta and topology state evicted one hour after an instance's last sample, and at most 4 096 live sessions. None of these are configurable; see [limit 13](docs/LIMITS.md#13-every-in-memory-structure-is-bounded-and-a-bound-that-trips-drops-data) for what each one trades away.

**Contention:**
- The lock view is sampled every 10 seconds, not live; a shorter episode shows only as a [captured incident](#captured-incidents), and only when it lasts 500 ms or more
- Query text in a lock tree is truncated to 2 048 bytes
- Query text from `pg_stat_statements` and the lock view is withheld in the agent, before it is sent, when it shows any sign of a credential: the word `password` (which covers `PASSWORD`, `sslpassword` and a `password` column), `passwd`, `secret` (which covers `oauth_client_secret`) or `UESCAPE` anywhere in the text, comments included, even split by quotes, `||` or blanks; a `postgres://` or `postgresql://` URI, even built from pieces; or either spelled with the backslash escapes of an `E''` or `U&''` string. The text is replaced whole by `[redacted]`; the statement's metrics are kept. The text is not parsed for the value alone, because every reading of PostgreSQL's quoting rules short of the server's own left part of a secret in some shape. The cost is that a statement that only names a password, such as `UPDATE users SET password = $1`, loses its text too. A session text that reached `track_activity_query_size` is withheld whole, because the server's cut may have dropped the sign. A statement text over 16 KiB in `pg_stat_statements` is not sent; a lock-view text is cut to 2 048 bytes after this check. A credential with no sign in the text is not recognised, such as a function argument (`crypt('x', ...)`), a value matched to a password column by position (`INSERT ... VALUES`), or a value computed at run time (`decode(...)`, `chr(...)`). Store migrations 0020 and 0021 remove the texts, plans and command errors stored with such a sign before these rules.
- Deadlocks are reported as a counter, a rate and [captured incidents](#captured-incidents). PostgreSQL resolves a deadlock after `deadlock_timeout` (1 second by default), so a cycle can end before a reading sees it: the incident is then rebuilt from the sessions seen waiting and may miss one. With the [log reader](#postgresql-logs) on, the server's own deadlock report is kept too

**Space and maintenance:**
- Bloat is a statistical estimate, not a measurement; exact figures require `pgstattuple` on demand where already installed
- Exact bloat commands require a pre-installed `pgstattuple` extension; pglens never creates it automatically
- Plan history holds the plans requested with `explain` and, only with the log reader on and `auto_explain` loaded on the target, the plans PostgreSQL logs; pglens never runs an `EXPLAIN` on its own
- Normalized query placeholders can make a plan less representative for parameter-sensitive workloads; inspect the returned hash and metadata
- Relations under 1 MiB, never-analysed relations, and tables with a column the monitoring role cannot read in `pg_stats` (usually every table at T0) are not estimated; of the indexes, only btree ones that are valid, not partial and without expressions are
- Only the top-N relations per database are listed; the rest are counted as truncated
- The agent re-reads its databases and whether `pg_stat_statements` is readable every 30 seconds; a database or extension created later is picked up at the next read, and a new database waits for a free slot within `databases.max`

**Configuration and durability:**
- `archive_command` facts retain only the first token and redact remaining arguments because they may contain credentials
- I/O timing is zero unless `track_io_timing` is enabled; `pg_io_timing_enabled` reports which case applies
- `pg_stat_io` and the `io` check are unavailable below PostgreSQL 16
- Archiver metrics report whether WAL archiving is working; pglens does not verify restoreability and does not integrate with pgBackRest, Barman or WAL-G

**Wait-event analysis (ASH):**
- **Statistical sampling, not exact tracing.** ASH samples once per second, not continuously. Queries shorter than approximately 1 second are under-represented in results. This is the same fundamental trade-off made by Oracle ASH and AWS Performance Insights — acceptable for identifying where the database spends time over hours or days, not suitable for microsecond-level analysis.
- **Fewer than 60 sampling ticks is not statistically meaningful.** When a requested time range contains fewer than 60 sampling ticks (the agent samples once per second, and each tick yields one sample per non-idle backend), the API response includes a `warning` field to alert you that results may be unreliable. This is a built-in guard against drawing conclusions from too-small a sample set.
- **At most 100 distinct wait keys per 10-second window.** When more than 100 unique combinations of database, wait event, state, query and the text dimensions appear in a single 10-second window, the top 99 by sample count are kept individually and the remainder is folded into an `other` bucket. The total sample count is always conserved exactly (never underestimated), making this a safe operation for producing aggregate statistics.

**Web interface:**
- **One shared password, no user accounts or roles.** Browser and API sessions use the deployment's shared `PGLENS_UI_PASSWORD`; the interface does not provide per-user identity, roles, or a per-user audit trail.
- **Sessions are lost on restart.** Operators must sign in again after the server restarts; the session is not a durable credential.
- **No pooler view.** pglens does not display pooler queues, pool sizes, or pooler health; inspect a pooler separately when one sits in front of PostgreSQL.
- **Polling bounds freshness.** The interface refreshes on a polling cadence rather than a streaming connection, so displayed data can be as old as the applicable poll interval and storage delay.
- **Responsive minimum only.** The interface is designed for desktop operations and has no dedicated mobile layout beyond a responsive minimum.

**Plan 007 features:**
- **sqlcommenter tags need the end of the statement.** `pg_stat_activity` keeps the first `track_activity_query_size` bytes (1024 by default); a longer statement loses its tags and counts as untagged.
- **Hourly rollups keep fewer dimensions.** Ranges served from rollups cannot group wait events by `usename`, `client_addr`, `application_name`, `service` or `endpoint` (400).
- **Log delivery is at most once.** Lines read just before an agent crash, and not yet pushed, are lost; the first run starts at the end of the current file.
- **Per-process I/O needs permission.** `/proc/<pid>/io` is readable only by the PostgreSQL operating-system user or root; the agent must share PostgreSQL's PID namespace, or the processes are skipped.
- **Hints need `pg_hint_plan` loaded.** pglens never loads it; a workbook hint has no `*` and no `Set` hint (use the settings instead).
- **Reference scenario.** `test/parity` runs on a single local PostgreSQL, not an HA lab; the multixact rule's threshold crossing is proved by unit tests only, because the advisor override route has no threshold.

## Contributing

Build, lint, and test commands are documented above. Before opening a change,
read [CONTRIBUTING.md](CONTRIBUTING.md) and keep the implementation, tests, and
operator documentation in sync.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
