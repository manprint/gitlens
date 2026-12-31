package main

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// lockStorm creates lock contention: sessions connections take SELECT ... FOR
// UPDATE on one row over and over, each holding it for hold. The report gives
// the longest a session waited for the row.
func lockStorm(ctx context.Context, pool *pgxpool.Pool, sessions int, duration, hold time.Duration, report *Report) error {
	done := time.Now().Add(duration)
	var mu sync.Mutex
	var maxWait time.Duration
	var succeeded, failed int
	var firstErr error

	var wg sync.WaitGroup
	for i := 0; i < sessions; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(done) {
				wait, err := lockRow(ctx, pool, hold)
				mu.Lock()
				if err != nil {
					failed++
					if firstErr == nil {
						firstErr = err
					}
				} else {
					succeeded++
					maxWait = max(maxWait, wait)
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	report.Succeeded = succeeded
	report.Failed = failed
	report.Details["sessions"] = sessions
	report.Details["attempts"] = succeeded + failed
	report.Details["max_wait_ms"] = maxWait.Seconds() * 1000
	if succeeded == 0 {
		return firstErr // nothing contended for the row: there was no storm
	}
	return nil
}

// lockRow takes the row, holds it, commits, and returns how long it waited.
func lockRow(ctx context.Context, pool *pgxpool.Pool, hold time.Duration) (time.Duration, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	start := time.Now()
	if _, err := tx.Exec(ctx, "SELECT 1 FROM lockstorm_test WHERE id = 1 FOR UPDATE"); err != nil {
		return 0, err
	}
	wait := time.Since(start)

	// The default is deliberately short for the load scenario. UI acceptance can
	// opt into a longer hold so the 10s lock sampler observes a stable blocking
	// pair.
	time.Sleep(hold)
	return wait, tx.Commit(ctx)
}
