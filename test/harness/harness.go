//go:build e2e

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/manprint/pglens/test/scenario"
)

// Topology specifies the PostgreSQL deployment shape.
type Topology string

const (
	TopologyStandalone     Topology = "standalone"
	TopologyPrimaryStandby Topology = "primary-standby"
	TopologyCascading      Topology = "cascading"
)

// AgentMode specifies how the agent is deployed.
type AgentMode string

const (
	AgentModeContainer            AgentMode = "container"
	AgentModeBinary               AgentMode = "binary"
	AgentModeContainerNoVolume    AgentMode = "container-no-volume"
	AgentModeContainerASHDisabled AgentMode = "container-ash-disabled"
	AgentModeContainerTinyBuffer  AgentMode = "container-tiny-buffer"
	AgentModeContainerClockSkew   AgentMode = "container-clock-skew"
)

// agentBootstrapToken is shared by the compose fixtures and the generated
// binary-agent configuration. API clients use this same value for server
// requests instead of maintaining a second authentication token.
const agentBootstrapToken = "dev-token"

// Config configures a Harness.
type Config struct {
	Topology  Topology
	PGVersion int // default from PGLENS_PG_VERSIONS
	AgentMode AgentMode
	Toxiproxy bool
	Pgbouncer bool // reserved; not used in this plan
	Alerting  bool // add the mock receiver and run two server replicas
	UI        bool // add the UI password overlay for browser acceptance tests
}

// Harness orchestrates an E2E stack via docker-compose.
type Harness struct {
	t                 *testing.T
	projectName       string
	baseFile          string
	topologyFile      string
	agentFile         string
	toxiproxyFile     string // "" unless Config.Toxiproxy is set
	extraFile         string // optional scenario-specific compose fragment
	ui                bool   // true when the UI overlay is active
	composeDir        string
	serverPort        int
	serverPorts       []int
	agentPort         int
	mockPort          int
	topology          Topology
	agentMode         AgentMode
	agentCmd          *exec.Cmd // non-nil only for AgentModeBinary: the running host subprocess
	agentLogFile      *os.File  // kept open until cleanup() closes it, after Dump has read agentLogPath
	agentRunDir       string    // os.MkdirTemp'd (not h.t.TempDir(): see startAgentBinary), removed by cleanup()
	agentBinaryPath   string    // built cmd/pglens-agent binary path, AgentModeBinary only
	agentBinaryDSN    string    // the DSN the binary agent itself uses to reach "pg", AgentModeBinary only
	agentLogPath      string    // stdout/stderr capture file for the binary-mode subprocess
	agentConfigPath   string    // agent.yaml config file path, AgentModeBinary only, preserved across restarts
	agentIdentityPath string    // identity.json file path, AgentModeBinary only, preserved across restarts
	agentPrimaryPort  int       // host port for "pg"/"pg-primary" baked into the currently-running agent config
	agentStandbyPort  int       // host port for "pg-standby" baked into the currently-running agent config (0 for standalone)
	agentStandbyBPort int       // host port for "pg-standby-b" in cascading binary mode
	agentServerPort   int       // host port for pglens-server baked into the currently-running agent config
	binaryComposeEnv  []string  // fixed host-port overrides reused by binary-mode compose commands
	pools             map[string]*pgxpool.Pool
	poolMu            sync.Mutex
	apiClient         *APIClient
	apiClients        []*APIClient
	workloadBin       string
	workloadMu        sync.Mutex
	cleaned           bool
	cleanMu           sync.Mutex
}

