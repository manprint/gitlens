package advisor

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/manprint/pglens/internal/clock"
	"github.com/manprint/pglens/internal/i18n"
)

const defaultAdvisorInterval = 15 * time.Minute

// advisorStepBudget bounds one step of a pass: the leader check, the list of
// instances, the evaluation of one instance, or the purge. The pass as a
// whole has no deadline, see Run.
const advisorStepBudget = 30 * time.Second

// unseenInstanceGrace is how long an instance may go unseen before its
// findings are resolved. It is well beyond the hour an instance must be seen
// within to be evaluated at all: an agent that pauses keeps its findings, and
// a decommissioned instance does not keep them for ever.
const unseenInstanceGrace = 24 * time.Hour

// snapshotLoader loads an instance's snapshot for a pass. It takes the pass's
// observation windows because a section can depend on them: the scan rates of
// the indexes are read over the unused-index window.
type snapshotLoader func(context.Context, uuid.UUID, time.Time, Windows) (*Snapshot, error)

// OverridesSource reports the console's rule overrides (11.4, D18): rule id to
// enabled. A rule absent from the map is enabled. The server reads them from
// its own table and injects the source, so the engine never reads that table
// itself.
type OverridesSource func(ctx context.Context) (map[string]bool, error)

// DisabledRuleResolver is the part of a Store that closes the findings of
// disabled rules. A Store without it leaves those findings as they are; the
// engine still skips the rules.
type DisabledRuleResolver interface {
	// ResolveDisabled resolves the open, degraded and muted findings of the
	// rules, marking their evidence with resolved_reason rule_disabled.
	ResolveDisabled(ctx context.Context, ruleIDs []string, now time.Time) error
}

// Engine evaluates registered advisor rules and persists current findings.
type Engine struct {
	pool      *pgxpool.Pool
	clock     clock.Clock
	interval  time.Duration
	store     Store
	load      snapshotLoader
	mu        sync.Mutex
	conn      *pgxpool.Conn
	hasLock   bool
	started   bool
	ticker    clock.Ticker
	stopCh    chan struct{}
	doneCh    chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once
	// leaderOverride keeps leader/follower behavior deterministic in unit tests.
	// Production always uses the PostgreSQL advisory lock below.
	leaderOverride func(context.Context) (bool, error)
	// stepBudget is advisorStepBudget unless a test shrinks it.
	stepBudget time.Duration
	// overrides is the injected rule overrides source; nil disables nothing.
	overrides OverridesSource
	// disabled is the last set of disabled rule ids the source answered. A
	// failed read keeps it, so a passing database error neither re-enables nor
	// disables a rule.
	disabled map[string]bool
	// windowsSrc is the injected observation windows source; nil means
	// DefaultWindows. windows is its last answer, read at windowsAt and kept
	// for windowsCacheTTL.
	windowsSrc WindowsSource
	windows    Windows
	windowsAt  time.Time
}

func NewEngine(pool *pgxpool.Pool, clk clock.Clock, interval time.Duration) *Engine {
	if clk == nil {
		clk = clock.System()
	}
	if interval <= 0 {
		interval = advisorInterval()
	}
	var st Store
	if pool != nil {
		st = NewPgStore(pool)
	}
	return newEngine(pool, clk, interval, st, nil)
}

func NewEngineWithStore(pool *pgxpool.Pool, clk clock.Clock, interval time.Duration, st Store) *Engine {
	if clk == nil {
		clk = clock.System()
	}
	if interval <= 0 {
		interval = advisorInterval()
	}
	return newEngine(pool, clk, interval, st, nil)
}

func newEngine(pool *pgxpool.Pool, clk clock.Clock, interval time.Duration, st Store, loader snapshotLoader) *Engine {
	e := &Engine{pool: pool, clock: clk, interval: interval, store: st, load: loader, stepBudget: advisorStepBudget, stopCh: make(chan struct{}), doneCh: make(chan struct{})}
	if e.load == nil {
		e.load = func(ctx context.Context, id uuid.UUID, now time.Time, windows Windows) (*Snapshot, error) {
			return LoadSnapshot(ctx, pool, id, now, windows)
		}
	}
	return e
}

