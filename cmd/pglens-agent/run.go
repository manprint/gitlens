package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/manprint/pglens/internal/agent"
	"github.com/manprint/pglens/internal/agent/buffer"
	"github.com/manprint/pglens/internal/check"
	"github.com/manprint/pglens/internal/clock"
	"github.com/manprint/pglens/internal/host"
	"github.com/manprint/pglens/internal/pgtype"
	"github.com/manprint/pglens/internal/wire"
)

// clockSkewWarnThreshold is the |skew| beyond which the agent logs a
// one-time warning (internal/server/ingest.go's maxSampleAge, 12h, is what
// actually governs whether a sample is ever rejected for being stale).
const clockSkewWarnThreshold = 60 * time.Second

// runAgentCommand is the agent's default mode: load config, monitor every
// configured target, push envelopes to the server on push_interval, serve
// /healthz. This is what the container's ENTRYPOINT with no arguments runs.
func runAgentCommand(args []string) {
	fs := flag.NewFlagSet("pglens-agent run", flag.ExitOnError)
	configPath := fs.String("config", envOr("PGLENS_CONFIG", "/etc/pglens/agent.yaml"), "path to the agent config file")
	_ = fs.Parse(args) // flag.ExitOnError: Parse never returns on failure

	// The process start, reported on every push until the agent restarts: the
	// server measures the checks' first runs from it (D22d).
	startedAt := time.Now().UTC()

	cfg, err := agent.LoadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: load config %s: %v\n", *configPath, err)
		os.Exit(1)
	}

	// internal/agent/conn.go's ensureCache actually reads the identity file
	// path from PGLENS_IDENTITY_PATH, not from cfg.IdentityPath — the config
	// field is validated as required (agent.LoadConfig) and documented, but
	// was never actually wired to anything: every deployment has silently
	// run on the env var's own hardcoded default
	// ("/var/lib/pglens/identity.json") this whole time, which happens to
	// equal every existing container config's identity_path by coincidence
	// (the container mounts its identity volume there), masking the gap
	// completely. Found live implementing AgentModeBinary — the first
	// deployment mode where identity_path legitimately points somewhere
	// else (a host temp directory), which made ensureCache fail to open the
	// identity store on every single attempt, forever, with no rate limit
	// distinguishable from a real connectivity problem. Setting the env var
	// here (only if not already set) makes the config file the real source
	// of truth for every mode, while preserving an explicit override for
	// anyone already relying on the env var directly — the same
	// override-wins precedent PGLENS_BOOTSTRAP_TOKEN already established.
	if os.Getenv("PGLENS_IDENTITY_PATH") == "" {
		_ = os.Setenv("PGLENS_IDENTITY_PATH", cfg.IdentityPath)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clk := clock.System()
	// PGLENS_DEBUG_CLOCK_OFFSET simulates a misconfigured system clock (e.g.
	// NTP drift) without touching the container's real time — a signed
	// Go duration string, e.g. "-5m" for a clock 5 minutes behind. Not a
	// real deployment knob (no production reason to lie about the agent's
	// own clock); exists so SYS-AGENT-004 can exercise clock-skew detection
	// against a real, injectable clock instead of the host's actual time.
	if raw := os.Getenv("PGLENS_DEBUG_CLOCK_OFFSET"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			clk = clock.WithOffset(clk, d)
		} else {
			fmt.Fprintf(os.Stderr, "warning: invalid PGLENS_DEBUG_CLOCK_OFFSET %q: %v\n", raw, err)
		}
	}
	pusher := agent.NewPusher(cfg.Server.URL, cfg.GetToken(), clk)

	buf, err := openAgentBuffer(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: open buffer: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = buf.Close() }()
	pusher.SetBuffer(buf)

	// Start liveness before target initialization. A target connection can
	// legitimately take longer than Docker's healthcheck grace period; the
	// agent is still alive and must expose its health while it retries.
	healthzAddr := envOr("PGLENS_HEALTHZ_LISTEN", ":9187")
	healthSrv := &http.Server{
		Addr:    healthzAddr,
		Handler: pusher.HealthzHandler(),
		// A liveness endpoint with no timeouts is a free slot leak: any peer
		// that opens a connection and never finishes its request headers
		// pins a goroutine for the lifetime of the process (Slowloris).
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 16,
	}
	go func() {
		if err := healthSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "healthz server: %v\n", err)
		}
	}()

	// Accumulate scrape results per target between push cycles, build a
	// wire.Envelope per cycle, and hand it to the pusher. Push failures stay
	// queued in the pusher's disk-backed buffer (SetBuffer above) for the
	// at-least-once/crash-durability contract; the collection loop itself
	// never blocks on the network either way, since Pusher.Push runs on its
	// own ticker, independent of the schedule's results drain (scheduleSet).
	var mu sync.Mutex
	pending := map[string][]wire.Result{}                        // target name -> results since last flush
	lastEdgeState := &edgeStates{byName: map[string]edgeState{}} // target name -> last actual replication_receiver reading, across cycles with none
	ashEnabled := map[string]bool{}                              // target name -> whether the dedicated ASH sampler actually started for it
	scheduledDBs := map[string]map[string]bool{}                 // target name -> databases its database-scoped checks run for

	configureChecks(cfg)
	flags := newAgentFlagsState(cfg)
	managers := make([]*agent.Manager, 0, len(cfg.Targets))
	var ashStops []func()
	for _, tc := range cfg.Targets {
		connOpts, err := connOptionsFromConfig(tc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: target %s: %v\n", tc.Name, err)
			os.Exit(1)
		}
		mgr, err := agent.NewManager(ctx, tc.Name, tc.DSN, connOpts, clk)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: connect target %s: %v\n", tc.Name, err)
			os.Exit(1)
		}
		managers = append(managers, mgr)
	}
	waitForTargets(ctx, managers, targetReadyTimeout)
	go warnSuperuserTargets(ctx, os.Stderr, managers)
	// The agent's own switches for the monitoring readiness view, at start
	// and hourly. The configuration is read once per process, so a changed
	// agent.yaml reaches the server with the restart that applies it.
	flags.queueAll(&mu, pending, clk.Now())
	go func() {
		ticker := clk.NewTicker(agentFlagsInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C():
				flags.queueAll(&mu, pending, clk.Now())
			case <-ctx.Done():
				return
			}
		}
	}()
	for i, tc := range cfg.Targets {
		// &mu, not "nothing": startASH below launches a goroutine that writes
		// `pending` under this mutex, and it does so for target N while this
		// loop is still setting up target N+1. Writing the same map unlocked
		// here is a concurrent map write, which the Go runtime turns into an
		// unrecoverable crash of the agent — reachable on any multi-target
		// config, invisible on the single-target ones every fixture uses.
		ashStop, enabled := startASH(ctx, managers[i], tc.Name, cfg.Checks["ash"], cfg.Checks["watch"], clk, &mu, pending)
		ashStops = append(ashStops, ashStop)
		ashEnabled[tc.Name] = enabled
		startLogs(ctx, managers[i], tc, cfg, clk, &mu, pending, os.Stderr)
	}
	if cfg.HostEnabled() {
		collector := host.NewCollector(cfg.HostProcPath(), cfg.HostSysPath())
		// Host metrics belong to the targets on this host. Their data
		// directories (SHOW data_directory) say which filesystem to measure;
		// targets sharing one are measured once.
		local := make(map[string]*agent.Manager)
		var localNames []string
		for i, tc := range cfg.Targets {
			if agent.TargetIsLocal(tc) {
				local[tc.Name] = managers[i]
				localNames = append(localNames, tc.Name)
			}
		}
		warner := newDiskWarner(os.Stderr)
		trackers := processTrackers(cfg, collector, func(i int) processQuerier { return managerProcessQuerier{managers[i]} }, newHourlyWarner(os.Stderr, clk.Now))
		go func() {
			ticker := clk.NewTicker(cfg.GetHostInterval())
			defer ticker.Stop()
			collect := func() {
				if len(localNames) == 0 {
					return
				}
				buckets := groupTargetsByDataDir(localNames, hostDataDirs(ctx, local, warner))
				collectHostByDataDir(ctx, collector, buckets, warner, os.Stderr, func(target string, sample host.Sample) {
					now := clk.Now()
					changed, ok := flags.observeHost(target, sample, now)
					mu.Lock()
					pending[target] = append(pending[target], hostWireResult(sample, now))
					if ok {
						pending[target] = append(pending[target], changed)
					}
					mu.Unlock()
				})
				collectProcesses(ctx, trackers, clk.Now(), func(target string, r wire.Result) {
					mu.Lock()
					pending[target] = append(pending[target], r)
					mu.Unlock()
				})
			}
			collect()
			for {
				select {
				case <-ticker.C():
					collect()
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	schedules := newScheduleSet(ctx, cfg, clk, managers, &mu, pending, scheduledDBs)
	if err := schedules.start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "error: start scheduler: %v\n", err)
		os.Exit(1)
	}
	go schedules.run()
	coverage := agentCoverage{startedAt: startedAt, intervals: schedules.checkIntervals}

	// Commands are long-polled once per agent, independently from the check
	// scheduler. Executors are registered by the command-executor phases; the
	// dispatcher itself is wired here so commands.enabled=false can disable all
	// polling without affecting scheduled collection.
	if len(managers) > 0 {
		dispatcher := agent.NewDispatcher(cfg.Server.URL, cfg.GetToken(), managers[0].AgentID(), cfg.CommandsEnabled())
		dispatcher.AddExecutor(agent.NewExplainExecutor())
		dispatcher.AddExecutor(agent.NewCancelExecutor())
		dispatcher.AddExecutor(agent.NewTerminateExecutor())
		dispatcher.AddExecutor(agent.NewPgstattupleExecutor())
		dispatcher.AddExecutor(agent.NewIndexCheckExecutor())
		for i, mgr := range managers {
			// A target whose identity cannot be read has no instance id to poll
			// commands for, so it is not registered under the nil id.
			if mgr.InstanceID() == uuid.Nil {
				fmt.Fprintf(os.Stderr, "warning: target %s has no instance id, its commands are not polled until the agent restarts\n", mgr.Database())
				continue
			}
			dispatcher.AddTarget(mgr.InstanceID(), mgr, cfg.Targets[i].AllowExplainAnalyze, cfg.Targets[i].AllowSignal)
		}
		go dispatcher.Run(ctx)
	}

	pushInterval := cfg.GetParsedPushInterval()
	pushTicker := clk.NewTicker(pushInterval)
	defer pushTicker.Stop()
	flushesEnded := make(chan struct{})
	go func() {
		defer close(flushesEnded)
		for {
			select {
			case <-ctx.Done():
				return
			case <-pushTicker.C():
				flushEnvelope(ctx, managers, &mu, pending, lastEdgeState, ashEnabled, scheduledDBs, coverage, pusher) //nolint:contextcheck // flushEnvelope reads what Manager caches at connect time; the accessors take no context
			}
		}
	}()
	go func() {
		pushLoopTicker := clk.NewTicker(1 * time.Second)
		defer pushLoopTicker.Stop()
		skewWarned := false
		revokedStopped := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-pushLoopTicker.C():
				_ = pusher.Push(ctx)
				// clockSkewWarnThreshold is well below maxSampleAge (12h,
				// internal/server/ingest.go) — samples still get accepted at
				// this level, this is purely an operator-facing signal that
				// something (usually NTP) is wrong.
				if skew := pusher.ClockSkew(); !skewWarned && (skew > clockSkewWarnThreshold || skew < -clockSkewWarnThreshold) {
					fmt.Fprintf(os.Stderr, "warning: clock skew detected: agent clock differs from server by %v\n", skew)
					skewWarned = true
				}
				// A revoked agent stops collecting: the server will reject
				// every future push anyway (SYS-AGENT-005), so continuing to
				// scrape targets only wastes connections. Stops the
				// scheduler only, not the per-target ASH samplers, which the
				// shutdown stops (closeTargets): the checks drive the bulk of
				// what gets pushed.
				if !revokedStopped && pusher.HealthState() == agent.HealthRevoked {
					fmt.Fprintf(os.Stderr, "warning: agent revoked by server, stopping collection\n")
					schedules.stop()
					revokedStopped = true
				}
			}
		}
	}()

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	<-ch

	cancel()
	schedules.stop()
	// A flush in progress ends too, and gives back the results it could not send.
	waitFor(shutdownDrainTimeout, schedules.drained(), flushesEnded)

	// Everything collected since the last push tick lives only in `pending`.
	// Without this flush a SIGTERM silently discarded up to one full
	// push_interval of already-scraped data — the one window the disk buffer
	// cannot protect, because the envelope had not been built yet. Queue()
	// only writes to the local buffer, so this is bounded disk I/O, not a
	// network round trip, and the records are delivered on the next start.
	flushCtx, flushCancel := context.WithTimeout(context.Background(), shutdownFlushTimeout)
	defer flushCancel()
	flushEnvelope(flushCtx, managers, &mu, pending, lastEdgeState, ashEnabled, scheduledDBs, coverage, pusher) //nolint:contextcheck // flushEnvelope reads what Manager caches at connect time; the accessors take no context

	closeCtx, closeCancel := context.WithTimeout(context.Background(), shutdownCloseTimeout)
	defer closeCancel()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = healthSrv.Shutdown(closeCtx)
		closeTargets(ashStops, managers)
	}()
	// Past the limit the process ends and the kernel closes what is still open.
	waitFor(shutdownCloseTimeout, closed)
}

