package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/manprint/pglens/internal/agent"
	"github.com/manprint/pglens/internal/agent/buffer"
	"github.com/manprint/pglens/internal/check"
	"github.com/manprint/pglens/internal/clock"
	"github.com/manprint/pglens/internal/host"
	"github.com/manprint/pglens/internal/pgtype"
	"github.com/manprint/pglens/internal/wire"
)

// unreachableManager is a target whose server refuses every connection, so a
// readiness wait on it runs until its window ends.
func unreachableManager(t *testing.T, name string) *agent.Manager {
	t.Helper()
	dsn := "postgres://pglens@127.0.0.1:1/postgres?sslmode=disable"
	mgr, err := agent.NewManager(context.Background(), name, dsn, agent.DefaultConnOptions(), clock.System())
	require.NoError(t, err)
	t.Cleanup(mgr.Close)
	return mgr
}

// TestWaitForTargets_UnreachableTargetsWaitTogether: three targets that never
// become readable take one readiness window, not one window each. Waited for in
// turn, a 1s window takes at least 3s.
func TestWaitForTargets_UnreachableTargetsWaitTogether(t *testing.T) {
	managers := []*agent.Manager{
		unreachableManager(t, "down-a"),
		unreachableManager(t, "down-b"),
		unreachableManager(t, "down-c"),
	}

	start := time.Now()
	waitForTargets(context.Background(), managers, time.Second)

	require.Less(t, time.Since(start), 2*time.Second)
}

// TestWaitForTarget_EndsWhenContextIsCancelled: a wait ends as soon as its
// context is cancelled, rather than running out its whole window.
func TestWaitForTarget_EndsWhenContextIsCancelled(t *testing.T) {
	mgr := unreachableManager(t, "down")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	waitForTarget(ctx, mgr, 30*time.Second)

	require.Less(t, time.Since(start), 5*time.Second)
}

// TestAgentSelfResult_ShipsTheBufferDropRate — pglens_samples_dropped_rate is
// the metric the agent_buffer_full Tier 0 rule compares, and before this
// nothing produced it anywhere in the system.
func TestAgentSelfResult_ShipsTheBufferDropRate(t *testing.T) {
	pusher := agent.NewPusher("http://unused.invalid", "token", clock.System())
	now := time.Unix(1000, 0)

	r := agentSelfResult(pusher, now)
	require.Equal(t, "agent_self", r.Check)
	require.Equal(t, now, r.TS)
	require.Len(t, r.Metrics, 1)
	require.Equal(t, "pglens_samples_dropped_rate", r.Metrics[0].Name)
	require.Equal(t, "gauge", r.Metrics[0].Kind)
	require.Zero(t, r.Metrics[0].Value)
	// A gauge, so the alert rule also sees the sample that resolves it.
	require.Empty(t, r.Error)
	require.Empty(t, r.SkipReason)
}

// A nil pusher must not panic: the result is simply empty.
func TestAgentSelfResult_NilPusher(t *testing.T) {
	r := agentSelfResult(nil, time.Unix(1, 0))
	require.Equal(t, "agent_self", r.Check)
	require.Empty(t, r.Metrics)
}

func TestHostWireResult_OmitsUnavailableFieldsAndDerivesFreeRatio(t *testing.T) {
	total := uint64(1000)
	free := uint64(250)
	now := time.Unix(1000, 0)

	r := hostWireResult(host.Sample{DiskTotalBytes: &total, DiskFreeBytes: &free, Source: "cgroup_v2"}, now)
	require.Equal(t, "host", r.Check)
	require.Equal(t, now, r.TS)

	got := map[string]float64{}
	for _, m := range r.Metrics {
		require.Equal(t, "gauge", m.Kind, m.Name)
		got[m.Name] = m.Value
	}
	require.Equal(t, 1000.0, got["host_disk_total_bytes"])
	require.Equal(t, 250.0, got["host_disk_free_bytes"])
	// host_disk_free_ratio is what the seeded disk.free_low rule compares.
	require.Equal(t, 0.25, got["host_disk_free_ratio"])
	require.Equal(t, 2.0, got["host_metrics_source"])
	require.NotContains(t, got, "host_mem_total_bytes", "an unavailable field must be omitted, not reported as zero")
}