// SetOverridesSource gives the engine the console's rule overrides. Call it
// before Start; nil (the default) disables no rule.
func (e *Engine) SetOverridesSource(src OverridesSource) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.overrides = src
}

// SetWindowsSource gives the engine the console's observation windows. Call it
// before Start; nil (the default) keeps DefaultWindows.
func (e *Engine) SetWindowsSource(src WindowsSource) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.windowsSrc = src
	e.windowsAt = time.Time{}
}

// indexHistoryKeptSQL reads the drop_after of the TimescaleDB retention policy
// of metrics_indexes, in seconds: NULL when it has none.
const indexHistoryKeptSQL = `SELECT min(extract(epoch FROM (j.config->>'drop_after')::interval))::float8
	  FROM timescaledb_information.jobs j
	 WHERE j.proc_name = 'policy_retention'
	   AND j.hypertable_schema = 'public'
	   AND j.hypertable_name = 'metrics_indexes'`

// indexHistoryKept answers, once per pass, how long the store keeps index
// metrics: the retention policy of metrics_indexes. pglens's own history of an
// index never grows past it, so index.unused names it when the window is
// longer. Zero when there is no policy, no pool, or the policy cannot be read
// (no TimescaleDB): the rule then keeps its usual reason.
func (e *Engine) indexHistoryKept(ctx context.Context) time.Duration {
	if e.pool == nil {
		return 0
	}
	stepCtx, cancel := e.step(ctx)
	defer cancel()
	var seconds *float64
	if err := e.pool.QueryRow(stepCtx, indexHistoryKeptSQL).Scan(&seconds); err != nil {
		// A store without TimescaleDB has no such schema: nothing to log.
		var pgErr *pgconn.PgError
		noSchema := errors.As(err, &pgErr) && pgErr.Code == "3F000"
		if !noSchema && !isOptionalSnapshotError(err) {
			log.Printf("advisor engine: read the index metrics retention (ignored): %v", err)
		}
		return 0
	}
	if seconds == nil || *seconds <= 0 {
		return 0
	}
	return time.Duration(*seconds * float64(time.Second))
}

// currentWindows answers the observation windows of a pass: the source's
// answer, read again once windowsCacheTTL has passed, so a change from the
// console applies within that time.
func (e *Engine) currentWindows(ctx context.Context, now time.Time) Windows {
	e.mu.Lock()
	src, cached, at := e.windowsSrc, e.windows, e.windowsAt
	e.mu.Unlock()
	if src == nil {
		return DefaultWindows()
	}
	if !at.IsZero() && now.Sub(at) < windowsCacheTTL && !now.Before(at) {
		return cached
	}
	stepCtx, cancel := e.step(ctx)
	defer cancel()
	windows := src(stepCtx).orDefault()
	e.mu.Lock()
	e.windows, e.windowsAt = windows, now
	e.mu.Unlock()
	return windows
}

// disabledRules reads the overrides and answers the ids of the disabled rules
// that are registered: an override left by a rule no longer in the registry
// is ignored, so the findings of such a rule are never resolved as disabled.
// When the read fails it logs the error and answers the previous answer.
func (e *Engine) disabledRules(ctx context.Context) map[string]bool {
	e.mu.Lock()
	src := e.overrides
	previous := e.disabled
	e.mu.Unlock()
	if src == nil {
		return nil
	}
	stepCtx, cancel := e.step(ctx)
	defer cancel()
	overrides, err := src(stepCtx)
	if err != nil {
		log.Printf("advisor engine: read rule overrides (keeping the previous ones): %v", err)
		return previous
	}
	registered := map[string]bool{}
	for _, r := range All() {
		registered[r.ID()] = true
	}
	disabled := map[string]bool{}
	for id, enabled := range overrides {
		if !enabled && registered[id] {
			disabled[id] = true
		}
	}
	e.mu.Lock()
	e.disabled = disabled
	e.mu.Unlock()
	return disabled
}