// waitFor returns when every channel is closed, or after limit.
func waitFor(limit time.Duration, ended ...<-chan struct{}) {
	timeout := time.After(limit)
	for _, c := range ended {
		select {
		case <-c:
		case <-timeout:
			return
		}
	}
}

// The stop of the agent, step by step: the checks in flight end, the results
// not pushed yet go to the disk buffer, the connections close. Together the
// steps stay under the 10 seconds Docker gives a container before it kills it,
// whatever a target does. pgx alone would wait longer: closing a connection
// whose server stopped answering takes it up to 15 seconds to cancel the
// statement and as long again to say goodbye.
const (
	shutdownDrainTimeout = 2 * time.Second
	shutdownFlushTimeout = 4 * time.Second
	shutdownCloseTimeout = 2 * time.Second
)

// closeTargets stops the ASH samplers before it closes the managers. A sampler
// holds a pooled connection for its whole run, and pgxpool.Close waits for
// every acquired connection to be released, so closing a manager first blocked
// the agent on shutdown until SIGKILL.
func closeTargets(ashStops []func(), managers []*agent.Manager) {
	for _, stop := range ashStops {
		stop()
	}
	for _, mgr := range managers {
		mgr.Close()
	}
}

// agentSelfResult reports the agent's own delivery health as ordinary ingest
// metrics, attached to every instance in the envelope.
//
// pglens_samples_dropped_rate is the metric the agent_buffer_full Tier 0 rule
// compares, and nothing produced it: no check emits a pglens_* metric and the
// agent's buffer counters never left the agent's own /healthz body, so the
// rule could not fire however full the buffer got. The agent is the only
// party that can observe this, so it ships it like any other gauge.
func agentSelfResult(pusher *agent.Pusher, now time.Time) wire.Result {
	r := wire.Result{Check: "agent_self", TS: now}
	if pusher == nil {
		return r
	}
	r.Metrics = append(r.Metrics, wire.Metric{
		Name:  "pglens_samples_dropped_rate",
		Value: pusher.SamplesDroppedRate(now),
		Kind:  "gauge",
	})
	return r
}

