<!-- plan-execute-verify:onboarding:begin -->
# Repository onboarding

> Context snapshot, not an execution plan, live progress board, or audit verdict.
> Recheck current sources and read the selected STATE.md/ledger before resuming.

## Observation and coverage
- Observed: 2026-11-04, sandbox local time; inspector: agent-2 session on claude-sonnet-5-5 (no strong-supervisor review; interpretations are unreviewed).
- Repository/worktree: `/mnt/fabio/dati/Git/SperimentazioniAI/postgres-analyze`; branch: `feat/index-analysis`; HEAD: `95d21170715456897762f2d5ce3350f7050b7771` (`wip(readiness): agent_flags fact kind ...`, PEV-Result: wip, unit 14.1).
- Relevant pre-existing changes: `internal/webui/dist/index.html` modified (build artefact; plan 005 forbids staging or discarding it); `.claude/` untracked (never commit). Ownership of both: user/tooling.
- Focus: repository-wide orientation; plan 005 is the only plan with OPEN work.
- Inspected: README.md head, AGENTS.md, go.mod head, Makefile target names, `web/package.json`, `cmd/`, `internal/`, STATE.md of plans 001–005 (005 §1, §3, §5, §6 and board rows), phase_15.md 14.1, git log/status.
- Not inspected / unavailable: source bodies of `internal/**` and `web/src/**`; plans 001–004 beyond their STATE headers; `verify/` reports; no tests, builds or gates run. tokensave index not queried or synced (read-only).
- Inspection checkpoint: complete for stated coverage.

## Purpose and source map
Documented (README.md): pglens = self-hostable monitoring for PostgreSQL fleets, focused on replication and wait-event analysis (ASH). Agent scrapes instances through a version- and permission-aware check registry; server ingests a versioned JSON envelope into TimescaleDB; `pglens-server` also serves the embedded web console (Fleet, Cluster, Instance, Wait-event analysis, Queries, Locks, Advisor, Alerts, Settings, Index analysis). Alpha releases; product limits in `docs/LIMITS.md`.

| Component / entrypoint | Responsibility / principal flow | Source path and symbol |
|------------------------|---------------------------------|------------------------|
| Agent | scrape, check scheduling, ASH, host loop, wire emission | `cmd/pglens-agent/{main,run,schedule,ash,host_loop}.go`, `internal/agent`, `internal/check`, `internal/ash`, `internal/host` |
| Server | ingest, API, staleness, alerts, notification channels | `cmd/pglens-server/{main,channels}.go`, `internal/server`, `internal/store`, `internal/alert` |
| Wire format | versioned envelope and fact-kind registry | `internal/wire/{envelope,factkinds}.go` |
| Advisor | rule engine over snapshots, unused-index window | `internal/advisor` (`engine.go`, `rules_*.go`, `window.go`) |
| Web console | React 19 + Vite 8 + TanStack Query, ECharts; embedded via `internal/webui` | `web/src`, `internal/webui/dist/index.html` (generated) |
| API contract | OpenAPI → `web/src/api/generated.ts`, `docs/api.md` | `api/openapi.yaml` |
| Deploy | Dockerfiles, compose, systemd, SQL role scripts | `Dockerfile.{agent,server}`, `deploy/` |
| Tests | Go unit/integration (tag `integration`), e2e (tag `e2e`), workload, HA lab (planned) | `test/{pgtest,harness,e2e,scenario,workload}`, `web/e2e` (Playwright) |

### Source map update — 2026-11-21 (plan 007 ObservabilityParity, HEAD after unit 15.2 `c811300`)
Observed by the executing session (agent:opus); the sections below this one are the 2026-11-04 snapshot.

| Area | Source |
|------|--------|
| Log reader (agent check `logs`, classes, autovacuum lines, auto_explain plans) | `cmd/pglens-agent/logs.go`, `internal/pglog`, `internal/agent/config_logs.go` |
| sqlcommenter tags (`service`, `endpoint`, `trace_id`) | `internal/sqltag` |
| Per-process metrics (`host_process` fact) | `internal/wire/factkinds.go`, agent host loop, `internal/server` processes routes |
| Rollups (`rollupFor`) | `internal/server/rollup_route.go` |
| Index validation (`index_check`), workbook | `internal/command/types.go`, `internal/agent/exec_index_check.go`, `internal/server/api_workbooks.go` |
| Notification channels Teams, PagerDuty, email | `internal/alert/notify` |
| MCP server (`POST /mcp`, `PGLENS_MCP_ENABLED`) | `internal/mcp`, `internal/server/mcp_tools.go` |
| Reference scenario | `test/parity`, `web/e2e/parity.spec.ts` |