func TestHostWireResult_NoDiskTotalMeansNoRatio(t *testing.T) {
	zero := uint64(0)
	free := uint64(250)
	r := hostWireResult(host.Sample{DiskTotalBytes: &zero, DiskFreeBytes: &free, Source: "host"}, time.Unix(1, 0))
	for _, m := range r.Metrics {
		require.NotEqual(t, "host_disk_free_ratio", m.Name, "a zero total would make the ratio a division by zero")
	}
}

// TestCheckDatabaseSummary_AppliesTheAgentSelection — the check command
// used to call every connectable database monitored, while the agent
// excludes managed-service databases and keeps only the ten busiest.
func TestCheckDatabaseSummary_AppliesTheAgentSelection(t *testing.T) {
	candidates := []agent.DatabaseCandidate{{Name: "rdsadmin", XactCommit: 9000}}
	for i := range 11 {
		candidates = append(candidates, agent.DatabaseCandidate{Name: fmt.Sprintf("app%02d", i), XactCommit: int64(1000 - i)})
	}
	databases := agent.SelectDatabases(candidates, agent.DefaultConnOptions())

	require.Equal(t, "12 found, 10 monitored (1 excluded; 1 skipped: 1 db_budget), default selection",
		formatDatabaseSummary(len(candidates), databases))
	require.Equal(t, "1 found, 1 monitored, default selection",
		formatDatabaseSummary(1, agent.SelectDatabases(candidates[1:2], agent.DefaultConnOptions())))
}

// TestReportScheduled_MonitoredMeansCollected: the selection re-runs every
// envelope, the schedule keeps only the databases it holds. A database the
// budget monitors waits for a free slot: it is reported as skipped until the
// next reconcile fills one, or as db_budget while the held databases take every
// slot. A database the budget has pushed out but the schedule still holds is
// collected.
func TestReportScheduled_MonitoredMeansCollected(t *testing.T) {
	discovered := func() []wire.Database {
		return []wire.Database{
			{Name: "app", Monitored: true},
			{Name: "created_later", Monitored: true},
			{Name: "old", Monitored: false, SkipReason: "db_budget"},
			{Name: "never", Monitored: false, SkipReason: "db_budget"},
		}
	}
	tests := []struct {
		name      string
		scheduled map[string]bool
		want      []wire.Database
	}{
		{
			name:      "a free slot is filled by the next reconcile",
			scheduled: map[string]bool{"app": true},
			want: []wire.Database{
				{Name: "app", Monitored: true},
				{Name: "created_later", Monitored: false, SkipReason: "discovered_after_start"},
				{Name: "old", Monitored: false, SkipReason: "db_budget"},
				{Name: "never", Monitored: false, SkipReason: "db_budget"},
			},
		},
		{
			name:      "the held databases take every slot",
			scheduled: map[string]bool{"app": true, "old": true},
			want: []wire.Database{
				{Name: "app", Monitored: true},
				{Name: "created_later", Monitored: false, SkipReason: "db_budget"},
				{Name: "old", Monitored: true},
				{Name: "never", Monitored: false, SkipReason: "db_budget"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, reportScheduled(discovered(), tt.scheduled))
		})
	}
}

