<!-- plan-execute-verify:onboarding:begin -->
# Repository onboarding

> Context snapshot, not an execution plan, live progress board, or audit verdict.
> Recheck current sources before relying on it; each plan's status lives only in
> its own `STATE.md`.

## Observation and coverage
- Observed: 2026-12-31, on branch `main` after `v0.1.0-alpha.15`, during the pre-release audit of the whole repository (all Go, SQL, web sources and documents read).
- Earlier snapshots of this file (2026-11-04, plan 005; 2026-11-21, plan 007) are in its Git history.

## Purpose and source map
pglens is a self-hostable monitor for PostgreSQL fleets, focused on replication and wait-event analysis (ASH). The agent scrapes instances through a version- and permission-aware check registry; the server ingests a versioned JSON envelope into TimescaleDB, evaluates alerts and advisor rules, and serves the API and the embedded web console. Releases are alpha; the product boundary is in [LIMITS.md](LIMITS.md).

| Component | Responsibility | Source |
|-----------|----------------|--------|
| Agent | scrape, scheduling, ASH, incident watcher, host loop, log reader, commands | `cmd/pglens-agent`, `internal/agent`, `internal/check`, `internal/ash`, `internal/watch`, `internal/host`, `internal/pglog`, `internal/sqltag`, `internal/redact` |
| Server | ingest, API, staleness, commands, readiness, retention, rollups | `cmd/pglens-server`, `internal/server`, `internal/store` (migrations `0001`–`0044`), `internal/topology`, `internal/delta`, `internal/cardinality` |
| Alerts | rules, episodes, silences, delivery channels | `internal/alert`, `internal/alert/notify`, message details in `internal/server/describe*.go` |
| Advisor | 73 rules over snapshots, windows, overrides | `internal/advisor` (`engine.go`, `rules_*.go`, `window.go`), index suggestions in `internal/indexadvice` |
| Readiness | "monitored in full" report | `internal/readiness`, [MONITORING_READINESS.md](MONITORING_READINESS.md) |
| MCP server | read-only tools over the REST routes | `internal/mcp`, `internal/server/mcp_tools.go` |
| Wire format | envelope and fact-kind registry | `internal/wire/{envelope,factkinds}.go` |
| Server texts | catalogs per language | `internal/i18n/locales` |
| Web console | React 19, Vite 8, TanStack Query, ECharts | `web/src`, embedded through `internal/webui` |
| API contract | OpenAPI → `web/src/api/generated.ts`, `docs/api.md` | `api/openapi.yaml` |
| Deploy | Dockerfiles, compose, systemd, monitoring role | `Dockerfile.{agent,server}`, `deploy/` |
| Tests | integration matrix, E2E harness and scenarios, workload generator, HA lab, reference scenario | `test/{pgtest,pgext,harness,scenario,workload,e2e,ha,parity}`, `web/e2e` |

## Stack and conventions
- Go module `github.com/manprint/pglens`; `go.mod` pins the exact Go patch on purpose. Node 22.12+ and the pnpm version of `web/package.json`. PostgreSQL 13–19 as targets, TimescaleDB on PostgreSQL 17 as store.
- Instructions for agents and contributors: `CLAUDE.md` (`AGENTS.md` points to it), `web/CLAUDE.md`, [CONTRIBUTING.md](../CONTRIBUTING.md), [TESTING.md](../TESTING.md), `web/docs/testing.md`. Italian terms: [i18n/glossary.md](i18n/glossary.md).
- Generated files: `internal/webui/dist/index.html` (`make web-build`, never committed), `web/src/api/generated.ts` (`make web-gen-api`), `docs/api.md` (`make api-docs`), golden files (`make golden`).
- The agent never writes to a monitored database; the wire envelope stays compatible with older agents (protocol 1 to 3).

## Commands
| Purpose | Command |
|---------|---------|
| Fast gate, Go and web | `make ci-local-unit` |
| Supply chain | `make ci-local-security` |
| Integration, every major and both profiles | `make ci-local-integration` (Docker) |
| Integration of one package | `PGLENS_PG_VERSIONS=13,18 go test -tags=integration ./internal/<package>` |
| E2E | `make test-e2e`, `make test-e2e-full`, `make test-ui-e2e` (Docker, Playwright) |
| Translations | `make i18n-check` |
| Reference scenario | `test/parity/scenario.sh up`, `workload`, `check`, `down` |

## Plans
`docs/plans/001`–`007` record the work in order: foundations, analysis backend, frontend, full review, console insights, internationalisation, observability parity. The two `BUGFIX_ENHANCEMENTS_*.md` files at the root log later field fixes. They are history: when they differ from the code or from the README, the code and the README are right.
<!-- plan-execute-verify:onboarding:end -->