func hostWireResult(s host.Sample, now time.Time) wire.Result {
	r := wire.Result{Check: "host", TS: now}
	add := func(name string, v *uint64) {
		if v != nil {
			r.Metrics = append(r.Metrics, wire.Metric{Name: name, Value: float64(*v), Kind: "gauge"})
		}
	}
	addFloat := func(name string, v *float64) {
		if v != nil {
			r.Metrics = append(r.Metrics, wire.Metric{Name: name, Value: *v, Kind: "gauge"})
		}
	}
	addInt := func(name string, v *int) {
		if v != nil {
			r.Metrics = append(r.Metrics, wire.Metric{Name: name, Value: float64(*v), Kind: "gauge"})
		}
	}
	add("host_mem_total_bytes", s.MemTotalBytes)
	add("host_mem_available_bytes", s.MemAvailableBytes)
	add("host_swap_total_bytes", s.SwapTotalBytes)
	add("host_swap_used_bytes", s.SwapUsedBytes)
	addInt("host_cpu_count", s.CPUCount)
	addFloat("host_cpu_used_ratio", s.CPUUsedRatio)
	addFloat("host_load1", s.Load1)
	addFloat("host_load5", s.Load5)
	addFloat("host_load15", s.Load15)
	// An unmeasurable data directory sends no disk metric rather than a
	// partial or stale one.
	if s.DiskUnavailable == "" {
		add("host_disk_total_bytes", s.DiskTotalBytes)
		add("host_disk_free_bytes", s.DiskFreeBytes)
	}
	if s.DiskUnavailable == "" && s.DiskTotalBytes != nil && *s.DiskTotalBytes > 0 && s.DiskFreeBytes != nil {
		ratio := float64(*s.DiskFreeBytes) / float64(*s.DiskTotalBytes)
		addFloat("host_disk_free_ratio", &ratio)
	}
	source := map[string]float64{"host": 0, "cgroup_v1": 1, "cgroup_v2": 2}[s.Source]
	r.Metrics = append(r.Metrics, wire.Metric{Name: "host_metrics_source", Value: source, Kind: "gauge"})
	return r
}

