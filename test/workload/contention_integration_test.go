//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/manprint/pglens/test/pgtest"
	"github.com/stretchr/testify/require"
)

// workloadPool is a pool of the size a command would open, on its own table.
func workloadPool(t *testing.T, ctx context.Context, pg *pgtest.PG, sessions int, table string, rows int) *pgxpool.Pool {
	t.Helper()
	pool, err := openPool(ctx, pg.DSN("app", pgtest.RoleSuperuser), sessions)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, createTable(ctx, pool, table, rows))
	return pool
}

// INT-WL-003: every pair deadlock runs is a deadlock PostgreSQL detected, and
// the report says how many there were.
func TestINTWL003_DeadlockReportsWhatPostgreSQLDetected(t *testing.T) {
	pgtest.ForEach(t, func(t *testing.T, pg *pgtest.PG) {
		pg.Lock(t)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		pool := workloadPool(t, ctx, pg, 2, "deadlock_test", 2)

		report := newReport("deadlock", 1)
		require.NoError(t, deadlock(ctx, pool, 2, time.Millisecond, &report))
		require.Equal(t, 2, report.Succeeded)
		require.Zero(t, report.Failed)
		require.Equal(t, 2, report.Details["deadlocks_detected"])

		// One transaction of each pair commits its two updates.
		var sum int
		require.NoError(t, pool.QueryRow(ctx, "SELECT sum(value) FROM deadlock_test").Scan(&sum))
		require.Equal(t, 4, sum)
	})
}

// A pair whose connection fails returns the error instead of leaving the other
// transaction at the barrier.
func TestINTWL003_DeadlockPairDoesNotHangOnAFailure(t *testing.T) {
	pgtest.ForEach(t, func(t *testing.T, pg *pgtest.PG) {
		pg.Lock(t)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		pool, err := openPool(ctx, pg.DSN("app", pgtest.RoleSuperuser), 2)
		require.NoError(t, err)
		defer pool.Close()
		_, err = pool.Exec(ctx, "DROP TABLE IF EXISTS deadlock_test")
		require.NoError(t, err)

		_, err = deadlockPair(ctx, pool)
		require.ErrorContains(t, err, "deadlock_test")
	})
}

// INT-WL-004: lock-storm holds every session it was asked for in PostgreSQL,
// whatever the machine's CPU count, and reports the wait without the hold.
func TestINTWL004_LockStormOpensEverySession(t *testing.T) {
	pgtest.ForEach(t, func(t *testing.T, pg *pgtest.PG) {
		pg.Lock(t)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		const sessions = 30
		pool := workloadPool(t, ctx, pg, sessions, "lockstorm_test", 1)

		report := newReport("lock-storm", 1)
		done := make(chan error, 1)
		go func() { done <- lockStorm(ctx, pool, sessions, 2*time.Second, 20*time.Millisecond, &report) }()

		observer := pg.Pool(t, "app", pgtest.RoleSuperuser)
		require.Eventually(t, func() bool {
			var waiting int
			err := observer.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
				WHERE wait_event_type = 'Lock' AND query LIKE '%lockstorm_test%'`).Scan(&waiting)
			return err == nil && waiting >= sessions-5
		}, 2*time.Second, 20*time.Millisecond, "the storm never held its sessions in PostgreSQL")

		require.NoError(t, <-done)
		require.Positive(t, report.Succeeded)
		require.Zero(t, report.Failed)
		require.Greater(t, report.Details["max_wait_ms"], 100.0)
	})
}

// INT-WL-005: race makes transactions wait for each other and counts it.
func TestINTWL005_RaceObservesConflicts(t *testing.T) {
	pgtest.ForEach(t, func(t *testing.T, pg *pgtest.PG) {
		pg.Lock(t)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		pool := workloadPool(t, ctx, pg, 20, "race_test", 100)

		report := newReport("race", 1)
		require.NoError(t, race(ctx, pool, 20, 100, time.Second, &report))
		require.Zero(t, report.Failed)
		require.Positive(t, report.Details["observed_conflicts"])

		// A run in which every transaction fails is an error, not a quiet report.
		_, err := pool.Exec(ctx, "DROP TABLE race_test")
		require.NoError(t, err)
		failed := newReport("race", 1)
		require.ErrorContains(t, race(ctx, pool, 2, 100, 50*time.Millisecond, &failed), "race_test")
		require.Zero(t, failed.Succeeded)
		require.Positive(t, failed.Failed)
	})
}

// INT-WL-006: the workers of oltp share the target rate; each one used to run
// at the whole of it.
func TestINTWL006_OLTPKeepsTheTargetRate(t *testing.T) {
	pgtest.ForEach(t, func(t *testing.T, pg *pgtest.PG) {
		pg.Lock(t)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		pool := workloadPool(t, ctx, pg, 0, "oltp_test", oltpRows)

		report := newReport("oltp", 1)
		require.NoError(t, oltp(ctx, pool, 40, 3*time.Second, &report))
		// 120 transactions at most: a slow machine may miss ticks, never add any.
		require.LessOrEqual(t, report.Succeeded+report.Failed, 125)
		require.Greater(t, report.Succeeded, 30)
	})
}