Migrations 0032–0044 (multixact rule, ASH dimensions, notification kinds, rollups, log events and alerts, plan samples, autovacuum runs, index validations, ASH service, metrics processes, workbooks, `instances.advisor_ran_at`). New routes: `/api/v1/{statements,ash}/compare`, `/api/v1/logs`, `/logs/classes`, `/plans/samples`, `/plans/stats`, `/autovacuum/runs`, `/autovacuum/summary`, `/instances/{id}/host/processes[/top]`, `/api/v1/workbooks*`, `POST /mcp`; full list in `docs/api.md`. Each plan's status lives only in its `STATE.md`.

## Stack, conventions and constraints
- Versions: Go module `github.com/manprint/pglens`, `go 1.27.4` (go.mod, exact patch on purpose); web: react 19.3.1, vite 8.3.5, vitest 5.0.5, @playwright/test 1.64.1, TypeScript 6 (package.json). Installed toolchain versions not checked.
- Instructions: `AGENTS.md` (Telegram `tgsend` notifications; `tgsend` is not installed, per plan 005 STATE §2); user global `/home/agent/.claude/CLAUDE.md`; no repo `CLAUDE.md` (see Uncertainty). Plan 005 STATE §2 has standing rules: no push, no branch switch/creation, local commits with `PEV-*` trailers and Opus 5.5 co-author line, never stage `internal/webui/dist/index.html`, never commit `.claude/`.
- Data/integrations: TimescaleDB store; wire envelope must stay compatible (old server must ignore unknown fact kinds, I-14); Google Chat webhook secret lives only in the stack `.env` (never in repo).
- Sensitive/generated areas: `internal/webui/dist/index.html` (generated by `make web-build`), `web/src/api/generated.ts` and `docs/api.md` (generated by `make web-gen-api api-docs`), `coverage.out`, `bin/`.

## Command inventory
| Purpose | Command and cwd | Setup and definition source | Evidence / execution status |
|---------|-----------------|-----------------------------|-----------------------------|
| Go build/vet/unit | `go build ./... && go vet ./... && go test ./internal/check ./internal/wire ./internal/server ./internal/agent` (root) | Go toolchain; plan 005 STATE §3 G-BASE | not run |
| Go full | `make fmt-check lint vet-tags test` (root) | Makefile | not run |
| Go integration | `go test -tags=integration -race -shuffle=on -timeout=15m -skip 'TestINTRO002|TestINTGIS001|TestINTEXT002' ./...` (root) | Docker, local images only (PG 15.19/18.6 alpine); G-GO-INT-ALL | not run |
| Web static/unit | `make web-typecheck web-lint`; `cd web && TZ=UTC pnpm exec vitest run` | pnpm via corepack; Makefile, `web/package.json` | not run |
| API regen | `cd web && pnpm run gen:api`; `make api-docs` | G-API | not run |
| UI e2e | `make web-build` then `go test -tags=e2e -timeout=40m -count=1 ./test/e2e/... -run 'UI'` | Docker, Playwright browsers | not run |
| Live checks | `deploy.sh` and Playwright against `http://127.0.0.1:9090` | stack dir `/home/agent/pglens-odoo-stack/` | stack directory absent on this host (see Uncertainty) |

Env var names only: `PGLENS_UI_BASE_URL`, `PGLENS_UI_PASSWORD`, `PGLENS_BOOTSTRAP_TOKEN`, `PGLENS_QA_ALLOW_STIMULUS`, `PGLENS_QA_ALLOW_LIFECYCLE`, `PGLENS_PG_VERSIONS`, `PGLENS_FIRSTRUN_LONG`, `PGLENS_GOOGLE_CHAT_WEBHOOK_URL` (secret, from stack `.env`).