// agentFlagsInterval is how often the agent repeats every target's
// agent_flags fact, so a server that lost it (or started after the agent)
// has it again within the hour.
const agentFlagsInterval = time.Hour

// agentFlagsWireResult is the agent_flags result of one target: switches of
// the resolved configuration, never read from the database, and the data
// directory readability of the last host collection (nil until one knew the
// data directory). It carries no secret and no path.
func agentFlagsWireResult(cfg *agent.Config, target agent.TargetConfig, dataDirReadable *bool, now time.Time) wire.Result {
	flags := wire.AgentFlags{
		CommandsEnabled:       boolPtr(cfg.CommandsEnabled()),
		AllowSignal:           boolPtr(target.AllowSignal),
		ByApplication:         activityByApplication(),
		SessionQueryText:      locksSessionQueryText(),
		HostLocal:             boolPtr(cfg.HostEnabled() && agent.TargetIsLocal(target)),
		DataDirectoryReadable: dataDirReadable,
		LogsEnabled:           boolPtr(cfg.Checks[agent.LogsCheck].LogsEnabled()),
	}
	// A struct of booleans always marshals.
	raw, _ := json.Marshal(flags)
	return wire.Result{Check: wire.AgentFlagsCheck, TS: now, Facts: []wire.Fact{{Kind: wire.AgentFlagsFact, Key: wire.AgentFlagsKey, ValueJSON: raw}}}
}

// activityByApplication is the by_application value the activity check runs
// with (after configureChecks), not the configuration key alone: a key the
// configuration does not name leaves the check's own default. Nil when the
// check is not registered or does not report it.
func activityByApplication() *bool {
	for _, c := range check.All() {
		if c.Name() != "activity" {
			continue
		}
		if r, ok := c.(interface{ ByApplicationEnabled() bool }); ok {
			return boolPtr(r.ByApplicationEnabled())
		}
	}
	return nil
}

// locksSessionQueryText is the checks.locks.session_query_text value the locks
// check runs with, like activityByApplication. Nil when the check is not
// registered or does not report it.
func locksSessionQueryText() *bool {
	for _, c := range check.All() {
		if c.Name() != "locks" {
			continue
		}
		if r, ok := c.(interface{ SessionQueryTextEnabled() bool }); ok {
			return boolPtr(r.SessionQueryTextEnabled())
		}
	}
	return nil
}

// agentFlagsState builds the agent_flags results of every target and keeps the
// data directory readability each one last reported.
type agentFlagsState struct {
	cfg     *agent.Config
	targets []agent.TargetConfig
	mu      sync.Mutex
	// readable is the data directory readability last reported per target
	// name; a target without an entry has reported none.
	readable map[string]bool
}

func newAgentFlagsState(cfg *agent.Config) *agentFlagsState {
	return &agentFlagsState{cfg: cfg, targets: cfg.Targets, readable: map[string]bool{}}
}

// results builds the result of every target.
func (s *agentFlagsState) results(now time.Time) map[string]wire.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]wire.Result, len(s.targets))
	for _, t := range s.targets {
		var readable *bool
		if v, ok := s.readable[t.Name]; ok {
			readable = boolPtr(v)
		}
		out[t.Name] = agentFlagsWireResult(s.cfg, t, readable, now)
	}
	return out
}

// queueAll queues the result of every target, under mu.
func (s *agentFlagsState) queueAll(mu *sync.Mutex, pending map[string][]wire.Result, now time.Time) {
	results := s.results(now)
	mu.Lock()
	defer mu.Unlock()
	for name, r := range results {
		pending[name] = append(pending[name], r)
	}
}

