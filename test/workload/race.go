package main

import (
	"context"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// raceHotRows bounds how many of the table's `rows` are actually contended.
// Uniformly spreading workers across all `rows` (e.g. 20 workers over 100
// rows) makes genuine collisions the minority case — most sampled instants
// then show each worker idling between its own UPDATE and COMMIT
// (wait_event=ClientRead), which outnumbers the collision samples and wins
// the "dominant wait event" comparison (observed live: ClientRead dominant,
// 354 samples, zero Lock/transactionid). `race` is deliberately a
// worst-case contention generator, not a realistic uniform load (that's
// oltp's job), so it concentrates all workers on a small hot set regardless
// of how large the table itself is — `--rows` still governs how large the
// table is, just not how many of its rows are actually contended.
const raceHotRows = 5

// race creates transactionid lock contention (distinct from lockStorm's
// tuple-level FOR UPDATE contention): N workers each pick a row out of a
// small hot set and UPDATE it, holding the transaction open briefly before
// committing. With few enough hot rows and enough concurrent workers, two
// sessions frequently target the SAME row while one's UPDATE is still
// uncommitted — the second must wait on the first's transaction id, which
// PostgreSQL reports as wait_event_type=Lock, wait_event=transactionid
// (never wait_event=tuple, which is what a plain row lock wait — like
// lockStorm's SELECT...FOR UPDATE — produces instead).
func race(ctx context.Context, pool *pgxpool.Pool, workers, rows int, duration time.Duration, report *Report) error {
	done := time.Now().Add(duration)
	var succeeded, failed, conflicts atomic.Int64
	var errOnce sync.Once
	var firstErr error

	hotRows := raceHotRows
	if rows < hotRows {
		hotRows = rows
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(done) {
				id := rand.Intn(hotRows) + 1 //nolint:gosec // deterministic replay via --seed is the point, matching every other workload command's use of the package-level rand source
				wait, err := raceUpdate(ctx, pool, id)
				if err != nil {
					failed.Add(1)
					errOnce.Do(func() { firstErr = err })
					continue
				}
				succeeded.Add(1)
				if wait > 50*time.Millisecond {
					// An UPDATE by primary key takes far less than this unless it
					// waits for another transaction on the same row.
					conflicts.Add(1)
				}
			}
		}()
	}

	wg.Wait()

	report.Succeeded = int(succeeded.Load())
	report.Failed = int(failed.Load())
	report.Details["workers"] = workers
	report.Details["rows"] = rows
	report.Details["attempts"] = succeeded.Load() + failed.Load()
	report.Details["observed_conflicts"] = conflicts.Load()

	if succeeded.Load() == 0 {
		return firstErr // no transaction ran: there was no contention to observe
	}
	return nil
}

// raceUpdate updates one row, keeps the transaction open, commits, and returns
// how long the UPDATE took.
func raceUpdate(ctx context.Context, pool *pgxpool.Pool, id int) (time.Duration, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	start := time.Now()
	if _, err := tx.Exec(ctx, "UPDATE race_test SET value = value + 1 WHERE id = $1", id); err != nil {
		return 0, err
	}
	wait := time.Since(start)

	// Hold the row's transaction id long enough for a concurrent worker
	// targeting the same id to actually block on it, and long enough for ASH's
	// 1s sampling cadence to have a real chance of catching the wait.
	time.Sleep(200 * time.Millisecond)
	return wait, tx.Commit(ctx)
}
