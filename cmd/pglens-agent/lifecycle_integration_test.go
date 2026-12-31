//go:build integration

package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/manprint/pglens/internal/wire"
	"github.com/manprint/pglens/test/pgtest"
)

// stallProxy forwards TCP connections to a target until stall is called. From
// then on it still accepts connections and passes nothing on: a server whose
// host is frozen, or behind a firewall that drops packets.
type stallProxy struct {
	addr    string
	mu      sync.Mutex
	stalled bool
}

func (p *stallProxy) stall() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stalled = true
}

func (p *stallProxy) isStalled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stalled
}

func (p *stallProxy) pump(dst io.Writer, src io.Reader) error {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 && !p.isStalled() {
			if _, err := dst.Write(buf[:n]); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
	}
}

func newStallProxy(t *testing.T, target string) *stallProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	p := &stallProxy{addr: ln.Addr().String()}
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = client.Close() }()
				backend, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer func() { _ = backend.Close() }()
				go func() {
					_ = p.pump(client, backend)
					// A real peer that closes ends the connection; a stalled one says nothing.
					if !p.isStalled() {
						_ = client.Close()
					}
				}()
				_ = p.pump(backend, client)
			}()
		}
	}()
	return p
}

// pushSink is a server that accepts every push and keeps what the pushes held.
type pushSink struct {
	mu     sync.Mutex
	checks map[string]bool
}

func (s *pushSink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/push" {
		// The command poll: nothing to run, answered slowly as a long poll is.
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	zr, err := gzip.NewReader(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var env wire.Envelope
	if err := json.NewDecoder(zr).Decode(&env); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, inst := range env.Instances {
		for _, res := range inst.Results {
			s.checks[res.Check] = true
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *pushSink) has(check string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checks[check]
}

// TestINTRUN005_RunShipsAndStopsOnSIGTERM runs the agent as its container does,
// from the configuration file to SIGTERM: checks, activity sampling, host
// metrics and the log reader reach the server. The stop comes while the target
// no longer answers, and must still end inside the 10 seconds Docker allows
// before it kills the container.
func TestINTRUN005_RunShipsAndStopsOnSIGTERM(t *testing.T) {
	pg := pgtest.StartLogging(t, 18, "stderr")
	ctx := context.Background()
	super := pg.Pool(t, "app", pgtest.RoleSuperuser)
	cfg, err := pgx.ParseConfig(pg.DSN("app", pgtest.RoleT0))
	require.NoError(t, err)
	for _, fn := range []string{"pg_read_binary_file(text,bigint,bigint,boolean)", "pg_current_logfile(text)"} {
		_, err = super.Exec(ctx, "GRANT EXECUTE ON FUNCTION "+fn+" TO "+pgx.Identifier{cfg.User}.Sanitize())
		require.NoError(t, err)
	}

	proxy := newStallProxy(t, fmt.Sprintf("%s:%d", cfg.Host, cfg.Port))
	sink := &pushSink{checks: map[string]bool{}}
	srv := httptest.NewServer(sink)
	defer srv.Close()

	dir := t.TempDir()
	config := fmt.Sprintf(`
server:
  url: %s
  token: test-token
identity_path: %s
push_interval: 1s
host:
  interval: 1s
buffer:
  path: %s
targets:
  - name: lifecycle
    dsn: postgres://%s:%s@%s/app?sslmode=disable
    host_local: true
    databases:
      include: ["^app$"]
checks:
  activity: { interval: 1s }
  logs: { enabled: true, source: sql, interval: 1s }
`, srv.URL, filepath.Join(dir, "identity.json"), filepath.Join(dir, "buffer"), cfg.User, cfg.Password, proxy.addr)
	path := filepath.Join(dir, "agent.yaml")
	require.NoError(t, os.WriteFile(path, []byte(config), 0o600))
	t.Setenv("PGLENS_IDENTITY_PATH", filepath.Join(dir, "identity.json"))
	t.Setenv("PGLENS_HEALTHZ_LISTEN", "127.0.0.1:0")

	// The signal goes to this process: without a handler of its own, one that
	// arrives when the agent is no longer listening would end the test run.
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, syscall.SIGTERM)
	defer signal.Stop(guard)

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runAgentCommand([]string{"--config", path})
	}()

	for _, want := range []string{"activity", "ash", "host", "logs", "agent_self"} {
		require.Eventually(t, func() bool { return sink.has(want) }, 60*time.Second, 50*time.Millisecond, "no result of the check %q reached the server", want)
	}

	proxy.stall()
	// Long enough for the checks of the next second to be waiting on the target.
	time.Sleep(1500 * time.Millisecond)
	began := time.Now()
	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGTERM))
	select {
	case <-stopped:
		t.Logf("stopped in %s", time.Since(began).Round(time.Millisecond))
		require.Less(t, time.Since(began), 9*time.Second, "Docker kills a container 10 s after SIGTERM")
	case <-time.After(60 * time.Second):
		t.Fatal("the agent did not stop within a minute of SIGTERM")
	}
}