// Start brings up the stack and blocks until every service is healthy.
// It registers teardown on t.Cleanup, so a panicking test never leaks containers.
func Start(t *testing.T, cfg Config) *Harness {
	t.Helper()

	projectName := fmt.Sprintf("pglens-%s", uuid.New().String()[:8])
	composeDir := composeDirectory()

	// base.yml (timescaledb + pglens-server) is always included: every
	// topology and agent fragment depends on the server it defines.
	baseFile := filepath.Join(composeDir, "base.yml")

	// Determine topology and agent compose files
	var topologyFile string
	switch cfg.Topology {
	case TopologyPrimaryStandby:
		topologyFile = filepath.Join(composeDir, "topo-primary-standby.yml")
	case TopologyCascading:
		topologyFile = filepath.Join(composeDir, "topo-cascading.yml")
	default:
		topologyFile = filepath.Join(composeDir, "topo-standalone.yml")
	}
	var extraFile string
	if cfg.UI {
		extraFile = filepath.Join(composeDir, "server-ui.yml")
	} else if cfg.Alerting {
		extraFile = filepath.Join(composeDir, "scenario-alerting.yml")
	}

	agentFile := filepath.Join(composeDir, "agent-container.yml")
	if cfg.AgentMode == AgentModeBinary {
		agentFile = filepath.Join(composeDir, "agent-binary.yml")
	} else if cfg.AgentMode == AgentModeContainerNoVolume {
		agentFile = filepath.Join(composeDir, "agent-container-no-volume.yml")
	} else if cfg.AgentMode == AgentModeContainerASHDisabled {
		agentFile = filepath.Join(composeDir, "agent-container-ash-disabled.yml")
	} else if cfg.AgentMode == AgentModeContainerTinyBuffer {
		agentFile = filepath.Join(composeDir, "agent-container-tiny-buffer.yml")
	} else if cfg.AgentMode == AgentModeContainerClockSkew {
		agentFile = filepath.Join(composeDir, "agent-container-clock-skew.yml")
	} else if cfg.Toxiproxy {
		// Points the agent's target DSN at toxiproxy's proxy instead of "pg"
		// directly (test/fixtures/agent-standalone-toxic.yaml) — without
		// this, InitToxiproxy()'s proxies exist but nothing ever sends
		// traffic through them. Toxiproxy fault injection is only wired up
		// for AgentModeContainer/"" (the default) currently.
		agentFile = filepath.Join(composeDir, "agent-container-toxic.yml")
	} else if cfg.Topology == TopologyPrimaryStandby {
		// agent-standalone.yaml's single "pg" target doesn't exist as a
		// service in this topology at all (it's "pg-primary"/"pg-standby")
		// — found live running SYS-REPL-001: the agent silently monitored
		// nothing for the entire primary-standby topology all session,
		// with no error beyond one stderr warning after waitForTarget's
		// 60s timeout (cmd/pglens-agent/run.go), because every dependent
		// scenario before this one asserted only against PostgreSQL
		// directly (e.PG), never against agent-derived data.
		agentFile = filepath.Join(composeDir, "agent-container-primary-standby.yml")
	} else if cfg.Topology == TopologyCascading {
		agentFile = filepath.Join(composeDir, "agent-container-cascading.yml")
	}
	if cfg.Alerting && cfg.AgentMode != AgentModeBinary {
		agentFile = filepath.Join(composeDir, "agent-container-alerting.yml")
	}

	var toxiproxyFile string
	if cfg.Toxiproxy {
		toxiproxyFile = filepath.Join(composeDir, "toxiproxy.yml")
	}

	h := &Harness{
		t:             t,
		projectName:   projectName,
		baseFile:      baseFile,
		topologyFile:  topologyFile,
		agentFile:     agentFile,
		extraFile:     extraFile,
		ui:            cfg.UI,
		toxiproxyFile: toxiproxyFile,
		composeDir:    composeDir,
		topology:      cfg.Topology,
		agentMode:     cfg.AgentMode,
		pools:         make(map[string]*pgxpool.Pool),
	}

	// Register cleanup before attempting to start. Dump must run BEFORE
	// cleanup: it inspects the still-running (or just-exited) containers
	// via `docker compose logs`/`ps`/API calls — cleanup's `docker compose
	// down -v` removes them, so calling it first made every failure
	// artifact come back empty regardless of what actually went wrong.
	t.Cleanup(func() {
		h.Dump(t)
		h.cleanup()
	})

	// Bring up the stack
	if err := h.composeUp(); err != nil {
		t.Fatalf("failed to start stack: %v", err)
	}

	// Wait for every service docker-compose reports to reach "healthy"
	// (or "running" for services with no healthcheck defined).
	if err := h.waitHealthy(); err != nil {
		t.Fatalf("stack failed health check: %v", err)
	}

	ports, err := h.getServicePorts("pglens-server", 8080)
	if err != nil {
		t.Fatalf("resolve pglens-server port: %v", err)
	}
	h.serverPorts = ports
	h.serverPort = ports[0]
	if cfg.Alerting {
		if h.mockPort, err = h.getServicePort("mockreceiver", 9099); err != nil {
			t.Fatalf("resolve mockreceiver port: %v", err)
		}
	}

	if cfg.AgentMode == AgentModeBinary {
		// agent-binary.yml deliberately defines no pglens-agent service (see
		// its own comment), so there is no container port to resolve —
		// startAgentBinary spawns the real host subprocess and sets
		// h.agentPort itself, once its healthz port is actually known.
		if err := h.startAgentBinary(); err != nil {
			t.Fatalf("start agent binary: %v", err)
		}
	} else if cfg.AgentMode != "" {
		if agentPort, err := h.getServicePort("pglens-agent", 9187); err == nil {
			h.agentPort = agentPort
		}
		// A missing agent port is tolerated: some scenarios bring up the
		// server/database only and drive the agent as a binary subprocess
		// (AgentModeBinary) rather than through the compose-managed container.
	}

	if cfg.Toxiproxy {
		if err := h.InitToxiproxy(); err != nil {
			t.Fatalf("init toxiproxy: %v", err)
		}
	}

	h.apiClient = &APIClient{
		client:     &http.Client{Timeout: 10 * time.Second},
		baseURL:    fmt.Sprintf("http://localhost:%d", h.serverPort),
		token:      agentBootstrapToken,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
	for _, p := range h.serverPorts {
		h.apiClients = append(h.apiClients, &APIClient{client: &http.Client{Timeout: 10 * time.Second}, baseURL: fmt.Sprintf("http://localhost:%d", p), token: agentBootstrapToken, httpClient: &http.Client{Timeout: 10 * time.Second}})
	}

	return h
}

// startAgentBinary builds cmd/pglens-agent (once per Harness — there is only
// ever one binary-mode agent per stack) and runs it as a real host
// subprocess against the stack's already-published ports, rather than as a
// docker-compose service. This is the actual implementation
// test/compose/agent-binary.yml's own comment promises but that, until now,
// nothing provided — AgentModeBinary picked the (deliberately empty) compose
// fragment but nothing ever called os/exec, so the agent simply never ran at
// all in this mode. Supports both TopologyStandalone (single "pg" target) and
// TopologyPrimaryStandby (two targets: "pg-primary" and "pg-standby").
func (h *Harness) startAgentBinary() error {
	// A plain os.MkdirTemp, not h.t.TempDir(): TempDir()'s own auto-cleanup
	// is a t.Cleanup registered the moment it's called here, deep inside
	// Start() — LATER than the "Dump then compose down" cleanup Start()
	// registers right at its own top. Cleanups run LIFO (last registered
	// runs first), so a TempDir()-backed directory would already be deleted
	// by the time Dump() tried to read the agent's log/binary from it —
	// found live via a first attempt where every dump.go read of these
	// paths failed with "no such file or directory". This directory is
	// instead removed by h.cleanup() itself, which already runs (as part of
	// the SAME "Dump then cleanup" callback) strictly after Dump.
	// Reused on restart (Compose's "restart pglens-agent" interception calls
	// this function again): a fresh MkdirTemp every call would leak the
	// pre-restart directory forever, since cleanup() only ever removes
	// h.agentRunDir's current value.
	runDir := h.agentRunDir
	if runDir == "" {
		var err error
		runDir, err = os.MkdirTemp("", "pglens-agent-binary-*")
		if err != nil {
			return fmt.Errorf("create agent run dir: %w", err)
		}
		h.agentRunDir = runDir
	}

	binPath := filepath.Join(runDir, "pglens-agent")
	buildCmd := exec.Command("go", "build", "-o", binPath, "./cmd/pglens-agent")
	buildCmd.Dir = filepath.Join(h.composeDir, "..", "..")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build cmd/pglens-agent: %w, output: %s", err, out)
	}

	// Resolve ports for the target(s) based on topology.
	var primaryPort, standbyPort, standbyBPort int
	if h.topology == TopologyPrimaryStandby || h.topology == TopologyCascading {
		// Resolve the primary and standby target services.
		var err error
		primaryPort, err = h.getServicePort("pg-primary", 5432)
		if err != nil {
			return fmt.Errorf("resolve pg-primary port: %w", err)
		}
		standbyService := "pg-standby"
		if h.topology == TopologyCascading {
			standbyService = "pg-standby-a"
		}
		standbyPort, err = h.getServicePort(standbyService, 5432)
		if err != nil {
			return fmt.Errorf("resolve %s port: %w", standbyService, err)
		}
		if h.topology == TopologyCascading {
			standbyBPort, err = h.getServicePort("pg-standby-b", 5432)
			if err != nil {
				return fmt.Errorf("resolve pg-standby-b port: %w", err)
			}
		}
	} else {
		// Standalone topology (default): resolve single "pg" service.
		var err error
		primaryPort, err = h.getServicePort("pg", 5432)
		if err != nil {
			return fmt.Errorf("resolve pg port: %w", err)
		}
	}

	// The healthz port has no CLI flag, only PGLENS_HEALTHZ_LISTEN (env) — an
	// OS-assigned free port is picked the same way a *_test.go net/http test
	// server would: bind, read back the port, close, reuse the number. The
	// small window between close and the subprocess's own bind is the same
	// race docker-compose's own random host-port publishing already carries
	// throughout this harness.
	healthzPort, err := freeTCPPort()
	if err != nil {
		return fmt.Errorf("pick healthz port: %w", err)
	}

	// Reuse the identity file across restarts to preserve the instance ID
	// (important for scenarios that test agent restart behavior).
	var identityPath string
	if h.agentIdentityPath != "" {
		identityPath = h.agentIdentityPath
	} else {
		identityPath = filepath.Join(runDir, "identity.json")
		h.agentIdentityPath = identityPath
	}
	bufferPath := filepath.Join(runDir, "buffer")
	if err := os.MkdirAll(bufferPath, 0o755); err != nil {
		return fmt.Errorf("create buffer dir: %w", err)
	}

	// Reuse config path across restarts
	var configPath string
	if h.agentConfigPath != "" {
		configPath = h.agentConfigPath
	} else {
		configPath = filepath.Join(runDir, "agent.yaml")
		h.agentConfigPath = configPath
	}
	var targetsYAML string
	if h.topology == TopologyPrimaryStandby || h.topology == TopologyCascading {
		// Two targets for primary-standby topology.
		if h.topology == TopologyCascading {
			targetsYAML = fmt.Sprintf(`targets:
  - name: pg-primary
    dsn: postgres://pglens:pglens-monitoring-test@localhost:%d/postgres?sslmode=disable
    databases:
      max: 10
  - name: pg-standby-a
    dsn: postgres://pglens:pglens-monitoring-test@localhost:%d/postgres?sslmode=disable
    databases:
      max: 10
  - name: pg-standby-b
    dsn: postgres://pglens:pglens-monitoring-test@localhost:%d/postgres?sslmode=disable
    databases:
      max: 10`, primaryPort, standbyPort, standbyBPort)
		} else {
			targetsYAML = fmt.Sprintf(`targets:
  - name: pg-standby
    dsn: postgres://pglens_t2:pglens-monitoring-test@localhost:%d/postgres?sslmode=disable
    databases:
      max: 10
    allow_signal: true
  - name: pg-primary
    dsn: postgres://pglens_t1:pglens-monitoring-test@localhost:%d/postgres?sslmode=disable
    databases:
      max: 10
    allow_explain_analyze: true`, standbyPort, primaryPort)
		}
	} else {
		// Single target for standalone topology.
		targetsYAML = fmt.Sprintf(`targets:
  - name: pg
    dsn: postgres://pglens:pglens-monitoring-test@localhost:%d/postgres?sslmode=disable
    databases:
      max: 10`, primaryPort)
	}

	// Full E2E scenarios poll statement and relation samples on bounded
	// deadlines. Keep both binary and container harnesses observable before
	// startup churn can evict the probe from the selector.
	// The sample stays at 50 statements in both suites, as in the container
	// fixtures. Each statement brings about ten counter series, so the 300
	// the UI suite once used put an instance at about 3500 series, over the
	// I-8 budget of 2000.
	statStatementsInterval := "5s"
	statStatementsTopN := 50
	if h.ui {
		statStatementsInterval = "10s"
	}
	config := fmt.Sprintf(`server:
  url: http://localhost:%d
  token: %s
identity_path: %s
push_interval: 5s
buffer:
  path: %s
  max_size: 64MiB
  max_age: 1h
%s
checks:
  activity: { interval: 5s }
  locks: { interval: 5s }
  database_stats: { interval: 5s }
  replication_slots: { interval: 5s }
  settings: { interval: 5s }
  archiver: { interval: 5s }
  table_stats: { interval: 5s }
  index_stats: { interval: 5s }
  bloat_estimate: { interval: 10s }
  # Keep command probes observable within their bounded polling window.
  stat_statements: { interval: %s, top_n: %d }
`, h.serverPort, agentBootstrapToken, identityPath, bufferPath, targetsYAML, statStatementsInterval, statStatementsTopN)
	if err := os.WriteFile(configPath, []byte(config), 0o644); err != nil {
		return fmt.Errorf("write agent config: %w", err)
	}

	cmd := exec.Command(binPath, "run", "--config", configPath)
	cmd.Env = append(os.Environ(), fmt.Sprintf("PGLENS_HEALTHZ_LISTEN=:%d", healthzPort))
	logPath := filepath.Join(runDir, "agent.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return fmt.Errorf("create agent log file: %w", err)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start pglens-agent: %w", err)
	}

	h.agentPrimaryPort = primaryPort
	h.agentStandbyPort = standbyPort
	h.agentStandbyBPort = standbyBPort
	h.agentServerPort = h.serverPort

	h.agentCmd = cmd
	h.agentLogFile = logFile
	h.agentPort = healthzPort
	h.agentBinaryPath = binPath
	// For primary-standby, store the primary's DSN; for standalone, store the
	// single pg DSN. This field is diagnostic-only, used by dump.go's check
	// invocation — not correctness-critical.
	h.agentBinaryDSN = fmt.Sprintf("postgres://pglens:pglens-monitoring-test@localhost:%d/postgres?sslmode=disable", primaryPort)
	h.agentLogPath = logPath

	return nil
}

