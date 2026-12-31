//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// TestINTSRV001_ServesAndStopsOnSIGTERM runs the server as its container does:
// it migrates an empty database, answers, and on SIGTERM ends with status 0
// well inside the 10 seconds Docker allows, although an agent is waiting on its
// command poll, as every agent always is. The next server finds the leader
// locks free.
func TestINTSRV001_ServesAndStopsOnSIGTERM(t *testing.T) {
	if os.Getenv(serverChildEnv) == "1" {
		main()
		return
	}
	ctx := context.Background()
	c, err := postgres.Run(ctx, "timescale/timescaledb:2.32.3-pg17",
		postgres.WithDatabase("pglens"), postgres.WithUsername("postgres"), postgres.WithPassword("test"),
		testcontainers.WithWaitStrategy(wait.ForAll(
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
			wait.ForListeningPort("5432/tcp")).WithDeadline(2*time.Minute)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Terminate(context.Background()) })
	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	free, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := free.Addr().String()
	require.NoError(t, free.Close())

	const token = "test-bootstrap-token"
	cmd := exec.Command(os.Args[0], "-test.run=^TestINTSRV001_ServesAndStopsOnSIGTERM$")
	cmd.Env = []string{
		serverChildEnv + "=1",
		"PGLENS_LISTEN=" + addr,
		"PGLENS_BOOTSTRAP_TOKEN=" + token,
		"PGLENS_DSN=" + dsn,
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	require.NoError(t, cmd.Start())
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	require.Eventually(t, func() bool {
		resp, err := http.Get("http://" + addr + "/readyz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, 90*time.Second, 100*time.Millisecond, "the server never became ready")

	// The three engines take their locks on their first pass.
	db, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	defer func() { _ = db.Close(ctx) }()
	locks := func() (n int) {
		require.NoError(t, db.QueryRow(ctx, "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND granted").Scan(&n))
		return n
	}
	require.Eventually(t, func() bool { return locks() >= 2 }, time.Minute, 200*time.Millisecond, "no engine became the leader")

	const agentID = "11111111-1111-4111-8111-111111111111"
	poll := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/v1/agents/"+agentID+"/commands?wait=25s", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-PGLENS-Agent-ID", agentID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			poll <- 0
			return
		}
		var body any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		_ = resp.Body.Close()
		poll <- resp.StatusCode
	}()
	select {
	case code := <-poll:
		t.Fatalf("the poll answered %d instead of waiting", code)
	case <-time.After(1500 * time.Millisecond):
	}

	began := time.Now()
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	select {
	case err := <-exited:
		t.Logf("stopped in %s", time.Since(began).Round(time.Millisecond))
		require.NoError(t, err, "a stop is not a failure:\n%s", output.String())
		require.Less(t, time.Since(began), 5*time.Second, "the command poll must not hold the server up")
	case <-time.After(time.Minute):
		t.Fatalf("the server did not stop:\n%s", output.String())
	}
	require.Equal(t, http.StatusNoContent, <-poll, "the poll ends as one with nothing to do")
	require.NotContains(t, output.String(), "shutdown:")
	require.Eventually(t, func() bool { return locks() == 0 }, 5*time.Second, 100*time.Millisecond)
}
