import type { CaptionEntry } from '../captionCatalog'

/** Captions of the queries route group (D30); rules in the plan, phase 17. */
export const queriesCaptions = {
  'queries.statements-section': {
    what: 'pg_stat_statements rows of this instance, ranked by the chosen measure and cut to the top 50.',
    source:
      'Server statements endpoint over metrics_statements, written by the stat_statements check from pg_stat_statements; one row per queryid and database, ranked and limited on the server.',
    unit: 'Statements; each row carries calls, milliseconds, rows, blocks and bytes.',
    window: 'Selected time range.',
    howToRead:
      'PostgreSQL evicts entries beyond pg_stat_statements.max, so a statement can appear and disappear between ranges. The search box matches query text, queryid or database over the whole range.',
  },
  'queries.statements-table': {
    what: 'Per-statement totals over the selected range: calls, execution time, rows, cache hit ratio, WAL written and temporary blocks written.',
    source:
      'Server statements endpoint: calls, time, rows, shared block hits and reads, WAL and temporary blocks are rates summed over the range; shares and ratios are computed in the browser.',
    unit: 'Calls, milliseconds, rows, percent, bytes.',
    window: 'Selected time range.',
    howToRead:
      'Mean time is total time divided by calls. Share of listed time is a statement total time over the total time of the listed rows. Cache hit ratio is shared block hits over hits plus reads. Temporary bytes/call is temporary blocks written, 8192 bytes each, divided by calls. The column sort buttons reorder the loaded rows only.',
  },
  'queries.ranking': {
    what: 'The measure the server ranks statements by before keeping the top 50; the column sort buttons only reorder the rows already loaded.',
    source:
      'Server statements endpoint order_by parameter: total_exec_time, mean_exec_time, calls, rows, shared_blks_read, temp_blks_written or wal_bytes, summed over the range.',
    unit: 'Measure (milliseconds, calls, rows, blocks or bytes), highest first.',
    window: 'Selected time range.',
  },
  'slow.slowest-mean': {
    what: 'Highest mean execution time per call among the ranked statements.',
    source:
      'Maximum, over the listed statements, of total execution time divided by calls, from the server statements endpoint over metrics_statements.',
    unit: 'Milliseconds, shown in the largest fitting unit.',
    window: 'Selected time range.',
    howToRead:
      'Only the statements loaded by the page are compared; with the Total time ranking a slower statement may be outside the list.',
  },
  'slow.total-time': {
    what: 'Execution time summed over all ranked statements, not over the whole server.',
    source:
      'Sum of each listed statement total execution time (pg_stat_statements.total_exec_time, stored as a rate and multiplied by sample seconds; estimated with 60 s when a sample has no duration).',
    unit: 'Milliseconds, shown in the largest fitting unit.',
    window: 'Selected time range.',
  },
  'slow.calls': {
    what: 'Number of calls summed over the ranked statements.',
    source:
      'Sum of each listed statement calls (pg_stat_statements.calls, stored as a rate and multiplied by sample seconds; estimated with 60 s when a sample has no duration).',
    unit: 'Calls.',
    window: 'Selected time range.',
  },
  'slow.statements-ranked': {
    what: 'Number of statements the page loaded and ranked, up to 200.',
    source:
      'Count of the rows returned by the server statements endpoint, requested with a limit of 200.',
    unit: 'Statements.',
    window: 'Selected time range.',
    howToRead:
      'At 200 the list is cut at the page limit. When the agent kept only its top-N budget for this window (checks.stat_statements.top_n), some statements may be missing.',
  },
  'slow.table': {
    what: 'Statements ranked by mean time per call or by total time, with their calls, mean time, total time and share of the listed time.',
    source:
      'Server statements endpoint over metrics_statements; Share of listed time is computed in the browser as a statement total time over the total of the ranked statements.',
    unit: 'Calls, milliseconds, percent.',
    window: 'Selected time range.',
    howToRead:
      'Rank 1 has the highest value of the chosen ranking. The share is relative to the listed statements, not to all database time. Open a query to run EXPLAIN and see its plan history.',
  },
  'slow.rank-by': {
    what: 'Chooses whether statements are ranked by mean time per call or by total time.',
    source:
      'Server statements endpoint order_by: mean_exec_time (total time divided by calls) or total_exec_time.',
    unit: 'Milliseconds, highest first.',
    window: 'Selected time range.',
  },
  'queries.detail-mean-time': {
    what: 'Average execution time of one call of this statement.',
    source:
      'Total execution time divided by calls for this queryid and database, from the server statements endpoint over metrics_statements.',
    unit: 'Milliseconds, shown in the largest fitting unit.',
    window: 'Selected time range.',
  },
  'queries.detail-total-time': {
    what: 'Execution time of all calls of this statement.',
    source:
      'pg_stat_statements.total_exec_time for this queryid and database, stored as a rate and summed over the range by the server statements endpoint.',
    unit: 'Milliseconds, shown in the largest fitting unit.',
    window: 'Selected time range.',
  },
  'queries.detail-calls': {
    what: 'Number of times this statement ran.',
    source:
      'pg_stat_statements.calls for this queryid and database, stored as a rate and summed over the range by the server statements endpoint.',
    unit: 'Calls.',
    window: 'Selected time range.',
  },
  'queries.detail-rows-per-call': {
    what: 'Rows returned or affected per call of this statement, rounded to one decimal.',
    source:
      'pg_stat_statements.rows divided by calls for this queryid and database, from the server statements endpoint.',
    unit: 'Rows per call.',
    window: 'Selected time range.',
  },
  'queries.detail-cache-hit-ratio': {
    what: 'Share of the shared blocks this statement accessed that were found in shared buffers.',
    source:
      'pg_stat_statements.shared_blks_hit divided by shared_blks_hit plus shared_blks_read, computed in the browser from the server statements endpoint.',
    unit: '%',
    window: 'Selected time range.',
    howToRead:
      'Reads that miss shared buffers may still come from the operating system cache, so a lower ratio is not always disk I/O.',
  },
  'queries.detail-wal': {
    what: 'Write-ahead log generated by all calls of this statement.',
    source:
      'pg_stat_statements.wal_bytes for this queryid and database, stored as a rate and summed over the range by the server statements endpoint.',
    unit: 'Bytes.',
    window: 'Selected time range.',
  },
  'findings.list': {
    what: 'Problems found by the advisor rules on the collected statistics, one row per finding with its severity, state and evidence.',
    source:
      'Server findings endpoint: rows of the findings table written by the advisor engine after each rule evaluation; open and degraded findings come first, at most 1000.',
    unit: 'Findings.',
    window: 'State at the latest advisor evaluation of each rule.',
    howToRead:
      'Open: the rule condition held at its last evaluation. Degraded: the rule could not be evaluated, which is not a healthy result. Muted: silenced until its expiry. Resolved: the condition has cleared. Findings come from collected statistics, not query plans; index recommendations are candidates for review, not automatic changes.',
  },
  'findings.summary': {
    what: 'Counts of open findings per severity and of findings whose rule could not be evaluated; each button filters the list.',
    source:
      'Counted in the browser from every finding the server returned for the current search, before the state, scope, cluster and instance filters.',
    unit: 'Findings.',
    window: 'Latest advisor evaluation.',
    howToRead:
      'Muted and resolved findings are not counted. Rules not evaluated counts degraded findings, not rules.',
  },
  'findings.filter-state': {
    what: 'Shows findings in one state; the default lists open and degraded ones and hides muted and resolved ones.',
    source:
      'findings.state, set by the advisor engine and by mute actions, filtered in the browser.',
    unit: 'Findings.',
    window: 'State at the latest advisor evaluation.',
    howToRead:
      'Degraded means the rule could not run, for lack of a permission tier or an input. A muted finding returns to open when the mute expires and the condition still holds.',
  },
  'findings.filter-severity': {
    what: 'Shows findings of one severity, critical, warning or info, as set by the advisor rule that raised them.',
    source:
      'Rule severity declared in the advisor registry (internal/advisor) and stored in findings.severity, filtered in the browser.',
    unit: 'Findings.',
    window: 'State at the latest advisor evaluation.',
  },
  'findings.filter-scope': {
    what: 'Shows findings whose rule judges a whole cluster or a single instance.',
    source:
      'findings.scope, set by the advisor rule that raised the finding, filtered in the browser.',
    unit: 'Findings.',
    window: 'State at the latest advisor evaluation.',
    howToRead:
      'Findings on a database or a table have their own scope and show only under All scopes.',
  },
  'findings.rule-catalogue': {
    what: 'Every advisor rule with its severity, scope, inputs and permission tier, and how many targets it currently flags or cannot evaluate.',
    source:
      'Server advisor rules endpoint, the rule registry in internal/advisor; the firing and cannot-evaluate counts are computed in the browser from the findings table.',
    unit: 'Rules; counts in targets.',
    window: 'Registry as built; counts at the latest advisor evaluation.',
    howToRead:
      'A disabled rule is not evaluated, so its counts stay at zero. Rules are enabled or disabled in Settings, Advisor rules.',
  },
  'findings.rule-catalogue-table': {
    what: 'One row per advisor rule: severity, scope, needed inputs, minimum permission tier, and the targets with an open or degraded finding.',
    source:
      'Server advisor rules endpoint for the rule columns; the counts are distinct targets in the findings the page loaded, at most 1000.',
    unit: 'Rules; counts in targets.',
    window: 'Registry as built; counts at the latest advisor evaluation.',
    howToRead:
      'Firing instances counts distinct targets with an open finding of the rule, instances for instance rules and clusters for cluster rules. Cannot evaluate counts targets whose finding is degraded.',
  },
  'findings.catalogue-tier': {
    what: 'Shows the rules that run at or below the chosen permission tier of the monitoring role.',
    source:
      'Rule minimum tier from the advisor registry: T0 pg_monitor and pg_control_system(), T1 adds pg_read_all_data, T2 adds pg_signal_backend (internal/pgtype/role.go).',
    unit: 'Permission tier, T0 to T2.',
    window: 'Registry as built.',
    howToRead:
      'On an instance whose tier is lower than the rule minimum, the rule reports a degraded finding instead of being evaluated.',
  },
  'queries.explain-panel': {
    what: 'How PostgreSQL runs this statement: the operations it chooses, the rows each handles and where time and cost go.',
    source:
      'The agent runs EXPLAIN on the monitored database for this query id, in a read-only transaction, and returns the plan; the server keeps it in the plan history.',
    unit: 'plan operations',
    window: 'One plan per request; it describes the database at the moment of the request.',
    howToRead:
      'Plan only needs tier T1 and runs nothing: its figures are the planner estimates. Plan with ANALYZE needs T2 and allow_explain_analyze on the agent: it runs the statement, rolled back afterwards, and measures real times and rows.',
  },
  'queries.explain-params': {
    what: 'Values for the $1…$n pg_stat_statements put in place of the constants; ANALYZE needs them to run the statement.',
    source:
      'You type them; the agent binds them as parameters and never writes them into the statement. Left empty, the agent takes a recent execution from pg_stat_activity.',
    unit: 'one value per placeholder',
    window: 'Used for the next request only.',
    howToRead:
      'Fill all of them or none. Type each value as in SQL without quotes; tick NULL for SQL NULL. Plan only without values gives a generic plan; before PostgreSQL 16 the plan of a recent execution, when one is visible.',
  },
  'queries.plan-tree': {
    what: 'The plan as a tree of operations, with rows, loops and the time or cost each one adds without its children.',
    source:
      'The EXPLAIN output the agent returned. Time and rows are totals over all loops; buffers are 8 kB pages, cached or read from disk.',
    unit: 'ms, rows, planner cost units, bytes',
    window: 'One execution, or the planner estimate when ANALYZE did not run.',
    howToRead:
      'Start from What to look at, then the widest bar: the operation where the time goes. A ×N badge marks a row estimate N times off, a sign of stale statistics. Text gives the plan as psql prints it.',
  },
  'queries.plan-history': {
    what: 'Every plan requested for this statement, newest first, with its shape: select one to read it, two to compare them.',
    source:
      'Server plans endpoint over the query_plans table, filled by the plans requested above and by auto_explain plans the agent reads from the log; the 20 newest for this query id.',
    unit: 'plans',
    window: 'Every request kept by the server, newest first, at most 20 shown.',
    howToRead:
      'The shape is a fingerprint of operations, tables, indexes and conditions, not of costs or times. A new shape means PostgreSQL now runs the statement another way: after an index, statistics or parameter change.',
  },
  'queries.plan-captures': {
    what: 'One row per captured plan: when, which kind, its shape, cost, time and rows, and the top operation.',
    source: 'The plans stored by the server for this query id, newest first.',
    unit: 'plans; cost in planner units, time in ms',
    window: 'The 20 newest captures.',
    howToRead:
      'New shape marks a capture whose shape differs from the capture before it. Compare an EXPLAIN with an EXPLAIN by cost and an ANALYZE with an ANALYZE by time.',
  },
  'queries.plan-samples': {
    what: 'The executions of the selected plan that auto_explain logged, newest first.',
    source:
      'Server plan samples endpoint over the plan_samples table, filled by the agent log reader (checks.logs).',
    unit: 'executions; duration in ms',
    window: 'The last seven days, at most 200 samples; kept 30 days.',
    howToRead:
      'Each row is one logged run of this plan. Measured means auto_explain.log_analyze was on. Parameters stay hidden until you ask for them.',
  },
  'queries.plan-sample-rows': {
    what: 'One row per logged execution: when it ran, how long it took, whether it was measured, its parameters.',
    source: 'The plan samples stored by the server for this plan shape.',
    unit: 'executions; duration in ms',
    window: 'The last seven days, at most 200 samples.',
    howToRead:
      'Compare durations over time for one shape. Not stored means the agent did not ship parameters (checks.logs.plan_parameters off) or they may hold a credential.',
  },
  'queries.plan-stats': {
    what: 'Per plan of this statement: executions logged by auto_explain, average and p95 duration, first and last seen, and when the plan changed.',
    source: 'The plan samples stored by the server, grouped by plan.',
    unit: 'executions; duration in ms',
    window: 'The last seven days.',
    howToRead:
      'Plans are identified by their structure hash. A change line marks a logged execution whose plan differs from the previous one. Tick two plans to compare them.',
  },
  'queries.plan-stats-rows': {
    what: 'One row per plan: executions, average, p95, first and last seen.',
    source: 'The plan samples stored by the server.',
    unit: 'executions; duration in ms',
    window: 'The last seven days.',
    howToRead:
      'A plan whose body was not captured has samples but no stored tree, so it cannot be compared.',
  },
  'queries.plan-stats-compare': {
    what: 'The logged executions of the two compared plans, side by side.',
    source: 'The plan samples stored by the server.',
    unit: 'executions; duration in ms',
    window: 'The last seven days.',
    howToRead:
      'A lower average and p95 after a change means the new plan is faster for this workload.',
  },
  'queries.workbook-variants': {
    what: 'The variants of one statement side by side: what each changes, its status, cost, times and ratio to the Baseline.',
    source:
      'The workbook stored by the server; each run is an EXPLAIN command the agent ran in a read-only transaction.',
    unit: 'cost in planner units, time in ms, ratios against the Baseline',
    window: 'The last run of each variant.',
    howToRead:
      'A ratio below 1× means the variant is cheaper or faster than the Baseline. Editing a variant clears its result.',
  },
  'queries.plan-comparison': {
    what: 'The operations of two captured plans side by side, matched by their place in the tree, with what changed.',
    source:
      'The two plans selected in the plan history: operation, object, conditions, cost, rows and time of each.',
    unit: 'plan operations; cost in planner units, time in ms',
    window: 'The two stored plans, as captured.',
    howToRead:
      'Changed marks a different operation, object or condition at the same place; Added and Removed exist in one plan only. Figures show older → newer.',
  },
  'findings.table': {
    what: 'One row per advisor finding: severity, what was found, the statement or object it is about, and when it was last seen.',
    source:
      'Server findings endpoint over the findings table written by the advisor engine, with the statement text kept by the server; rule sentences come from the rule catalogue.',
    unit: 'findings',
    window:
      'The findings matching the filters above, at most 1000; last seen in the console time zone.',
    howToRead:
      'A state other than open shows under the severity. Open a row for the full statement, what to do, the SQL to verify it on the database and the evidence.',
  },
  'findings.verify': {
    what: 'The steps and the read-only SQL that show on the database what the finding reports, to check it yourself.',
    source:
      'Built by the console from the rule and the finding: database, object, statement id and threshold. Nothing runs from here.',
    unit: 'steps and one SQL script',
    window: 'Run it now: it reads the current statistics, not the moment of the finding.',
    howToRead:
      'Connect to the database named in step 1 and run the script. It runs in a read-only transaction that is rolled back, so it changes nothing. Compare its numbers with the evidence below.',
  },
  'queries.compare-table': {
    what: 'Each statement in period A and in period B, with the change and the ratio B / A of the chosen measure.',
    source:
      'pg_stat_statements samples summed over each period as in the statement list, divided by the period length in seconds.',
    unit: 'the chosen measure per second; mean time in ms per call',
    window: 'Period B is the page range; period A comes from the chosen preset or custom range.',
    howToRead:
      'New: seen in B only; gone: seen in A only. A ratio of ×2.0 or more is marked. Periods of different length compare fairly because values are per second.',
  },
} as const satisfies Record<string, CaptionEntry>