// freeTCPPort asks the OS for an unused TCP port by binding to port 0 and
// immediately releasing it.
func freeTCPPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// freeTCPPorts reserves a distinct set of ephemeral ports while the caller
// chooses the compose bindings. Calling freeTCPPort twice can return the same
// port after the first listener is closed; that collision is especially easy
// to hit in the primary/standby binary matrix, where both PostgreSQL services
// are assigned ports in one compose invocation.
func freeTCPPorts(count int) ([]int, error) {
	listeners := make([]net.Listener, 0, count)
	ports := make([]int, 0, count)
	for i := 0; i < count; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			for _, open := range listeners {
				_ = open.Close()
			}
			return nil, err
		}
		listeners = append(listeners, l)
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}
	for _, l := range listeners {
		_ = l.Close()
	}
	return ports, nil
}

// composeService is one row of `docker compose ps --format json`.
type composeService struct {
	Service string `json:"Service"`
	State   string `json:"State"`
	Health  string `json:"Health"`
}

// composeFiles returns this harness's full set of `-f` compose-file
// arguments, in the order every compose invocation must use. Centralized so
// a command like `logs` can never again silently drop a fragment file (see
// the fix note on dumpComposeLogs in dump.go).
func (h *Harness) composeFiles() []string {
	args := []string{"-f", h.baseFile, "-f", h.topologyFile, "-f", h.agentFile}
	if h.extraFile != "" {
		args = append(args, "-f", h.extraFile)
	}
	if h.toxiproxyFile != "" {
		args = append(args, "-f", h.toxiproxyFile)
	}
	return args
}