func (e *Engine) Start(ctx context.Context) {
	e.startOnce.Do(func() {
		e.mu.Lock()
		e.started = true
		e.ticker = e.clock.NewTicker(e.interval)
		t := e.ticker
		e.mu.Unlock()
		go func() {
			defer close(e.doneCh)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-e.stopCh:
					return
				case <-t.C():
					if err := e.Run(ctx); err != nil {
						log.Printf("advisor engine: %v", err)
					}
				}
			}
		}()
	})
}
func (e *Engine) Stop() {
	e.stopOnce.Do(func() {
		close(e.stopCh)
		e.mu.Lock()
		started := e.started
		t := e.ticker
		e.mu.Unlock()
		if started {
			<-e.doneCh
		}
		if t != nil {
			t.Stop()
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.conn != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = e.conn.Exec(ctx, `SELECT pg_advisory_unlock(hashtext('pglens:advisor'))`)
			cancel()
			e.conn.Release()
			e.conn = nil
		}
		e.hasLock = false
	})
}

func (e *Engine) ensureLeader(ctx context.Context) error {
	if e.leaderOverride != nil {
		locked, err := e.leaderOverride(ctx)
		e.mu.Lock()
		e.hasLock = locked
		e.mu.Unlock()
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pool == nil {
		e.hasLock = true
		return nil
	}
	// The advisory lock is held by this session, so leadership dies with the
	// connection. Without this check a closed conn was indistinguishable from
	// a live one (hasLock && conn != nil short-circuited), so a server that
	// lost its session kept writing findings as "the leader" while another
	// server legitimately took the freed lock.
	if e.conn != nil && e.conn.Conn().IsClosed() {
		e.releaseLeaderConn(ctx)
	}
	// A session the server has terminated is not seen as closed until it is next
	// used, so the session is pinged every pass. One that does not answer no
	// longer holds the lock, and the leadership goes with it.
	if e.hasLock && e.conn != nil {
		if err := e.conn.Ping(ctx); err == nil {
			return nil
		}
		e.releaseLeaderConn(ctx)
	}
	if e.conn == nil {
		c, err := e.pool.Acquire(ctx)
		if err != nil {
			return fmt.Errorf("acquire conn for advisor lock: %w", err)
		}
		e.conn = c
	}
	var locked bool
	if err := e.conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext('pglens:advisor'))`).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			e.hasLock = false
			return nil
		}
		// Hand the connection back rather than pinning a broken one: every
		// later pass would otherwise retry on the same dead session and the
		// engine could never regain leadership without a restart.
		e.releaseLeaderConn(ctx)
		return fmt.Errorf("try advisor advisory lock: %w", err)
	}
	e.hasLock = locked
	return nil
}

// releaseLeaderConn drops the lock-holding connection and the leadership it
// carried. Caller must hold e.mu.
//
// The session is closed, not returned to the pool: a session that may still
// hold the advisory lock would keep it for whoever borrowed the connection
// next, and this engine has given the lock up.
func (e *Engine) releaseLeaderConn(ctx context.Context) {
	if e.conn != nil {
		// The close runs even when ctx is done: a dead session is the reason for
		// closing it, and its close must not be skipped for that.
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_ = e.conn.Conn().Close(closeCtx)
		cancel()
		e.conn.Release()
		e.conn = nil
	}
	e.hasLock = false
}

// Run executes one complete pass. A follower returns without touching findings.
//
// Every step has its own budget and the pass has none. A deadline over the
// whole pass used to expire during the first instances of a slow fleet, and
// the pass then stopped there: the instances after them and the purge were
// skipped, on every run, since the list is in a fixed order.
func (e *Engine) Run(ctx context.Context) error {
	if e.store == nil {
		return nil
	}
	stepCtx, cancel := e.step(ctx)
	err := e.ensureLeader(stepCtx)
	cancel()
	if err != nil {
		return err
	}
	e.mu.Lock()
	leader := e.hasLock
	e.mu.Unlock()
	if !leader {
		return nil
	}
	now := e.clock.Now()
	disabled := e.disabledRules(ctx)
	windows := e.currentWindows(ctx, now)
	kept := e.indexHistoryKept(ctx)
	stepCtx, cancel = e.step(ctx)
	ids, err := e.store.ActiveInstances(stepCtx, now.Add(-time.Hour))
	cancel()
	if err != nil {
		return err
	}
	// One instance failing must not cost every other instance its pass. This
	// used to abort at the first error, so a single unreachable or
	// mis-permissioned instance (a snapshot that cannot be loaded) stopped
	// advisor findings for every instance after it in the list and skipped
	// the retention purge entirely — indefinitely, since the list order is
	// stable.
	var errs []error
	// A disabled rule does not run, so ResolveAbsent never reaches its
	// findings: they are resolved here, on every instance, once per pass.
	// Enabling the rule again lets its next evaluation reopen them.
	if err := e.resolveDisabled(ctx, disabled, now); err != nil {
		errs = append(errs, err)
	}
	for _, id := range ids {
		if err := e.runInstanceWithin(ctx, id, now, disabled, windows, kept); err != nil {
			errs = append(errs, err)
		}
		// A shutdown ends the pass between instances. Stop waits for the pass
		// in progress, so it must not wait for every instance of the fleet.
		if ctx.Err() != nil || e.stopRequested() {
			return errors.Join(append(errs, ctx.Err())...)
		}
	}
	stepCtx, cancel = e.step(ctx)
	if err := e.store.ResolveUnseen(stepCtx, now.Add(-unseenInstanceGrace), now); err != nil {
		errs = append(errs, err)
	}
	cancel()
	stepCtx, cancel = e.step(ctx)
	if err := e.store.PurgeResolved(stepCtx, now.Add(-90*24*time.Hour)); err != nil {
		errs = append(errs, err)
	}
	cancel()
	return errors.Join(errs...)
}

// stopRequested reports whether Stop has been called.
func (e *Engine) stopRequested() bool {
	select {
	case <-e.stopCh:
		return true
	default:
		return false
	}
}

// step returns ctx limited to one step's budget, see Run.
func (e *Engine) step(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, e.stepBudget)
}

// resolveDisabled resolves the findings of the disabled rules, if the store
// can.
func (e *Engine) resolveDisabled(ctx context.Context, disabled map[string]bool, now time.Time) error {
	resolver, ok := e.store.(DisabledRuleResolver)
	if !ok || len(disabled) == 0 {
		return nil
	}
	ids := make([]string, 0, len(disabled))
	for id := range disabled {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	stepCtx, cancel := e.step(ctx)
	defer cancel()
	if err := resolver.ResolveDisabled(stepCtx, ids, now); err != nil {
		return fmt.Errorf("resolve findings of disabled rules: %w", err)
	}
	return nil
}

// runInstanceWithin runs one instance under its own budget, so an instance
// that exceeds it fails alone and the pass goes on to the next.
func (e *Engine) runInstanceWithin(ctx context.Context, id uuid.UUID, now time.Time, disabled map[string]bool, windows Windows, kept time.Duration) error {
	stepCtx, cancel := e.step(ctx)
	defer cancel()
	return e.runInstance(stepCtx, id, now, disabled, windows, kept)
}

func (e *Engine) runInstance(ctx context.Context, id uuid.UUID, now time.Time, disabled map[string]bool, windows Windows, kept time.Duration) error {
	s, err := e.load(ctx, id, now, windows)
	if err != nil {
		return fmt.Errorf("load advisor snapshot %s: %w", id, err)
	}
	s.Windows = windows
	s.IndexHistoryKept = kept
	rules := All()
	ran := make([]string, 0, len(rules))
	seen := []string{}
	var errs []error
	for _, r := range rules {
		// A disabled rule is not evaluated and does not count as having run.
		if disabled[r.ID()] {
			continue
		}
		ran = append(ran, r.ID())
		findings, panicked := e.evaluateRule(r, s)
		// A rule that could not evaluate as a whole gives no answer for this
		// pass. Its open findings are unknown rather than gone, so it must not
		// count as having run, or ResolveAbsent would resolve them.
		if panicked || degradedAsWhole(findings) {
			ran = ran[:len(ran)-1]
		}
		for i := range findings {
			f := findings[i]
			if f.RuleID == "" {
				f.RuleID = r.ID()
			}
			if f.InstanceID == nil {
				f.InstanceID = &s.InstanceID
			}
			if f.ClusterID == nil && s.ClusterID != 0 {
				v := s.ClusterID
				f.ClusterID = &v
			}
			if f.Scope == "" {
				f.Scope = r.Scope()
			}
			if f.Severity == "" {
				f.Severity = r.Severity()
			}
			if f.ID() == r.ID()+"/" {
				f.ObjectName = id.String()
			}
			// A finding that fails to persist is still recorded as seen and
			// the pass continues: aborting here skipped ResolveAbsent, so
			// findings that had genuinely gone away were never resolved and
			// stayed on the dashboard forever. Keeping it in `seen` also
			// stops ResolveAbsent from resolving a finding that does exist
			// and merely failed to be written this cycle.
			if err := e.store.UpsertFinding(ctx, f, now); err != nil {
				errs = append(errs, fmt.Errorf("persist finding %s: %w", f.ID(), err))
			}
			seen = append(seen, f.ID())
		}
	}
	if err := e.store.ResolveAbsent(ctx, s.InstanceID, ran, seen, now); err != nil {
		errs = append(errs, err)
	}
	if err := e.store.MarkEvaluated(ctx, s.InstanceID, now); err != nil {
		errs = append(errs, fmt.Errorf("mark advisor pass %s: %w", s.InstanceID, err))
	}
	return errors.Join(errs...)
}

func (e *Engine) evaluateRule(r Rule, s *Snapshot) (out []Finding, panicked bool) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("advisor rule %s panicked: %v", r.ID(), v)
			panicked = true
			out = []Finding{Finding{RuleID: r.ID(), Severity: r.Severity(), State: StateDegraded, Scope: r.Scope(), DegradedReason: "rule evaluation failed"}.say("engine.rule_failed", nil)}
		}
	}()
	if s.PermTier < r.MinTier() {
		return []Finding{Finding{RuleID: r.ID(), Severity: r.Severity(), State: StateDegraded, Scope: r.Scope(), DegradedReason: "required permission tier " + r.MinTier().String()}.say("engine.tier_unavailable", nil)}, false
	}
	for _, need := range r.Needs() {
		if missingSnapshotInput(s, need) {
			reason := "missing input: " + need
			if skipped, ok := s.SkippedChecks[need]; ok && strings.TrimSpace(skipped) != "" {
				reason = skipped
			}
			return []Finding{Finding{RuleID: r.ID(), Severity: r.Severity(), State: StateDegraded, Scope: r.Scope(), DegradedReason: reason}.say("engine.input_unavailable", i18n.Args{"reason": reason})}, false
		}
	}
	return r.Evaluate(s), false
}

// degradedAsWhole reports whether a rule answered with a finding about the
// whole instance rather than about one of its objects. A rule that cannot read
// its inputs says so this way, whether the engine stopped it or the rule
// itself found the input missing. A per-object degraded finding leaves the
// rest of the rule's answer intact, so it does not count.
func degradedAsWhole(findings []Finding) bool {
	for _, f := range findings {
		if f.State == StateDegraded && f.Datname == "" && f.ObjectName == "" {
			return true
		}
	}
	return false
}

func missingSnapshotInput(s *Snapshot, need string) bool {
	if reason, skipped := s.SkippedChecks[need]; skipped && strings.TrimSpace(reason) != "" {
		return true
	}
	switch need {
	case "Statements":
		return s.Statements == nil
	case "Indexes":
		return s.Indexes == nil
	case "Tables":
		return s.Tables == nil
	case "Bloat":
		return s.Bloat == nil
	case "Siblings":
		return s.Siblings == nil
	case "Baseline":
		return s.Baseline == nil
	case "Replication":
		return s.Replication == nil
	case "LockTree":
		return s.LockTree == nil
	case "host":
		return !s.Host.Available
	case "settings":
		return s.Settings == nil
	case monitoringRoleFactKind:
		return s.Facts[monitoringRoleFactKind] == nil
	}
	if strings.HasPrefix(need, "pg_") {
		_, ok := s.Metrics[need]
		return !ok
	}
	return false
}

func advisorInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("PGLENS_ADVISOR_INTERVAL"))
	if raw == "" {
		return defaultAdvisorInterval
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return defaultAdvisorInterval
}
