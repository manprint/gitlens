package main

import (
	"context"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// oltpRows is the size of the table the transactions read and write.
const oltpRows = 100

// oltp generates a pgbench-shaped read/write workload at about targetTPS. It's
// used as realistic background noise so scenarios don't run against an
// unnaturally idle database.
func oltp(ctx context.Context, pool *pgxpool.Pool, targetTPS int, duration time.Duration, report *Report) error {
	numWorkers := 4
	if targetTPS < 10 {
		numWorkers = 1
	}
	// The workers share the target: each one starts a transaction every
	// numWorkers-th of the interval between two transactions.
	every := time.Duration(float64(time.Second) * float64(numWorkers) / float64(targetTPS))

	runCtx, stop := context.WithTimeout(ctx, duration)
	defer stop()

	var wg sync.WaitGroup
	var successCount, failureCount atomic.Int64
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(every)
			defer ticker.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
					// On ctx, not runCtx: the end of the run must not abort the
					// transaction under way and count it as failed.
					if err := runOLTPTransaction(ctx, pool); err != nil {
						failureCount.Add(1)
					} else {
						successCount.Add(1)
					}
				}
			}
		}()
	}
	wg.Wait()

	report.Succeeded = int(successCount.Load())
	report.Failed = int(failureCount.Load())
	report.Details["target_tps"] = targetTPS
	report.Details["num_workers"] = numWorkers
	report.Details["total_transactions"] = successCount.Load() + failureCount.Load()

	return nil
}

// runOLTPTransaction executes a single OLTP transaction (mix of reads and writes).
func runOLTPTransaction(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Randomly decide between read and write operations
	for i := 0; i < 3; i++ {
		if rand.Float64() < 0.7 {
			// 70% reads
			id := rand.Intn(oltpRows) + 1
			var value int
			err = tx.QueryRow(ctx, "SELECT value FROM oltp_test WHERE id = $1", id).Scan(&value)
			if err != nil {
				return err
			}
		} else {
			// 30% writes
			id := rand.Intn(oltpRows) + 1
			newValue := rand.Intn(1000)
			_, err = tx.Exec(ctx, "UPDATE oltp_test SET value = $1 WHERE id = $2", newValue, id)
			if err != nil {
				return err
			}
		}
	}

	return tx.Commit(ctx)
}