// composeUp brings up the stack via docker-compose. In AgentModeBinary, pins
// the PG target(s)' host port via PG_HOST_PORT/PG_PRIMARY_HOST_PORT/
// PG_STANDBY_HOST_PORT (see the comment on these in test/compose/topo-*.yml)
// instead of letting Docker assign an ephemeral one, so a mid-test container
// restart can never churn the port the binary-mode agent's DSN — and
// therefore its identity fingerprint — depends on.
func (h *Harness) composeUp() error {
	args := append([]string{"compose", "-p", h.projectName}, h.composeFiles()...)
	args = append(args, "up", "-d")
	if h.extraFile != "" {
		args = append(args, "--build")
		if !h.ui {
			args = append(args, "--scale", "pglens-server=2")
		}
	}
	cmd := exec.Command("docker", args...)
	cmd.Dir = h.composeDir
	if h.agentMode == AgentModeBinary {
		env := os.Environ()
		if h.topology == TopologyPrimaryStandby {
			ports, err := freeTCPPorts(2)
			if err != nil {
				return fmt.Errorf("pick fixed PostgreSQL host ports: %w", err)
			}
			primaryPort, standbyPort := ports[0], ports[1]
			h.binaryComposeEnv = []string{
				fmt.Sprintf("PG_PRIMARY_HOST_PORT=%d", primaryPort),
				fmt.Sprintf("PG_STANDBY_HOST_PORT=%d", standbyPort),
			}
		} else {
			pgPort, err := freeTCPPort()
			if err != nil {
				return fmt.Errorf("pick fixed pg host port: %w", err)
			}
			h.binaryComposeEnv = []string{fmt.Sprintf("PG_HOST_PORT=%d", pgPort)}
		}
		env = append(env, h.binaryComposeEnv...)
		cmd.Env = env
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker compose up: %w, output: %s", err, output)
	}
	return nil
}

