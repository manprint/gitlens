# Contributing

## Test levels

- **L1 — Unit tests** (`make test`). Pure logic, no I/O, no Docker. Uses the fake clock `clock.NewFake` where timing is needed, never `time.Sleep`. Tests pass `-race -shuffle=on` for data-race detection and randomized execution order. Runs in seconds.
  - Belongs here: parsing, validation, calculations, marshaling, single-component behavior.

- **L2 — Integration tests** (`make test-integration`). Real PostgreSQL containers across the configured version matrix (PG 13–19 in CI); tests inside one container run serially: `pg.Lock(t)` takes the container for one test and restores its snapshot at the end. Covers agent-to-database behavior, storage and wire-format differences. See `test/pgtest/`.
  - Belongs here: agent connection, scheduling, query execution, per-version codec differences.
  - A run on the default pair (15 and 18) takes a few minutes; every major takes longer and runs in parallel in CI.

- **L3 — E2E system tests** (`make test-e2e` for smoke subset, `make test-e2e-full` for complete suite). Real multi-container topologies (standalone, primary-standby, with optional Toxiproxy for fault injection and workload generator). Uses the test harness in `test/harness/` to orchestrate stacks, assert on invariants, and inject network faults. No retries; a flaky E2E is a real race in the product. Artifacts on failure.
  - Belongs here: end-to-end flows with real concurrency, failure modes, timing, global invariants.
  - **ASH scenarios** (`SYS-LOAD-003`, `SYS-LOAD-005`, `SYS-ASH-001`, `SYS-ASH-002` in `test/scenario/ash.go`): test statistical correctness, conservation of sample counts, significance warnings at <60 sampling ticks, and cardinality capping at 100 distinct wait keys per window. These scenarios are part of the smoke set.
  - Smoke subset: 18–19 minutes. Full suite: 66–79 minutes.
  - Requires: Docker, ports 8080 (server), 5432+ (PostgreSQL), 8474 (Toxiproxy).

- **L4/L5 — Frontend tests.** L4 uses Vitest and MSW (`make web-test`); L5 uses
  Playwright against the real stack (`make test-ui-e2e`). The frontend gates and
  acceptance scenarios are documented in `TESTING.md`, the rules in
  `web/docs/testing.md`.

**Key principle:** No `time.Sleep` anywhere except background wait loops. Use `harness.Eventually` (poll, return the last error), `harness.Consistently` (assert a non-event for a window), or `clock.NewFake` (tests that need absolute timing).


## Checks required before submitting

Every change must pass the relevant Go and web gates. The complete local gate
is:

```sh
make fmt-check
make lint
make vet-tags
make build
make test
make coverage-gate
make tidy-check
make vuln
make web-install
make web-lint
make web-typecheck
make web-e2e-load
make web-test
make web-coverage-gate
make web-build
make web-budget
make i18n-check
make test-integration
make test-e2e-unit
make test-e2e
AGENT_MODE=binary make test-e2e
make test-ui-e2e
AGENT_MODE=binary make test-ui-e2e
```

`make ci-local-unit` runs the whole Go and web fast lane (format, lint,
`vet-tags`, build, unit, coverage, web gates, bundle budget);
`make ci-local-security` runs `tidy-check` and `vuln`; `make ci-local` runs both
and then the complete L2 matrix. The two E2E commands and the two UI acceptance
commands are listed separately because they use Docker and take longer. Run
`make test-e2e-full` when a change affects shared harness or cross-service
behaviour; use `make test-e2e-full-evidence` when a durable result log is
required.

Three of these are easy to skip and expensive to have skipped:

- **`make vet-tags`** — `go build ./...` never compiles the `integration` and
  `e2e` suites. Without it a refactor can leave them unbuildable while every
  fast check stays green.
- **`make vuln`** — the exact patch `go.mod` names (`go 1.27.5`, not `go 1.27`)
  is what pins the standard library out of a long list of advisories reachable
  from the ingest endpoint and the agent's HTTP client. This is what proves the
  pin still holds. Note that `make lint` has a floor of its own: golangci-lint
  links `go/types`, so it must be v2.16.0 or later *and* built with the module's
  own toolchain, or it either refuses to start or reports every import in the
  tree as a typecheck failure.
- **`make stress`** — repeats the concurrency-sensitive packages with a fresh
  shuffle seed per round. Run it whenever a change touches something that owns a
  goroutine. It is not in the list above because CI runs it on `main` rather
  than on every pull request, but a local round before pushing is cheap.

## How to add an E2E scenario

1. Put the acceptance test in `test/e2e/<area>_test.go` and register its scenario there with `scenario.Register`. The registration is the only metadata: the id, title, topology, `Covers`, and the events the run must produce (`Expect.Events`) or the invariants it checks (`Expect.Invariants`). `Register` rejects a scenario without `Covers` or without an expectation, and a run that declares invariants must call `e.AssertInvariants`. Reuse the compose and fixture files under `test/compose/` and `test/fixtures/`; add a new stack only when the existing topologies cannot express the failure.
2. Give the scenario a stable id in the form `SYS-<AREA>-<NNN>` and use that exact id in the Go test, the registration and assertions.
3. Add the id to the catalogue in `TESTING.md` section 8.1 before closing the change: one row with the title, topology, smoke flag and references copied from the registration. An id in code but not the catalogue, or in the catalogue but not code, is incomplete.
4. Exercise the scenario with the E2E command, for example:

```sh
go test -tags=e2e -timeout=8m ./test/e2e -run '^TestFull_Archiving$' -count=1 -v
```

5. The test must call the harness invariant check, clean up all resources through
   `t.Cleanup`, and use the five rules below. Run `make test-e2e` when the
   change affects shared harness or cross-service behaviour, or at an
   integration milestone. Run `make test-e2e-full` when the scenario changes
   shared harness behaviour.

## Reading a CI failure

A red L3 run uploads `test/e2e/_artifacts/<test_name>/` to CI. Download the artifact bundle; it contains:
- Service logs (`docker-compose.log`, the `docker compose logs` output for every service of the stack; binary mode also keeps the agent's own `agent-binary.log`).
- Container state (`docker-inspect.json`, the `docker inspect` output for every container, stopped ones included).
- `pglens-agent` check output (`agent-check.log`, binary mode only: readiness probe, permission tier, extension availability).
- API state (`api-clusters.json`, `api-events.json`) and the agent's own health (`agent-health.json`).
- Database diagnostics (`metrics-tables.json`: the row count and the 100 newest rows of each TimescaleDB hypertable).

The `Dump` is automatically triggered on test failure via `t.Cleanup` and is the first place to look for root cause.

**Zero retries at L3:** a flaky E2E is a real race in the product, not a test bug. If a test fails intermittently, either fix the product (add synchronization, fix a race), or quarantine the test with an owner and a 14-day expiry (see Anti-flake rules).

## Golden files

Normalized wire envelopes for each supported PostgreSQL major, 13 to 19, are stored in `internal/wire/testdata/payload_pg<major>.json`; the `payload_v2_*.json` files are envelopes of the previous protocol, which the server must keep accepting.

When the wire format changes, regenerate them for every major:
```sh
PGLENS_PG_VERSIONS=13,14,15,16,17,18,19 make golden
```

This runs `go test -tags=integration -run Golden ./internal/wire -update`.

`web/src/lib/testdata/finding-checks.json` holds the "How to verify" SQL of every
advisor rule; the integration test `INT-FCHK-001` runs it on real PostgreSQL.
After a change in `web/src/lib/findingCheck.ts`, regenerate it with
`cd web && pnpm exec vitest run -u src/lib/findingLibs.test.ts` and run that test.

**Before committing a golden-file change:**
1. Review the diff in detail (`git diff internal/wire/testdata/`).
2. Explain the change in the pull request description — what broke (what change to the wire format), why it was necessary, and why it is correct.
3. An unexplained golden diff is grounds for request-changes; assume the test change is accidental unless the PR body explains it.
4. Run `make test-integration` to confirm all integration tests still pass with the updated golden files.

## Anti-flake rules

**The five rules that keep L3 from becoming flaky** are non-negotiable here:

1. **Never `sleep` to wait for a condition.** Poll the condition with a deadline.
   The helper is `harness.Eventually(t, timeout, func() error)`.
2. **Never assert on a timestamp being "recent"** unless the scenario controls
   the clock. Assert on ordering and on presence.
3. **Every scenario cleans up what it created**, including any session it left
   open, in a `t.Cleanup`. A leaked `idle in transaction` session breaks the
   *next* scenario, and that failure looks like it belongs to the wrong test.
4. **Assert on the API, not on the database**, wherever the API exposes the
   fact. The API is the contract; the schema is an implementation detail. Query
   the store directly only for things no endpoint exposes.
5. **One scenario proves one thing.** When a scenario needs three unrelated
   assertions, it is three scenarios.

## Lifecycle and goroutines

Every type with `Start`/`Stop` owns at least one background goroutine, and the
contract of `Stop` is that the goroutines are gone when it returns. Assert that
contract with `internal/leaktest`:

```go
func TestSampler_StopIsClean(t *testing.T) {
	defer leaktest.Check(t)()
	// ... Start(), work, Stop()
}
```

A lifecycle test covers at minimum `Stop` without `Start`, `Stop` twice, and
`Start` after `Stop`. Those three cases have each found a real defect here — a
double `close(doneCh)`, a connection released twice, a wait on a channel that
was never created, and a data race between `run()` and a concurrent `Start`.
Add one for every new type with a background loop.

## Project layout

```
cmd/pglens-agent/  cmd/pglens-server/
internal/{advisor,agent,alert,ash,cardinality,check,clock,command,delta,host,
          i18n,identity,indexadvice,leaktest,mcp,pglog,pgtype,readiness,redact,
          scripts,server,sessionorigin,sqlident,sqltag,store,tools,topology,
          watch,webui,wire}
deploy/{sql,compose,systemd}/  api/openapi.yaml  web/  docs/
test/{pgtest,pgext,fixtures,harness,compose,scenario,workload,e2e,ha,parity}/
```

Follow this layout; justify and document any new top-level directory.