## Work context — observed snapshot
- Discovered records: `docs/plans/001_plan-Foundations`, `002_plan-AnalysisBackend`, `003_plan-Frontend`, `004_plan-FullReview`, `005_plan-ConsoleInsights` (each with STATE.md). No `docs/plans/000_adhoc`.
- Plans 001–003: STATE.md records complete (001 audit V004 passed 2026-08-28; 002 V001 closed 2026-08-30; 003 COMPLETE 2026-09-02). Plan 004: STATE.md §1 records Status OPEN (2026-10-23, fix workflow running on lanes/branches that were not inspected); not the active branch's work.
- Selected focus: plan 005 (branch `feat/index-analysis` matches its STATE.md header).
- Recorded progress (`docs/plans/005_plan-ConsoleInsights/STATE.md` §1, §11): phases 0–3, 9–13 closed (last closure unit `P12:1`, commit 27beed1); sub-phase 14.1 OPEN attempt 1. Not started: 14.2, 14.3, 16.1–16.4, 4.1–4.5, 5.1, 15.4, 17.2, 17.3, 6.1–6.4, 7.0–7.5, 8.1, 8.2 (HA lab, final gates and T2 raise).
- Evidence inspected: HEAD commit `95d2117` touches `cmd/pglens-agent/run.go`, `internal/check/monitoring_role*`, `internal/wire/{envelope,factkinds,factkinds_test}.go`, STATE.md; matches STATE §6 description. `git status` matches STATE §1 "uncommitted only dist/index.html and .claude/".
- Current verification: not rerun. STATE §6 records at the checkpoint `go build`, `go vet`, `go test` of wire/check/cmd/pglens-agent ok; NOT verified: S1 facts, `knownChecks` (staleness.go), emitter tests in `run_test.go`, wire-compat test, RDYLBL-001 integration, TestINTRO001.
- Open work / owner: 14.1 S2 partial; STATE header shows state writer = previous executing session, ownership `active`; the HANDOFF in §6 (2026-10-31, user stop) suggests the session ended, but the release is not recorded — treat as possibly stale and apply the takeover rule (execution-contract §2) before any write.
- Saved execution scope: plan (whole 005), no selector, RUNNING. Defaults (§3): full-autonomous true, WIP commits on. Roster (§0 header, §3): agent-1/agent-2 Opus 5.5, agent-3 haiku-5-5; Sonnet excluded by user instruction, so the current Sonnet 5.5 session does not match the roster.
- STATE format: no `Format: pev-state` line → format 1; next operational run applies the migrations in execution-contract §8.
- Next eligible work: 14.1 (phase_15.md "14.1 Agent flags fact, evaluator, rules, endpoints, documentation"; re-open with fresh Opus implementer, brief from phase_15.md 14.1 because `scratchpad/brief-14.1.md` is gone).

## Uncertainty and handoff
| Question / discrepancy | Evidence / missing evidence | Impact and resolution owner |
|------------------------|-----------------------------|-----------------------------|
| Stack `/home/agent/pglens-odoo-stack/` and its containers are absent; `docker ps` shows no pglens/odoo containers | STATE §3 gates G-STACK/G-DEPLOY/G-VIS/G-QA and §6 "stack up" assume it | Live units (14.3, 16.4, 4.5, 5.1 live checks, 6.x, 7.x, 8.x) cannot run until restored from `/home/agent/odoo-backups/` (0.1 recorded a verified backup; not checked here); owner: user/supervisor |
| Current session runs Sonnet 5.5; plan roster and commit trailer require Opus 5.5 and say to stop if not | STATE §3 "Roster and delegation" | Executing here would violate the plan's standing instruction; user must switch to Opus 5.5 |
| Ownership still `active` in STATE header | §6 HANDOFF 2026-10-31 without a release line | Takeover rule check before resuming; owner: executing session |
| No project `CLAUDE.md` | root has `AGENTS.md` only | Global rule asks to keep a lean CLAUDE.md; not created by Onboard (only docs/onboarding.md is writable) |
| `.claude/` untracked, `dist/index.html` modified | `git status` | Preserve; do not stage |
| Plan 004 STATE says OPEN with unmerged lanes | `docs/plans/004_plan-FullReview/STATE.md` §1 | Not touched by plan 005; resolve separately if relevant |

## Recommended next action — not executed
- Recommendation: resume plan 005 at unit 14.1, finishing the partial S2 in tree and then S3–S6.
- Preconditions / user choice: switch the session to Opus 5.5 (plan roster); decide whether to restore the Odoo stack now (needed from 14.3 on, not for 14.1 unit tests); confirm the stale ownership takeover.
- Command or natural-language handoff: `/plan-execute-verify resume 005 14.1`.
- Scope/settings consequences: resumes the saved scope "plan (whole 005)" with full-autonomous true and WIP commits on, so verified units and phase closures are committed locally (never pushed).
- Read next: `docs/plans/005_plan-ConsoleInsights/STATE.md` §1, §3, §6 → `phase_15.md` section 14.1 → `overview.md` (I-14, D-rows for readiness) → `git show 95d2117`.
<!-- plan-execute-verify:onboarding:end -->