// waitHealthy polls `docker compose ps` until every service is healthy (or,
// for a service with no healthcheck defined, simply running), and fails
// immediately if any service has exited — a crashed container that isn't
// coming back on its own is not something more polling will fix.
func (h *Harness) waitHealthy() error {
	deadline := time.Now().Add(2 * time.Minute)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	var lastStatus string
	for {
		services, err := h.composePS()
		if err == nil {
			allUp := len(services) > 0
			var statuses []string
			var exited []string
			for _, s := range services {
				statuses = append(statuses, fmt.Sprintf("%s=%s/%s", s.Service, s.State, s.Health))
				if s.State == "exited" || s.State == "dead" {
					exited = append(exited, s.Service)
					continue
				}
				healthy := s.Health == "" || s.Health == "healthy"
				running := s.State == "running" || s.State == "Up"
				if !healthy || !running {
					allUp = false
				}
			}
			lastStatus = strings.Join(statuses, " ")
			if len(exited) > 0 {
				return fmt.Errorf("service(s) exited during startup: %s; last status: %s", strings.Join(exited, ", "), lastStatus)
			}
			if allUp {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("stack did not reach healthy state within timeout; last status: %s", lastStatus)
		}
		<-ticker.C
	}
}

// composePS runs `docker compose ps --all --format json` and parses its
// output. `--all` is required: without it, a container that has already
// exited simply does not appear in the listing at all (rather than
// appearing with State "exited") — waitHealthy() previously judged the
// stack healthy as soon as every *still-running* service looked good,
// silently ignoring any service that had already crashed and stopped.
// Compose v2 emits one JSON object per line (NDJSON); tolerate a single
// top-level JSON array too, since the exact shape has varied across versions.
func (h *Harness) composePS() ([]composeService, error) {
	cmd := exec.Command("docker", "compose", "-p", h.projectName, "ps", "--all", "--format", "json")
	cmd.Dir = h.composeDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("docker compose ps: %w, output: %s", err, output)
	}

	trimmed := strings.TrimSpace(string(output))
	if trimmed == "" {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var services []composeService
		if err := json.Unmarshal([]byte(trimmed), &services); err != nil {
			return nil, fmt.Errorf("parse compose ps array: %w", err)
		}
		return services, nil
	}

	var services []composeService
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var s composeService
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			return nil, fmt.Errorf("parse compose ps line %q: %w", line, err)
		}
		services = append(services, s)
	}
	return services, nil
}

// API returns a client for the pglens server HTTP API.
func (h *Harness) API() *APIClient {
	return h.apiClient
}

// ServerPort returns the host port mapped to the first pglens-server replica.
// It is resolved only after Start has brought the stack up.
func (h *Harness) ServerPort() int {
	return h.serverPort
}

// AgentHealthz fetches the agent's own /healthz (pusher.HealthzHandler,
// distinct from the server's plain-text /healthz that APIClient.Healthz
// hits) — its real JSON body carries state/buffer_stats/last_error/
// clock_skew_seconds. Requires the harness to have been started with an
// AgentMode that publishes port 9187 (container modes do; binary mode does
// not run through compose at all).
func (h *Harness) AgentHealthz() (map[string]interface{}, error) {
	if h.agentPort == 0 {
		return nil, fmt.Errorf("agent healthz port not resolved (AgentMode not set, or the compose fragment doesn't publish 9187)")
	}
	url := fmt.Sprintf("http://localhost:%d/healthz", h.agentPort)
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusServiceUnavailable {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("GET %s: %d, body: %s", url, resp.StatusCode, body)
	}
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode agent healthz body: %w", err)
	}
	return result, nil
}

// DB returns a connection pool to the TimescaleDB instance (for invariants).
func (h *Harness) DB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return h.pgPool(t, "timescaledb", "pglens", "pglens", "pglens")
}

// PG returns a connection pool to a named monitored PostgreSQL service
// ("pg" for a standalone topology, "pg-primary"/"pg-standby" for
// primary-standby). These containers use the default postgres/postgres
// credentials, matching test/compose/topo-*.yml.
func (h *Harness) PG(t *testing.T, service string) *pgxpool.Pool {
	t.Helper()
	return h.pgPool(t, service, "postgres", "postgres", "postgres")
}

// pgPool resolves service's published port (caching it and the resulting
// pool for the lifetime of the harness) and connects.
func (h *Harness) pgPool(t *testing.T, service, user, password, dbname string) *pgxpool.Pool {
	t.Helper()
	h.poolMu.Lock()
	defer h.poolMu.Unlock()
	if pool, ok := h.pools[service]; ok {
		return pool
	}

	port, err := h.getServicePort(service, 5432)
	if err != nil {
		t.Fatalf("resolve %s port: %v", service, err)
		return nil
	}

	dsn := fmt.Sprintf("postgres://%s:%s@localhost:%d/%s?sslmode=disable", user, password, port, dbname)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse %s dsn: %v", service, err)
		return nil
	}
	// The pool outlives the port it was built with. docker compose publishes
	// a new host port on every start of a container, so a cached pool would
	// keep dialing a dead port after a restart. Re-resolving on every new
	// connection lets the pool reconnect by itself, including for a holder
	// that keeps using the same pool across the restart.
	cfg.BeforeConnect = func(ctx context.Context, cc *pgx.ConnConfig) error {
		port, err := h.getServicePort(service, 5432)
		if err != nil {
			return fmt.Errorf("resolve %s port: %w", service, err)
		}
		cc.Port = uint16(port)
		return nil
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("connect to %s: %v", service, err)
		return nil
	}
	h.pools[service] = pool
	return pool
}

