//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/manprint/pglens/test/harness"
	"github.com/manprint/pglens/test/scenario"
)

// resolveAgentMode returns the AgentMode from the AGENT_MODE environment
// variable if set, otherwise returns the provided fallback. This allows
// the smoke suite to be run with different agent modes via env-driven CI
// matrices (AGENT_MODE=binary go test ...) while preserving the existing
// default behavior (AGENT_MODE unset defaults to the fallback).
func resolveAgentMode(fallback harness.AgentMode) harness.AgentMode {
	if v := os.Getenv("AGENT_MODE"); v != "" {
		return harness.AgentMode(v)
	}
	return fallback
}

func init() {
	scenario.Register(scenario.Scenario{
		ID:       "SYS-HARNESS-001",
		Title:    "stack starts healthy, teardown leaves nothing behind",
		Topology: scenario.TopologyStandalone,
		Covers:   []string{"phase_06.md#5.7"},
		Smoke:    true,
		Expect:   scenario.Expectations{Invariants: []string{"I-1", "I-2", "I-3", "I-4"}},
		Run: func(ctx context.Context, e *scenario.Env) error {
			// The API must never be reachable without credentials. The gate
			// used to be installed only when the web UI was enabled, so a
			// server started to expose "just the API" served the whole read
			// API and the command surface anonymously. This stack runs with
			// no UI password, which is the actionable 503 rather than a
			// generic 401 — either way, never a 2xx.
			for _, path := range []string{"/api/v1/clusters", "/api/v1/instances", "/api/v1/alerts"} {
				status, err := e.API.AnonymousGet(path)
				if err != nil {
					return fmt.Errorf("anonymous GET %s: %w", path, err)
				}
				if status != http.StatusUnauthorized && status != http.StatusServiceUnavailable {
					return fmt.Errorf("anonymous GET %s returned %d: the API must never answer an unauthenticated caller", path, status)
				}
			}
			// The other direction: the liveness, readiness and Prometheus
			// endpoints are deliberately exempt and must stay reachable, or
			// every orchestrator probe and metrics scrape breaks.
			for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
				status, err := e.API.AnonymousGet(path)
				if err != nil {
					return fmt.Errorf("anonymous GET %s: %w", path, err)
				}
				if status != http.StatusOK {
					return fmt.Errorf("anonymous GET %s returned %d, want 200: probe and scrape endpoints must not be gated", path, status)
				}
			}

			// The stack is already up (Harness.Start already waited for
			// health) by the time a scenario's Run is invoked — this
			// scenario's whole point is that reaching this line at all,
			// with a live DB and a responding API, already proves the
			// "starts healthy" half. The "teardown leaves nothing behind"
			// half is checked by TestSmoke_HarnessStartsHealthy once the
			// harness's own cleanup has run, not from inside Run.
			if err := e.API.WaitReadyz(0); err != nil {
				// WaitReadyz(0) with no time to poll still makes one real
				// request; a non-2xx here means the stack is not actually
				// healthy despite waitHealthy() saying so.
				return err
			}
			e.AssertInvariants(e.T)
			return nil
		},
	})
}

// TestSmoke_HarnessStartsHealthy runs SYS-HARNESS-001 against a real
// docker-compose stack: proof that Harness.Start -> Scenario -> Env wiring
// (5.6/5.7's foundational plumbing) works end to end, not just that it
// compiles.
func TestSmoke_HarnessStartsHealthy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	var h *harness.Harness
	// Registered before Start, so it runs after the harness tears the stack down.
	t.Cleanup(func() {
		if h != nil {
			h.AssertCleanTeardown(t)
		}
	})
	h = harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-HARNESS-001")
}

// TestSmoke_TopologyReplicationEstablishes runs SYS-TOPO-001 (test/scenario/topo.go)
// against the primary-standby topology.
func TestSmoke_TopologyReplicationEstablishes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyPrimaryStandby,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-TOPO-001")
}

// TestSmoke_RestartNoNegativeRate runs SYS-RESET-001 (test/scenario/reset.go).
func TestSmoke_RestartNoNegativeRate(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-RESET-001")
}

// TestSmoke_AgentRestartKeepsInstanceID runs SYS-AGENT-001 (test/scenario/agent.go).
func TestSmoke_AgentRestartKeepsInstanceID(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-AGENT-001")
}

// TestSmoke_PermTierT0Only runs SYS-PERM-001 (test/scenario/perm.go).
func TestSmoke_PermTierT0Only(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-PERM-001")
}

// TestSmoke_PermTierGrantAtRuntime runs SYS-PERM-002: the deployed monitoring
// SQL is applied at T0, T1 and T2 and the running agent observes T1 without a
// restart before accepting EXPLAIN.
func TestSmoke_PermTierGrantAtRuntime(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-PERM-002")
}

// TestSmoke_PromoteInvertsRolesNoIdentityLoss runs SYS-REPL-001
// (test/scenario/replication.go) — the plan's own acceptance test.
func TestSmoke_PromoteInvertsRolesNoIdentityLoss(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyPrimaryStandby,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-REPL-001")
}

// TestSmoke_BlackHoleAgentStaysResponsive runs SYS-NET-003 (test/scenario/net.go).
func TestSmoke_BlackHoleAgentStaysResponsive(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
		Toxiproxy: true,
	})
	h.Scenario(t, "SYS-NET-003")
}

// TestSmoke_ServerOutageBacklogSurvives runs SYS-NET-001 (test/scenario/net.go).
func TestSmoke_ServerOutageBacklogSurvives(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-NET-001")
}

// TestSmoke_SlowQueryASHAndStatementsAgree runs SYS-LOAD-003
// (test/scenario/ash.go) — phase_08.md line 229 explicitly names this
// scenario as joining the smoke set.
func TestSmoke_SlowQueryASHAndStatementsAgree(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-LOAD-003")
}

// TestSmoke_CardinalityBudgetHoldsUnderLoad runs SYS-LOAD-008
// (test/scenario/statements.go) — the last of the original 8-scenario smoke
// suite, previously blocked on V001-F11 (pglens_series_total/
// check_error_total not existing at all).
func TestSmoke_CardinalityBudgetHoldsUnderLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E smoke test in short mode")
	}
	h := harness.Start(t, harness.Config{
		Topology:  harness.TopologyStandalone,
		AgentMode: resolveAgentMode(harness.AgentModeContainer),
	})
	h.Scenario(t, "SYS-LOAD-008")
}
