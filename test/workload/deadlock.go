package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// deadlock provokes deadlocks for duration, pairs of them in each round, and
// reports how many PostgreSQL detected.
func deadlock(ctx context.Context, pool *pgxpool.Pool, pairs int, duration time.Duration, report *Report) error {
	done := time.Now().Add(duration)
	attempts, detected := 0, 0

	for time.Now().Before(done) {
		for i := 0; i < pairs; i++ {
			attempts++
			found, err := deadlockPair(ctx, pool)
			if err != nil {
				return err
			}
			if found {
				detected++
			}
		}
	}

	report.Succeeded = detected
	report.Failed = attempts - detected
	report.Details["pairs_attempted"] = attempts
	report.Details["deadlocks_detected"] = detected
	return nil
}

// deadlockPair runs two transactions that update the same two rows in opposite
// order, with a barrier between the two updates, so each one holds the row the
// other needs. It reports whether PostgreSQL ended one of them with
// deadlock_detected; any other error is returned.
func deadlockPair(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	const update = "UPDATE deadlock_test SET value = value + 1 WHERE id = $1"
	var wg, firstUpdated sync.WaitGroup
	wg.Add(2)
	firstUpdated.Add(2)

	run := func(first, second int) error {
		tx, err := pool.Begin(ctx)
		if err == nil {
			defer func() { _ = tx.Rollback(ctx) }()
			_, err = tx.Exec(ctx, update, first)
		}
		// Reported even on failure: the other transaction would otherwise wait
		// at the barrier for good.
		firstUpdated.Done()
		if err != nil {
			return err
		}
		firstUpdated.Wait()
		if _, err := tx.Exec(ctx, update, second); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}

	errs := make([]error, 2)
	go func() { defer wg.Done(); errs[0] = run(1, 2) }()
	go func() { defer wg.Done(); errs[1] = run(2, 1) }()
	wg.Wait()

	found := false
	for _, err := range errs {
		var pgErr *pgconn.PgError
		switch {
		case err == nil:
		case errors.As(err, &pgErr) && pgErr.Code == "40P01":
			found = true
		default:
			return false, err
		}
	}
	return found, nil
}