// Exec runs a command inside a named service container.
func (h *Harness) Exec(service string, argv ...string) (string, error) {
	args := []string{"compose", "-p", h.projectName, "exec", "-T", service}
	args = append(args, argv...)
	cmd := exec.Command("docker", args...)
	cmd.Dir = h.composeDir
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// ExecAs runs a command inside a named service container as a specific
// user — needed for anything postgres-privileged (e.g. `pg_ctl promote`,
// which refuses outright to run as the container's default root user:
// "pg_ctl: cannot be run as root").
func (h *Harness) ExecAs(service, user string, argv ...string) (string, error) {
	args := []string{"compose", "-p", h.projectName, "exec", "-T", "-u", user, service}
	args = append(args, argv...)
	cmd := exec.Command("docker", args...)
	cmd.Dir = h.composeDir
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// Compose runs a docker-compose command.
func (h *Harness) Compose(argv ...string) error {
	// In binary mode, the pglens-agent service doesn't exist (it's a host
	// subprocess). Translate every lifecycle operation used by scenarios to
	// the equivalent subprocess operation. A stop/kill is intentionally
	// terminal until a later start/up, which is how UI and command tests
	// exercise the agent-down state.
	if h.agentMode == AgentModeBinary && composeHasService(argv, "pglens-agent") {
		switch argv[0] {
		case "stop", "kill":
			return h.stopAgentBinary()
		case "restart":
			if err := h.stopAgentBinary(); err != nil {
				return fmt.Errorf("restart pglens-agent binary: %w", err)
			}
			return h.startAgentBinary()
		case "start", "up":
			if h.agentBinaryRunning() {
				return nil
			}
			if h.agentCmd != nil {
				if err := h.stopAgentBinary(); err != nil {
					return fmt.Errorf("reap pglens-agent binary: %w", err)
				}
			}
			return h.startAgentBinary()
		}
	}
	_, err := h.composeOutput(argv...)
	if err != nil {
		return err
	}
	// docker compose reassigns a NEW ephemeral host port on every "start" of
	// a container, even the SAME container ID — verified live: both
	// `kill -SIGKILL`+`start` and `stop`+`start` moved the published port.
	// Container-mode agents are unaffected (they reach targets/server via
	// stable internal docker DNS names), but a binary-mode agent's config
	// bakes in the HOST port resolved once at startAgentBinary() time, so a
	// scenario that restarts "pg"/"pg-primary"/"pg-standby"/"pglens-server"
	// mid-test silently strands it pointed at a now-dead port forever (this
	// is what made SYS-RESET-001 and SYS-NET-001 hang to their own timeout
	// under AGENT_MODE=binary: "connection refused" on the stale port,
	// never recovering). Re-resolve and, if a tracked port moved, restart
	// the agent subprocess so it reconnects.
	// The published-port churn above is not a binary-agent problem alone: the
	// harness's own API clients bake the host port into their base URL at
	// Start time, so a scenario that stops and starts pglens-server leaves
	// every one of them pointed at a dead port. Nothing noticed while no
	// assertion ran against the API after such a restart; the end-of-scenario
	// /metrics scrape does, and reported "connection refused" against a
	// server that was up and healthy.
	if len(argv) >= 2 && argv[0] == "start" && argv[1] == "pglens-server" {
		h.reconcileServerPorts()
	}
	if h.agentMode == AgentModeBinary && len(argv) >= 2 && argv[0] == "start" {
		return h.reconcileAgentBinaryPort(argv[1])
	}
	return nil
}

// reconcileServerPorts re-resolves every published pglens-server port and
// repoints the harness's API clients at them. Best effort: a scenario that
// stopped the server for good has no ports to resolve, and that is not an
// error here — the caller's own assertions decide what an unreachable server
// means.
func (h *Harness) reconcileServerPorts() {
	ports, err := h.getServicePorts("pglens-server", 8080)
	if err != nil || len(ports) == 0 {
		return
	}
	h.serverPorts = ports
	h.serverPort = ports[0]
	if h.apiClient != nil {
		h.apiClient.baseURL = fmt.Sprintf("http://localhost:%d", ports[0])
	}
	for i, c := range h.apiClients {
		if i >= len(ports) {
			break
		}
		c.baseURL = fmt.Sprintf("http://localhost:%d", ports[i])
	}
}

// reconcileAgentBinaryPort re-resolves the host port for a compose service
// the binary-mode agent (or the harness's own API client) depends on and, if
// it changed since the agent's config was last written, rewrites the config
// and restarts the agent subprocess. See the comment in Compose for why this
// is necessary. A no-op for services the binary-mode agent has no config
// entry for.
func (h *Harness) reconcileAgentBinaryPort(service string) error {
	switch service {
	case "pg", "pg-primary", "pg-standby", "pglens-server":
	default:
		return nil
	}

	newPrimaryPort := h.agentPrimaryPort
	newStandbyPort := h.agentStandbyPort
	newServerPort := h.agentServerPort

	switch service {
	case "pg", "pg-primary":
		port, err := h.getServicePort(service, 5432)
		if err != nil {
			return fmt.Errorf("re-resolve %s port: %w", service, err)
		}
		newPrimaryPort = port
	case "pg-standby":
		port, err := h.getServicePort("pg-standby", 5432)
		if err != nil {
			return fmt.Errorf("re-resolve pg-standby port: %w", err)
		}
		newStandbyPort = port
	case "pglens-server":
		port, err := h.getServicePort("pglens-server", 8080)
		if err != nil {
			return fmt.Errorf("re-resolve pglens-server port: %w", err)
		}
		newServerPort = port
		h.serverPort = port
		if h.apiClient != nil {
			h.apiClient.baseURL = fmt.Sprintf("http://localhost:%d", port)
		}
	}

	if newPrimaryPort == h.agentPrimaryPort && newStandbyPort == h.agentStandbyPort && newServerPort == h.agentServerPort {
		return nil // port unchanged, nothing to reconnect
	}

	if !h.agentBinaryRunning() {
		if h.agentCmd != nil {
			_ = h.stopAgentBinary()
		}
		return nil // agent subprocess not started yet
	}
	if err := h.stopAgentBinary(); err != nil {
		return fmt.Errorf("stop agent subprocess for port reconcile: %w", err)
	}
	return h.startAgentBinary()
}

func composeHasService(argv []string, service string) bool {
	if len(argv) < 2 {
		return false
	}
	for _, arg := range argv[1:] {
		if arg == service {
			return true
		}
	}
	return false
}

func (h *Harness) agentBinaryRunning() bool {
	return h.agentCmd != nil && h.agentCmd.Process != nil && h.agentCmd.ProcessState == nil
}

func (h *Harness) stopAgentBinary() error {
	if h.agentCmd == nil {
		return nil
	}
	cmd := h.agentCmd
	if cmd.Process != nil && cmd.ProcessState == nil {
		// The child is owned by the harness; a concurrent exit is harmless and
		// is reaped below. Ignoring Kill's race-prone error avoids turning a
		// legitimate already-exited subprocess into a scenario failure.
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
	if h.agentLogFile != nil {
		_ = h.agentLogFile.Close()
		h.agentLogFile = nil
	}
	h.agentCmd = nil
	return nil
}

// Logs returns a service's captured stdout/stderr (docker compose logs).
func (h *Harness) Logs(service string) (string, error) {
	return h.composeOutput("logs", "--no-color", service)
}

// KillServerReplica terminates the pglens-server replica that holds the alert
// engine's advisory lock, then waits until another replica has taken the lock.
// Killing an arbitrary replica would be a failover only half the time, and a
// service-level compose kill would terminate both replicas, so one container
// id is resolved and killed with Docker directly.
func (h *Harness) KillServerReplica(t *testing.T) error {
	t.Helper()
	out, err := h.composeOutput("ps", "-q", "--status", "running", "pglens-server")
	if err != nil {
		return err
	}
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return fmt.Errorf("no pglens-server replica is running")
	}
	leader, err := h.alertLeaderReplica(t, ids)
	if err != nil {
		return err
	}
	if leader == "" {
		return fmt.Errorf("no running pglens-server replica holds the alert engine lock")
	}
	cmd := exec.Command("docker", "kill", leader)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker kill %s: %w, output: %s", leader, err, output)
	}
	return h.awaitAlertFailover(t, leader, ids)
}

// alertLeaderReplica returns the id, among ids, of the replica whose address
// holds the alert engine's lock, or "" when none does. The lock lives on the
// store database, so the holder's client address is a replica's address.
func (h *Harness) alertLeaderReplica(t *testing.T, ids []string) (string, error) {
	t.Helper()
	_, addr, err := AdvisoryLockHolder(context.Background(), h.DB(t), AlertLockName)
	if err != nil {
		return "", err
	}
	if addr == "" {
		return "", nil
	}
	for _, id := range ids {
		ips, err := containerIPs(id)
		if err != nil {
			return "", err
		}
		for _, ip := range ips {
			if ip == addr {
				return id, nil
			}
		}
	}
	return "", nil
}

// awaitAlertFailover waits, for a bounded time, until a replica other than
// killed holds the alert engine's lock. The engine ticks every 2 seconds and
// the lock is released when the killed replica's connection closes, so a
// failover completes within a few ticks. The bound is a clock deadline, not the
// scenario context, so a stuck failover fails here rather than after minutes.
func (h *Harness) awaitAlertFailover(t *testing.T, killed string, ids []string) error {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		holder, err := h.alertLeaderReplica(t, ids)
		if err == nil && holder != "" && holder != killed {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("no failover within 60s: %w", err)
			}
			return fmt.Errorf("no failover within 60s: alert engine lock holder is %q", holder)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// containerIPs returns the addresses a container has on its networks.
func containerIPs(id string) ([]string, error) {
	out, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", id).Output()
	if err != nil {
		return nil, fmt.Errorf("docker inspect %s: %w", id, err)
	}
	return strings.Fields(string(out)), nil
}

// Workload runs test/workload (workloadctl) as a host subprocess with the
// given CLI args (e.g. "lock-storm", "--sessions", "50", "--dsn", dsn) and
// returns its combined output — the tool's own JSON report on success.
// test/workload has no compose service or Dockerfile of its own; it runs on
// the host, exactly like the test process itself, which is why callers pass
// a DSN pointed at a service's published port (see pg.Config().ConnConfig,
// already used this way by SYS-ASH-001) rather than a container-internal
// hostname. The binary is built once per Harness and cached.
func (h *Harness) Workload(args ...string) (string, error) {
	h.workloadMu.Lock()
	defer h.workloadMu.Unlock()

	if h.workloadBin == "" {
		bin := filepath.Join(h.t.TempDir(), "workloadctl")
		buildCmd := exec.Command("go", "build", "-o", bin, "./test/workload")
		buildCmd.Dir = filepath.Join(h.composeDir, "..", "..")
		if out, err := buildCmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("build test/workload: %w, output: %s", err, out)
		}
		h.workloadBin = bin
	}

	cmd := exec.Command(h.workloadBin, args...)
	// workloadctl is a host subprocess. Ensure an abruptly terminated E2E
	// runner cannot leave a long-running workload orphaned against the test
	// database; normal completion and the existing harness cleanup are
	// unchanged.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("workloadctl %s: %w, output: %s", strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

// composeOutput runs a docker-compose command and returns its trimmed
// output. Compose files are always included: some subcommands (`up`,
// notably `--force-recreate`) require them outright ("no configuration
// file provided" otherwise — found live running SYS-AGENT-002, the first
// scenario to call Compose("up", ...) rather than kill/start/stop, which
// happen to work via project-label discovery without them and masked this
// gap until now); others tolerate them being present harmlessly.
func (h *Harness) composeOutput(argv ...string) (string, error) {
	args := append([]string{"compose", "-p", h.projectName}, h.composeFiles()...)
	args = append(args, argv...)
	cmd := exec.Command("docker", args...)
	cmd.Dir = h.composeDir
	if h.agentMode == AgentModeBinary {
		cmd.Env = append(os.Environ(), h.binaryComposeEnv...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker %s: %w, output: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// Scenario looks up a registered scenario (test/scenario, sub-phase 5.5) by
// ID and runs it, wiring test/scenario.Env to this harness's live DB/API/
// exec access. test/scenario does not import test/harness (that would
// cycle, since this method already imports test/scenario) — Env's fields
// are plain function values and a small locally-declared interface instead,
// satisfied by *Harness's real methods purely by structural typing.
func (h *Harness) Scenario(t *testing.T, id string) {
	t.Helper()
	s, ok := scenario.Get(id)
	if !ok {
		t.Fatalf("scenario %q is not registered", id)
	}

	// Invariant IDs cannot be checked by name, so the only way a scenario can
	// meet its declared invariants is to reach AssertInvariants. Recording the
	// call lets a passing Run that never made it fail instead.
	invariantsChecked := false
	env := &scenario.Env{
		T:    t,
		DB:   h.DB(t),
		PG:   func(service string) *pgxpool.Pool { return h.PG(t, service) },
		API:  h.apiClient,
		APIs: make([]scenario.APIClient, 0, len(h.apiClients)),
		MockReceiverURL: func() string {
			if h.mockPort == 0 {
				return ""
			}
			return fmt.Sprintf("http://localhost:%d", h.mockPort)
		}(),
		AgentHealthz: h.AgentHealthz,
		Exec:         h.Exec,
		ExecAs:       h.ExecAs,
		Compose:      h.Compose,
		Logs:         h.Logs,
		Workload:     h.Workload,
		Toxic: func(link scenario.ToxicLink, tox scenario.ToxicPayload) (scenario.RemoveFunc, error) {
			hLink := LinkAgentToPG(link.Service)
			if link.Kind == "server" {
				hLink = LinkAgentToServer()
			}
			remove, err := h.Toxic(hLink, toxicAdapter{tox})
			if err != nil {
				return nil, err
			}
			return scenario.RemoveFunc(remove), nil
		},
		AssertInvariants: func(t *testing.T) {
			invariantsChecked = true
			budget := DefaultMetricBudget()
			if s.Expect.MaxSeriesPerInstance > 0 {
				budget.MaxSeriesPerInstance = s.Expect.MaxSeriesPerInstance
			}
			h.AssertInvariantsWithBudget(t, budget)
		},
		AssertConnectionCeiling: func(t *testing.T, service string, databases int) {
			AssertConnectionCeiling(context.Background(), t, h.PG(t, service), databases)
		},
		KillServerReplica: func() error { return h.KillServerReplica(t) },
	}
	for _, api := range h.apiClients {
		env.APIs = append(env.APIs, api)
	}
	if len(env.APIs) == 0 {
		env.APIs = append(env.APIs, h.apiClient)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	// The window for declared events opens on the store's clock before Run
	// starts. checkDeclaredEvents says why that clock bounds every event the
	// scenarios declare.
	var runStart time.Time
	if err := env.DB.QueryRow(ctx, `SELECT now()`).Scan(&runStart); err != nil {
		t.Fatalf("scenario %s: read the store clock: %v", id, err)
	}
	if err := s.Run(ctx, env); err != nil {
		t.Fatalf("scenario %s (%s) failed: %v", id, s.Title, err)
	}
	if s.UnverifiedInvariants(invariantsChecked) {
		t.Errorf("scenario %s declares invariants %v but never called AssertInvariants", id, s.Expect.Invariants)
	}
	checkDeclaredEvents(t, s, env.DB, runStart)
}

// checkDeclaredEvents fails the test for each event type the scenario declares
// that the store holds no event of since the run began. The server writes
// events asynchronously, so the window is polled for a minute before it fails.
// Run has normally waited for them already.
//
// The window is safe because the store's now() and the time every declared
// event is stamped with come from one clock. The compose containers share the
// host kernel clock. The writers stamp with that clock: the staleness evaluator
// (agent_down, no_primary_in_cluster, slot_inactive), the topology engine
// (failover_detected, split_brain_detected, orphan_standby) and the inventory
// (duplicate_instance_suspected). counter_reset_detected carries the agent's
// sample time, and no scenario that declares an event skews the agent: the
// clock-skew topology declares none. An event is therefore
// stamped when the condition that Run produced takes effect, after the window
// opened.
func checkDeclaredEvents(t *testing.T, s scenario.Scenario, pool *pgxpool.Pool, since time.Time) {
	t.Helper()
	count := func(eventType string) (int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var n int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type=$1 AND ts >= $2`, eventType, since).Scan(&n)
		return n, err
	}
	Eventually(t, time.Minute, func() error {
		missing, err := s.MissingEvents(count)
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return fmt.Errorf("scenario %s declares events %v but the run produced no %v", s.ID, s.Expect.Events, missing)
		}
		return nil
	})
}

// cleanup removes the stack and releases resources.
func (h *Harness) cleanup() {
	h.cleanMu.Lock()
	defer h.cleanMu.Unlock()
	if h.cleaned {
		return
	}
	h.cleaned = true

	// Stop the binary-mode agent subprocess before anything else — Dump has
	// already run by the time cleanup() is called (both are part of the same
	// t.Cleanup registered at the top of Start()), so this is safe to tear
	// down now, unlike a separate, earlier-registered cleanup would be (see
	// startAgentBinary's own comment on why it doesn't use h.t.TempDir()).
	if h.agentCmd != nil && h.agentCmd.Process != nil {
		_ = h.agentCmd.Process.Kill()
		_ = h.agentCmd.Wait()
	}
	if h.agentLogFile != nil {
		_ = h.agentLogFile.Close()
	}
	if h.agentRunDir != "" {
		_ = os.RemoveAll(h.agentRunDir)
	}

	// Close all pools
	h.poolMu.Lock()
	for _, pool := range h.pools {
		if pool != nil {
			pool.Close()
		}
	}
	h.pools = make(map[string]*pgxpool.Pool)
	h.poolMu.Unlock()

	// Stop and remove the compose stack. The harness is assembled from
	// multiple fragment files, so teardown must use the same complete file set
	// as startup; without it Docker Compose can treat down as a no-op and
	// leak the scenario's containers, networks and volumes into later tests.
	args := append([]string{"compose", "-p", h.projectName}, h.composeFiles()...)
	args = append(args, "down", "-v")
	cmd := exec.Command("docker", args...)
	cmd.Dir = h.composeDir
	_ = cmd.Run() // Ignore errors; best-effort cleanup
}

// composeDirectory returns the path to test/compose
func composeDirectory() string {
	// Find repo root relative to this file
	_, thisFile, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(thisFile), "../compose")
}