// observeHost records the data directory readability a host sample of target
// shows, and returns the target's result when it differs from the one last
// reported. A sample taken without the data directory (the monitoring role
// cannot read it, or reading it failed) says nothing about it.
func (s *agentFlagsState) observeHost(target string, sample host.Sample, now time.Time) (wire.Result, bool) {
	var readable bool
	switch {
	case sample.DiskUnavailable != "":
		readable = false
	case sample.DiskTotalBytes != nil:
		readable = true
	default:
		return wire.Result{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous, ok := s.readable[target]; ok && previous == readable {
		return wire.Result{}, false
	}
	for _, t := range s.targets {
		if t.Name == target {
			s.readable[target] = readable
			return agentFlagsWireResult(s.cfg, t, boolPtr(readable), now), true
		}
	}
	return wire.Result{}, false
}

func flushEnvelope(ctx context.Context, managers []*agent.Manager, mu *sync.Mutex, pending map[string][]wire.Result, lastEdgeState *edgeStates, ashEnabled map[string]bool, scheduledDBs map[string]map[string]bool, coverage agentCoverage, pusher *agent.Pusher) {
	mu.Lock()
	batch := make(map[string][]wire.Result, len(pending))
	for k, v := range pending {
		batch[k] = v
		delete(pending, k)
	}
	// The schedule set replaces each target's map under mu rather than editing
	// it, so this shallow copy is a stable view for the whole flush.
	scheduled := make(map[string]map[string]bool, len(scheduledDBs))
	for k, v := range scheduledDBs {
		scheduled[k] = v
	}
	coverage = coverage.snapshot()
	mu.Unlock()

	env := &wire.Envelope{ProtocolVersion: wire.ProtocolVersion, SentAt: time.Now(), AgentVersion: version}
	// One reading per envelope, shared by every instance in it that carries
	// results: the buffer is a process-wide resource, and SamplesDroppedRate
	// consumes the interval since the previous call.
	var selfResult *wire.Result
	// Every Manager shares the same identity.json (PGLENS_IDENTITY_PATH is
	// one path for the whole process), so any of them reports the same
	// process-wide agent_id — this was never actually sent before
	// (inventory.go silently fell back to using instance_id as a stand-in,
	// which broke per-agent identification: a multi-target agent's targets
	// each looked like a separate "agent" to the server, and SYS-AGENT-005's
	// per-agent revocation had nothing real to key off).
	if len(managers) > 0 {
		if id := managers[0].AgentID(); id != uuid.Nil { //nolint:contextcheck // Manager caches this at connect time; the accessor takes no context
			env.AgentID = id.String()
		}
	}
	// Every target gets an instance on every flush, with or without results. A
	// target whose checks are all silent (their breakers are open, or none is
	// scheduled) would otherwise stop reaching the server, which reads an
	// instance as down once InstanceStaleAfter (90 s) has passed without a push.
	// A target that cannot be reached is left out, as described in readTarget.
	readings := readTargets(ctx, managers)
	for i, mgr := range managers {
		results, reading := batch[mgr.Database()], readings[i]
		if reading.unreachable != nil && errors.Is(ctx.Err(), context.Canceled) {
			// The flush was stopped, not the target: the shutdown flush sends these.
			mu.Lock()
			pending[mgr.Database()] = append(results, pending[mgr.Database()]...)
			mu.Unlock()
			continue
		}
		if reading.unreachable != nil {
			fmt.Fprintf(os.Stderr, "warning: refresh role for %s: %v (target unreachable this cycle, omitting from envelope)\n", mgr.Database(), reading.unreachable)
			// A skip is queued once, when the schedule is built, and no later cycle
			// queues it again. Keep it for the first cycle that reaches the target,
			// with the log lines and activity samples no later cycle can read again.
			// The other results are the errors of a cycle with no live signal, and
			// they are dropped as before.
			requeueSkips(mu, pending, mgr.Database(), results)
			continue
		}
		// A target whose identity cannot be read has no cluster id or instance id
		// to report. A zero id would be stored as a real one, so the instance is
		// left out the same way as an unreachable target, and its skips wait for
		// the next cycle that can identify it.
		if !reading.identified {
			fmt.Fprintf(os.Stderr, "warning: identity for %s is not available (omitting from envelope this cycle)\n", mgr.Database())
			requeueSkips(mu, pending, mgr.Database(), results)
			continue
		}
		dbs := reportScheduled(reading.databases, scheduled[mgr.Database()])
		edges := lastEdgeState.build(mgr.Database(), mgr.InstanceID().String(), mgr.Role(), results) //nolint:contextcheck // InstanceID and Role: Manager caches these at connect time; the accessors take no context
		// Appended after the edges are built so the synthetic result cannot
		// influence topology derivation. A heartbeat carries no results at all:
		// a self reading in it would report a zero check error rate for a target
		// whose checks are silent, and that would resolve check_failing.
		if len(results) > 0 {
			if selfResult == nil {
				r := agentSelfResult(pusher, env.SentAt)
				selfResult = &r
			}
			results = append(results, *selfResult)
		}
		env.Instances = append(env.Instances, wire.Instance{
			InstanceID:      mgr.InstanceID().String(), //nolint:contextcheck // Manager caches this at connect time; the accessor takes no context
			TargetName:      mgr.TargetName(),
			ClusterID:       mgr.ClusterID().String(),      //nolint:contextcheck // same as above
			ClusterIDSource: string(mgr.ClusterIDSource()), //nolint:contextcheck // same as above
			Addr:            mgr.Addr(),
			Port:            mgr.Port(),
			PGVersion:       int(mgr.PGVersion()),    //nolint:contextcheck // same as above
			Role:            string(mgr.Role()),      //nolint:contextcheck // same as above
			PermTier:        mgr.PermTier().String(), //nolint:contextcheck // same as above
			Databases:       dbs,
			Results:         results,
			TopologyEdges:   edges,
			ASHEnabled:      boolPtr(ashEnabled[mgr.Database()]),
			AgentStartedAt:  coverage.started(),
			CheckIntervals:  coverage.intervals[mgr.Database()],
		})
	}
	// An envelope with no instance carries nothing the server stores: the
	// results of a target left out were dropped or kept for the next cycle
	// above. An agent whose targets are all unreachable would otherwise queue
	// one every cycle, a local target's host results being enough to take a
	// batch, and fill the buffer with them through an outage.
	if len(env.Instances) == 0 {
		return
	}
	pusher.Queue(env)
}

// targetReading is what a flush reads from one target before it reports it.
type targetReading struct {
	unreachable error // the target did not answer; nothing else was read
	identified  bool  // its cluster id and instance id are known
	databases   []wire.Database
}

// readTargets reads every target, together: an unreachable one holds its read
// for the whole timeout, and one after another a few of them would delay the
// envelope of the healthy targets past the push interval.
func readTargets(ctx context.Context, managers []*agent.Manager) []targetReading {
	readings := make([]targetReading, len(managers))
	var wg sync.WaitGroup
	for i, mgr := range managers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			readings[i] = readTarget(ctx, mgr)
		}()
	}
	wg.Wait()
	return readings
}