// TestFlushEnvelopeBoundsAnUnreachableTarget: a flush must not hold an
// unreachable target for longer than its refresh timeout. The shutdown flush
// runs under the stop grace of the container runtime, which is 10s by default,
// so a hung target that also waited out the capability refresh and the
// extension check would outlast it.
func TestFlushEnvelopeBoundsAnUnreachableTarget(t *testing.T) {
	t.Setenv("PGLENS_IDENTITY_PATH", filepath.Join(t.TempDir(), "identity.json"))
	target := newHungTarget(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr, err := agent.NewManager(ctx, "hung", target.dsn, agent.DefaultConnOptions(), clock.System())
	require.NoError(t, err)
	t.Cleanup(mgr.Close)

	buf, err := buffer.Open(filepath.Join(t.TempDir(), "buffer"), buffer.Options{MaxSize: 1 << 20, MaxAge: time.Hour, Clock: clock.System()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = buf.Close() })
	pusher := agent.NewPusher("http://127.0.0.1:1/", "token", clock.System())
	pusher.SetBuffer(buf)

	var mu sync.Mutex
	pending := map[string][]wire.Result{"hung": {{Check: "probe", TS: time.Now()}}}
	began := time.Now()
	flushEnvelope(ctx, []*agent.Manager{mgr}, &mu, pending, &edgeStates{byName: map[string]edgeState{}}, map[string]bool{}, map[string]map[string]bool{}, agentCoverage{}, pusher)
	require.Less(t, time.Since(began), 10*time.Second, "a flush waited longer than the stop grace for one unreachable target")
}

// TestFlushEnvelopeGivesBackTheResultsOfAStoppedFlush: a SIGTERM that comes
// while a flush reads its targets stops the flush. The results it had taken go
// back in front of the later ones, for the flush of the shutdown to send.
func TestFlushEnvelopeGivesBackTheResultsOfAStoppedFlush(t *testing.T) {
	t.Setenv("PGLENS_IDENTITY_PATH", filepath.Join(t.TempDir(), "identity.json"))
	target := newHungTarget(t)
	mgr, err := agent.NewManager(context.Background(), "hung", target.dsn, agent.DefaultConnOptions(), clock.System())
	require.NoError(t, err)
	t.Cleanup(mgr.Close)

	var mu sync.Mutex
	pending := map[string][]wire.Result{"hung": {{Check: "activity"}, {Check: "locks"}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		flushEnvelope(ctx, []*agent.Manager{mgr}, &mu, pending, &edgeStates{byName: map[string]edgeState{}}, map[string]bool{}, map[string]map[string]bool{}, agentCoverage{}, nil)
	}()
	require.Eventually(t, func() bool { return target.attempts.Load() > 0 }, 5*time.Second, 5*time.Millisecond)
	mu.Lock()
	require.Empty(t, pending["hung"], "the flush takes what is pending")
	pending["hung"] = []wire.Result{{Check: "wal"}}
	mu.Unlock()
	cancel()
	<-done
	require.Equal(t, []wire.Result{{Check: "activity"}, {Check: "locks"}, {Check: "wal"}}, pending["hung"])
}

// TestReadTargetsReadsThemTogether: three targets that never answer cost the
// flush one timeout, not three.
func TestReadTargetsReadsThemTogether(t *testing.T) {
	t.Setenv("PGLENS_IDENTITY_PATH", filepath.Join(t.TempDir(), "identity.json"))
	var managers []*agent.Manager
	for _, name := range []string{"a", "b", "c"} {
		mgr, err := agent.NewManager(context.Background(), name, newHungTarget(t).dsn, agent.DefaultConnOptions(), clock.System())
		require.NoError(t, err)
		t.Cleanup(mgr.Close)
		managers = append(managers, mgr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	began := time.Now()
	readings := readTargets(ctx, managers)
	require.Less(t, time.Since(began), 2*time.Second)
	require.Len(t, readings, 3)
	for _, r := range readings {
		require.Error(t, r.unreachable)
		require.False(t, r.identified)
	}
}

// TestCloseTargetsDoesNotWaitForAHungTarget: a target that accepts connections
// and never answers must not hold up the shutdown, whether nothing has used it
// yet or a check gave up on it while it was connecting. pgxpool.Close waits for
// a connection it opens on its own, up to a minute for each target.
func TestCloseTargetsDoesNotWaitForAHungTarget(t *testing.T) {
	var managers []*agent.Manager
	for _, name := range []string{"unused", "given-up"} {
		mgr, err := agent.NewManager(context.Background(), name, newHungTarget(t).dsn, agent.DefaultConnOptions(), clock.System())
		require.NoError(t, err)
		managers = append(managers, mgr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := managers[1].Shared(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	began := time.Now()
	closeTargets(nil, managers)
	require.Less(t, time.Since(began), 3*time.Second)
}

// TestFlushEnvelopeKeepsTheSkipsOfAnUnreachableTarget: a skip is queued once,
// when the schedule is built, so a flush that cannot reach its target must put
// it back rather than drop it. Otherwise the server never learns that the check
// was skipped.
func TestFlushEnvelopeKeepsTheSkipsOfAnUnreachableTarget(t *testing.T) {
	t.Setenv("PGLENS_IDENTITY_PATH", filepath.Join(t.TempDir(), "identity.json"))
	target := newHungTarget(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr, err := agent.NewManager(ctx, "hung", target.dsn, agent.DefaultConnOptions(), clock.System())
	require.NoError(t, err)
	t.Cleanup(mgr.Close)

	buf, err := buffer.Open(filepath.Join(t.TempDir(), "buffer"), buffer.Options{MaxSize: 1 << 20, MaxAge: time.Hour, Clock: clock.System()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = buf.Close() })
	pusher := agent.NewPusher("http://127.0.0.1:1/", "token", clock.System())
	pusher.SetBuffer(buf)

	var mu sync.Mutex
	pending := map[string][]wire.Result{"hung": {
		{Check: "replication_streaming", TS: time.Now(), SkipReason: "role unknown not allowed"},
		{Check: "probe", TS: time.Now(), Error: "dial timeout"},
	}}
	flushEnvelope(ctx, []*agent.Manager{mgr}, &mu, pending, &edgeStates{byName: map[string]edgeState{}}, map[string]bool{}, map[string]map[string]bool{}, agentCoverage{}, pusher)

	require.Len(t, pending["hung"], 1, "only the skip is kept; the error of this cycle is dropped")
	require.Equal(t, "replication_streaming", pending["hung"][0].Check)
	require.Equal(t, "role unknown not allowed", pending["hung"][0].SkipReason)
}

// TestFlushEnvelopeQueuesNothingWhenNothingIsReachable: an agent whose targets
// are all unreachable and that has nothing to report queues no envelope, so the
// buffer does not fill with empty envelopes for as long as the outage lasts.
func TestFlushEnvelopeQueuesNothingWhenNothingIsReachable(t *testing.T) {
	t.Setenv("PGLENS_IDENTITY_PATH", filepath.Join(t.TempDir(), "identity.json"))
	mgr := unreachableManager(t, "down")

	buf, err := buffer.Open(filepath.Join(t.TempDir(), "buffer"), buffer.Options{MaxSize: 1 << 20, MaxAge: time.Hour, Clock: clock.System()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = buf.Close() })
	pusher := agent.NewPusher("http://127.0.0.1:1/", "token", clock.System())
	pusher.SetBuffer(buf)

	var mu sync.Mutex
	flushEnvelope(context.Background(), []*agent.Manager{mgr}, &mu, map[string][]wire.Result{}, &edgeStates{byName: map[string]edgeState{}}, map[string]bool{}, map[string]map[string]bool{}, agentCoverage{}, pusher)

	_, _, err = buf.Next()
	require.ErrorIs(t, err, io.EOF, "an empty envelope must not be queued")
}

// TestFlushEnvelopeQueuesNothingWhenNoTargetIsReachable: results pending for a
// target that cannot be reached, such as the host results of a local target
// whose PostgreSQL is down, do not make an envelope without instances worth
// queueing.
func TestFlushEnvelopeQueuesNothingWhenNoTargetIsReachable(t *testing.T) {
	t.Setenv("PGLENS_IDENTITY_PATH", filepath.Join(t.TempDir(), "identity.json"))
	mgr := unreachableManager(t, "down")

	buf, err := buffer.Open(filepath.Join(t.TempDir(), "buffer"), buffer.Options{MaxSize: 1 << 20, MaxAge: time.Hour, Clock: clock.System()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = buf.Close() })
	pusher := agent.NewPusher("http://127.0.0.1:1/", "token", clock.System())
	pusher.SetBuffer(buf)

	var mu sync.Mutex
	pending := map[string][]wire.Result{mgr.Database(): {{Check: "host", TS: time.Now()}}}
	flushEnvelope(context.Background(), []*agent.Manager{mgr}, &mu, pending, &edgeStates{byName: map[string]edgeState{}}, map[string]bool{}, map[string]map[string]bool{}, agentCoverage{}, pusher)

	_, _, err = buf.Next()
	require.ErrorIs(t, err, io.EOF, "an envelope without instances must not be queued")
}

// TestWarnSuperuserTargets_UnreachableTargetIsNotReported: a target that cannot
// be read at start is not reported as a superuser, and the warning does not wait
// for it.
func TestWarnSuperuserTargets_UnreachableTargetIsNotReported(t *testing.T) {
	var out bytes.Buffer
	warnSuperuserTargets(context.Background(), &out, []*agent.Manager{unreachableManager(t, "down")})
	require.Empty(t, out.String())
}

// TestRequeueSkips_KeepsTheNewerSkipPerCheck: a dead target's pending batch
// stays bounded. A skip that pending already holds for a check is newer than the
// one in the batch, and a check is kept once however many times it was skipped.
func TestRequeueSkips_KeepsTheNewerSkipPerCheck(t *testing.T) {
	var mu sync.Mutex
	pending := map[string][]wire.Result{"hung": {
		{Check: "replication_streaming", SkipReason: "role primary not allowed"},
	}}
	batch := []wire.Result{
		{Check: "replication_streaming", SkipReason: "role unknown not allowed"},
		{Check: "io", SkipReason: "requires PG >= 16.0, got 0.0"},
		{Check: "io", SkipReason: "requires PG >= 16.0, got 0.0"},
		{Check: "probe", Error: "dial timeout"},
	}
	requeueSkips(&mu, pending, "hung", batch)

	require.Equal(t, []wire.Result{
		{Check: "replication_streaming", SkipReason: "role primary not allowed"},
		{Check: "io", SkipReason: "requires PG >= 16.0, got 0.0"},
	}, pending["hung"])
}

// TestRequeueSkips_KeepsWhatNoLaterCycleCanRead: log lines and activity samples
// are read once, so a cycle that cannot reach the target puts them back, in
// front of what was collected since. Results a later run repeats, and errors,
// are dropped as before, and the kept ones are bounded.
func TestRequeueSkips_KeepsWhatNoLaterCycleCanRead(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ash := func(i int) wire.Result {
		return wire.Result{Check: "ash", TS: at.Add(time.Duration(i) * time.Second), Metrics: []wire.Metric{{Name: "ash_samples", Kind: "gauge", Value: 1}}}
	}
	logs := wire.Result{Check: logsCheck, TS: at, Facts: []wire.Fact{{Kind: "log_event", Key: "s/1"}}}
	pending := map[string][]wire.Result{"t": {ash(10)}}
	requeueSkips(&mu, pending, "t", []wire.Result{
		logs, ash(1),
		{Check: "ash", TS: at, Error: "none of the ticks succeeded"},
		{Check: "activity", TS: at, Metrics: []wire.Metric{{Name: "pg_connections", Kind: "gauge", Value: 1}}},
		{Check: logsCheck, TS: at},
	})
	require.Equal(t, []wire.Result{logs, ash(1), ash(10)}, pending["t"])

	var long []wire.Result
	for i := range maxRequeuedResults {
		long = append(long, ash(100+i))
	}
	pending = map[string][]wire.Result{"t": {ash(1000)}}
	requeueSkips(&mu, pending, "t", long)
	require.Len(t, pending["t"], maxRequeuedResults)
	require.Equal(t, long[1], pending["t"][0], "the oldest go first")
	require.Equal(t, ash(1000), pending["t"][maxRequeuedResults-1])
}

// Everything a check returns reaches the envelope: query texts and the reset
// time used to be computed and then lost here. A fact the server would refuse
// is dropped alone, not with its result.
func TestForwardResults_CarriesEveryFieldOfACheckResult(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	reset := now.Add(-time.Minute)
	results := make(chan agent.EntryResult, 2)
	results <- agent.EntryResult{
		Entry:      agent.ScheduleEntry{TargetName: "main", CheckName: "stat_statements", Database: "shop"},
		Metrics:    []pgtype.Metric{{Name: "calls", Labels: map[string]string{"queryid": "-7"}, Value: 3, Kind: "counter"}},
		Facts:      []check.Fact{{Kind: "setting", Key: "work_mem", ValueText: "4MB"}, {Kind: "no such kind", Key: "x", ValueText: "y"}},
		QueryTexts: map[int64]string{-7: "SELECT $1"},
		StatsReset: &reset,
		Truncated:  true,
		Partial:    true,
	}
	results <- agent.EntryResult{Entry: agent.ScheduleEntry{TargetName: "other", CheckName: "archiver"}, Err: errors.New("timed out")}
	close(results)

	var mu sync.Mutex
	pending := map[string][]wire.Result{}
	forwardResults(results, clock.NewFake(now), &mu, pending)

	require.Equal(t, []wire.Result{{
		Check: "stat_statements", TS: now, Database: "shop", Truncated: true, Partial: true, StatsReset: &reset,
		Metrics:    []wire.Metric{{Name: "calls", Labels: map[string]string{"queryid": "-7"}, Value: 3, Kind: "counter"}},
		Facts:      []wire.Fact{{Kind: "setting", Key: "work_mem", ValueText: "4MB"}},
		QueryTexts: map[string]string{"-7": "SELECT $1"},
	}}, pending["main"])
	require.Len(t, pending["other"], 1)
	require.Equal(t, "timed out", pending["other"][0].Error)
}