// readTarget refreshes the role, the capabilities and the databases of one
// target within 5 seconds. Shared() can wait for a pool connection, so the
// cycle is bounded independently of the agent lifetime.
//
// The role refresh runs first. An unreachable target then costs this one
// timeout, instead of its capability refresh waiting out its own before the
// role refresh reports it. Role() alone would report a permanently stale,
// cached-at-connect value — see RefreshRole's own doc comment for why this
// matters (SYS-REPL-001). A RefreshRole failure means this target could not be
// reached AT ALL this cycle — found live via SYS-REPL-003 (kill one target of a
// two-target agent, never promote the other): every scheduled check for the
// dead target still produced an error-only wire.Result every cycle, so its
// results stayed non-empty forever and its wire.Instance kept being pushed with
// a fresh `last_seen` indefinitely — the server had no way to tell "still
// alive" from "every check on it has failed for minutes," which made
// internal/server/staleness.go's no_primary_in_cluster (and agent_down, for the
// same reason) structurally unreachable for a single dead target inside an
// otherwise-healthy multi-target agent process. Skipping the whole instance
// when there is no live signal at all lets the server's own staleness clock
// start.
func readTarget(ctx context.Context, mgr *agent.Manager) targetReading {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := mgr.RefreshRole(ctx); err != nil {
		return targetReading{unreachable: err}
	}
	if mgr.ClusterID() == 0 || mgr.InstanceID() == uuid.Nil { //nolint:contextcheck // Manager caches these at connect time; the accessors take no context
		return targetReading{}
	}
	if err := mgr.RefreshCapabilities(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "warning: refresh capabilities for %s: %v\n", mgr.Database(), err)
	}
	// Discover was never being called again after startup, so
	// wire.Instance.Databases (and therefore the server's `databases` table /
	// db_budget skip_reason reporting) stayed permanently empty on every real
	// push — nothing had ever exercised this path end to end before SYS-DB-001
	// (test/scenario/db.go).
	dbs, err := mgr.Discover(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: discover databases for %s: %v\n", mgr.Database(), err)
	}
	return targetReading{identified: true, databases: dbs}
}

// warnSuperuserTargets writes one warning for each target whose monitoring role
// is a superuser. The agent still runs as configured: a superuser is refused for
// EXPLAIN ANALYZE and reported as critical by the security advisor, but nothing
// at start said so. A target that cannot be read yet is not reported here.
func warnSuperuserTargets(ctx context.Context, w io.Writer, managers []*agent.Manager) {
	for _, mgr := range managers {
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		superuser, err := mgr.SessionIsSuperuser(readCtx)
		cancel()
		if err == nil && superuser {
			_, _ = fmt.Fprintf(w, "warning: target %s connects as a superuser; the monitoring role must not be one (see deploy/sql/monitoring_user.sql), the agent runs anyway\n", mgr.Database())
		}
	}
}

// maxRequeuedResults bounds the unrepeatable results kept for a target that
// cannot be reached: at one activity window every 10 seconds and one log result
// every 15, about a quarter of an hour. The oldest go first.
const maxRequeuedResults = 150

// unrepeatable reports whether r holds data no later cycle can read again: log
// lines (the reader has moved past them), activity samples and the incidents
// the watcher captured. Every other check reads a state that its next run
// reports as well.
func unrepeatable(r wire.Result) bool {
	if r.Error != "" || r.SkipReason != "" || (len(r.Facts) == 0 && len(r.Metrics) == 0) {
		return false
	}
	return r.Check == logsCheck || r.Check == "ash"
}

// requeueUnrepeatable puts the unrepeatable results of batch back in front of
// those already pending, and drops the oldest over maxRequeuedResults. The
// caller holds the lock of pending.
func requeueUnrepeatable(pending map[string][]wire.Result, target string, batch []wire.Result) {
	var kept []wire.Result
	for _, r := range batch {
		if unrepeatable(r) {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		return
	}
	waiting := 0
	for _, r := range pending[target] {
		if unrepeatable(r) {
			waiting++
		}
	}
	if over := len(kept) + waiting - maxRequeuedResults; over > 0 {
		kept = kept[min(over, len(kept)):]
	}
	pending[target] = append(kept, pending[target]...)
}

// requeueSkips puts back the skip results of a batch that could not be sent, so
// the next cycle that reaches target sends them. A skip that pending already
// holds for the same check is newer than the batch's, so it is kept instead.
//
// A batch taken before a rebuild can still carry skips of the schedule the
// rebuild replaced, and they are put back here. The server clears a skip only
// on an error-free result for its check (internal/server/pipeline.go), so such a
// skip stays until that check next succeeds. A check that keeps failing keeps
// the skip for as long as it fails.
//
// The newest agent_flags result of the batch is put back the same way: it is
// sent at start and then only hourly, so dropping it with an unreachable
// target would leave the server without the agent's flags for an hour.
//
// The results no later cycle can produce again are put back too, see
// unrepeatable.
func requeueSkips(mu *sync.Mutex, pending map[string][]wire.Result, target string, batch []wire.Result) {
	mu.Lock()
	defer mu.Unlock()
	queued := map[string]bool{}
	for _, r := range pending[target] {
		if r.SkipReason != "" || r.Check == wire.AgentFlagsCheck {
			queued[r.Check] = true
		}
	}
	for _, r := range batch {
		if r.SkipReason == "" || queued[r.Check] {
			continue
		}
		queued[r.Check] = true
		pending[target] = append(pending[target], r)
	}
	requeueUnrepeatable(pending, target, batch)
	if queued[wire.AgentFlagsCheck] {
		return
	}
	for i := len(batch) - 1; i >= 0; i-- {
		if batch[i].Check == wire.AgentFlagsCheck {
			pending[target] = append(pending[target], batch[i])
			return
		}
	}
}

// edgeState is the last actually-observed replication_receiver reading for
// one target, persisted across push cycles in lastEdgeState. host is sticky
// (only overwritten by a non-empty reading) precisely because
// replication_receiver.go's own query reports an empty sender_host once
// genuinely disconnected (COALESCE(w.sender_host, ”) — pg_stat_wal_receiver
// has no row at all once the walreceiver process exits), so the host has to
// be remembered separately from the current connected-ness.
type edgeState struct {
	host      string
	port      int
	connected bool
}

// edgeStates holds edgeState for every target. The push ticker and the
// shutdown flush both build edges from it, and they can overlap, so the map is
// only touched under mu.
type edgeStates struct {
	mu     sync.Mutex
	byName map[string]edgeState
}

// build derives this cycle's replication edge for a standby target from the
// replication_receiver check's own result (sender_host, status), which is the
// only place that data already exists — no extra query. A currently-streaming
// receiver is a high-confidence edge to its sender host; the server resolves
// that host to an instance_id
// (internal/server/pipeline.go). Once disconnected, the edge becomes
// low-confidence but keeps pointing at the last known host — required for
// internal/topology.Engine's orphan-standby detection to start its clock at
// all (an edge object with a name is required — see the engine's own
// TestEngine_OrphanStandby). A standby that has never once connected has no
// known host and gets no edge at all, which is also correct: it was never
// attached to anything an orphan could be measured against.
//
// replication_receiver's own interval (10s) is longer than push_interval
// (5s) in every fixture this plan tests, so roughly half of all push cycles
// carry no fresh reading at all. Starting from the persisted state and only
// touching the fields a fresh reading actually reports (rather than
// replacing the whole struct) means an absent reading this cycle reuses
// both the last host and the last connected-ness — found live twice in a
// row verifying phase 6.5's README topology example: first as a
// continuously-healthy standby flapping to "low confidence" on empty
// cycles, then (this fix) as SYS-REPL-003 regressing because a corrected
// version of this function replaced the whole struct wholesale on any
// reading, including a genuine disconnect whose empty sender_host wiped out
// the very host the low-confidence edge needs to point at.
func (e *edgeStates) build(name, from string, role pgtype.Role, results []wire.Result) []wire.Edge {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Only a standby has an upstream. A node promoted since its last reading
	// would otherwise keep streaming from its old upstream in the remembered
	// state and report an edge from the new primary to a dead node, so the
	// state goes with the role.
	if role != pgtype.RoleStandby {
		delete(e.byName, name)
		return nil
	}

	state := e.byName[name] // zero value {"", false} if never seen before
	for _, r := range results {
		if r.Check != "replication_receiver" {
			continue
		}
		for _, m := range r.Metrics {
			switch m.Name {
			case "replication_receiver_status":
				state.connected = m.Value == 1 // streaming; the check maps every other status to 0 or -1
				if host := m.Labels["sender_host"]; host != "" {
					if state.host != "" && state.host != host {
						state.port = 0
					}
					state.host = host
				}
			case "replication_receiver_sender_port":
				// The port metric is emitted alongside the status metric. Keep the
				// last known value across disconnects, just like sender_host.
				if m.Value > 0 {
					state.port = int(m.Value)
				}
			}
		}
	}
	e.byName[name] = state

	if state.host == "" {
		return nil
	}
	confidence := "low"
	if state.connected {
		confidence = "high"
	}
	return []wire.Edge{{From: from, To: state.host, Port: state.port, Type: "streaming", Confidence: confidence}}
}

// targetReadyTimeout is how long startup waits for a target to become readable
// before it moves on without it.
const targetReadyTimeout = 60 * time.Second

// waitForTargets waits for every target at once. Waited for one after another,
// each unreachable target added its full window to startup, and a healthy target
// behind them was not started until every one before it had run out. The
// identity store the targets share is locked, so their first reads may run
// concurrently.
func waitForTargets(ctx context.Context, managers []*agent.Manager, timeout time.Duration) {
	var wg sync.WaitGroup
	for _, mgr := range managers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			waitForTarget(ctx, mgr, timeout)
		}()
	}
	wg.Wait()
}

// waitForTarget blocks (up to timeout, or until ctx ends) until mgr's identity
// cache initializes successfully, retrying every second. This matters
// concretely: compose can't declare a static `depends_on: pg` in
// agent-container.yml (it's shared by both the standalone and primary-standby
// topologies, which name their PostgreSQL services differently), so the agent
// routinely starts before its target is ready to accept connections. A target
// still unreachable after the wait is not left without checks: scheduleSet
// reads its role, version and databases again on every reconcile pass, and
// rebuilds the schedule once it can read them.
func waitForTarget(ctx context.Context, mgr *agent.Manager, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		if mgr.PGVersion() != 0 { //nolint:contextcheck // Manager caches this at connect time; the accessor takes no context
			return
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(os.Stderr, "warning: target %s not reachable after %v, its checks are scheduled once it is\n", mgr.Database(), timeout)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1 * time.Second):
		}
	}
}

func configureChecks(cfg *agent.Config) {
	for _, c := range check.All() {
		// An absent entry is the zero policy: activity counts per application
		// and locks ships no raw session text, whatever an earlier call set.
		policy, ok := cfg.Checks[c.Name()]
		switch c.Name() {
		case "activity":
			if configurable, ok := c.(interface{ SetByApplication(bool) }); ok {
				configurable.SetByApplication(policy.ByApplicationEnabled())
			}
		case "locks":
			if configurable, ok := c.(interface{ SetSessionQueryText(bool) }); ok {
				configurable.SetSessionQueryText(policy.SessionQueryTextEnabled())
			}
		}
		if !ok {
			continue
		}
		if policy.TopN > 0 {
			if configurable, ok := c.(check.TopNConfigurable); ok {
				configurable.SetTopN(policy.TopN)
			}
		}
	}
}

// reportScheduled makes "monitored" mean what the agent collects. Every
// envelope re-runs the database selection, but the schedule only takes the
// databases it keeps, which scheduleSet reconciles every 30 seconds. A database
// the budget monitors that is not scheduled is waiting for a free slot: it is
// reported as discovered_after_start until the next reconcile fills one, or as
// db_budget when the scheduled databases already hold every slot. A database
// the budget has pushed out but the schedule still keeps is reported as
// collected.
func reportScheduled(dbs []wire.Database, scheduled map[string]bool) []wire.Database {
	held, monitored := 0, 0
	for _, db := range dbs {
		if scheduled[db.Name] {
			held++
		}
		if db.Monitored {
			monitored++
		}
	}
	full := held >= monitored
	for i := range dbs {
		switch {
		case scheduled[dbs[i].Name]:
			dbs[i].Monitored, dbs[i].SkipReason = true, ""
		case dbs[i].Monitored && full:
			dbs[i].Monitored, dbs[i].SkipReason = false, "db_budget"
		case dbs[i].Monitored:
			dbs[i].Monitored, dbs[i].SkipReason = false, "discovered_after_start"
		}
	}
	return dbs
}

// connOptionsFromConfig maps a target's databases block and cluster_name onto
// the connection manager. Only databases.max used to be applied: include,
// exclude and cluster_name were accepted by the strict YAML decoder,
// documented, and then ignored.
func connOptionsFromConfig(tc agent.TargetConfig) (agent.ConnOptions, error) {
	opts := agent.DefaultConnOptions()
	if tc.Databases.Max > 0 {
		opts.MaxDatabases = tc.Databases.Max
	}
	include, exclude, err := tc.DatabaseFilters()
	if err != nil {
		return agent.ConnOptions{}, err
	}
	opts.Include = include
	opts.Exclude = exclude
	opts.ClusterName = tc.ClusterName
	return opts, nil
}

func openAgentBuffer(cfg *agent.Config) (*buffer.Buffer, error) {
	path := cfg.Buffer.Path
	if path == "" {
		path = "/var/lib/pglens/buffer"
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, err
	}
	return buffer.Open(path, buffer.Options{
		MaxSize: cfg.GetParsedBufferMaxSize(),
		MaxAge:  cfg.GetParsedBufferMaxAge(),
		Clock:   clock.System(),
	})
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func boolPtr(v bool) *bool { return &v }

// agentCoverage is what each instance of an envelope reports about the agent's
// schedule (D22d): when the agent process started, and every target's resolved
// check intervals (scheduleSet.checkIntervals, guarded by the flush's mutex).
// The zero value reports neither.
type agentCoverage struct {
	startedAt time.Time
	intervals map[string]map[string]int
}

// snapshot copies the target map. The schedule set replaces a target's
// intervals rather than editing them, so the copy is a stable view for the
// whole flush. Call it with the mutex held.
func (c agentCoverage) snapshot() agentCoverage {
	out := agentCoverage{startedAt: c.startedAt, intervals: make(map[string]map[string]int, len(c.intervals))}
	for target, intervals := range c.intervals {
		out.intervals[target] = intervals
	}
	return out
}

// started is the agent start for the wire, nil when unknown.
func (c agentCoverage) started() *time.Time {
	if c.startedAt.IsZero() {
		return nil
	}
	t := c.startedAt.UTC()
	return &t
}
