package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // PGLENS_TZ works on an image without a zoneinfo database

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/manprint/pglens/internal/advisor"
	"github.com/manprint/pglens/internal/alert"
	"github.com/manprint/pglens/internal/i18n"
	"github.com/manprint/pglens/internal/server"
	"github.com/manprint/pglens/internal/store"
	"github.com/manprint/pglens/internal/webui"
)

var version = "dev" // overridden at build time with -ldflags

func main() {
	os.Exit(run())
}

// run is main with its exit status returned rather than passed to os.Exit,
// so that the deferred stops and the pool close run before the process ends.
func run() int {
	showVersion := flag.Bool("version", false, "print version and exit")
	healthcheck := flag.Bool("healthcheck", false, "GET /readyz on the configured listen address, exit 0 if it returns 200 else 1 (for Docker HEALTHCHECK — the distroless image has no shell or curl to do this any other way)")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return 0
	}
	if *healthcheck {
		return runHealthcheck()
	}
	token, err := server.LoadBootstrapToken(nil, nil)
	if err != nil {
		log.Fatalf("bootstrap token: %v", err)
	}
	listen := os.Getenv("PGLENS_LISTEN")
	if listen == "" {
		listen = ":8080"
	}

	startupCtx := context.Background()
	// The three engines run on engineCtx, so a stop can end a pass in progress.
	engineCtx, cancelEngines := context.WithCancel(context.Background())
	defer cancelEngines()
	var pool *pgxpool.Pool
	if dsn := os.Getenv("PGLENS_DSN"); dsn != "" {
		poolCfg, cfgErr := pgxpool.ParseConfig(dsn)
		if cfgErr != nil {
			log.Fatalf("parse PGLENS_DSN: %v", cfgErr)
		}
		// pgxpool defaults MaxConns to max(4, NumCPU). Three background
		// engines (staleness, alerts, advisor) each pin one connection for
		// the whole process to hold their session-scoped advisory lock, so on
		// a small container the default leaves a single connection for the
		// entire ingest and read API — and the leaders themselves need a
		// second connection to do any work, which is a live starvation
		// (and, under load, effectively a deadlock) shape. Floor the pool
		// above the three pinned sessions; an explicit pool_max_conns in the
		// DSN still wins.
		const pinnedLeaderConns = 3
		const minUsableConns = 8
		if !strings.Contains(dsn, "pool_max_conns") && poolCfg.MaxConns < pinnedLeaderConns+minUsableConns {
			poolCfg.MaxConns = pinnedLeaderConns + minUsableConns
		}
		// A pinned leader session that PostgreSQL closes underneath us is
		// detected by the engines' own IsClosed() checks, but only once they
		// next tick; health checking the idle connections keeps the pool from
		// handing out sockets that are already dead.
		if poolCfg.HealthCheckPeriod == 0 {
			poolCfg.HealthCheckPeriod = 30 * time.Second
		}
		pool, err = pgxpool.NewWithConfig(startupCtx, poolCfg)
		if err != nil {
			log.Fatalf("connect db: %v", err)
		}
		if err := store.Migrate(startupCtx, pool); err != nil {
			log.Fatalf("migrate: %v", err)
		}
	} else {
		log.Println("PGLENS_DSN not set; running without a database (ingest and API calls are no-ops)")
	}

	auth := server.NewAuth(token)
	inv := server.NewInventory(pool)
	pipeline := server.NewPipeline(pool, nil)
	api := server.NewAPI(pool)
	api.SetAuth(auth)
	topoAPI := server.NewTopologyAPI(pool)
	ashAPI := server.NewAshAPI(pool)
	staleness := server.NewStaleness(pool, nil)
	staleness.Start(engineCtx)

	alertCfg, err := server.LoadAlertConfig(nil, nil)
	if err != nil {
		log.Fatalf("alert configuration: %v", err)
	}
	uiCfg, err := server.LoadUIConfig(nil, nil)
	if err != nil {
		log.Fatalf("UI configuration: %v", err)
	}
	uiCfg.MCP, err = server.LoadMCPConfig(nil)
	if err != nil {
		log.Fatalf("MCP configuration: %v", err)
	}
	uiCfg.MCP.Version = version
	if uiCfg.MCP.Enabled {
		log.Println("PGLENS_MCP_ENABLED=true; read-only MCP endpoint at POST /mcp")
	}
	switch {
	case !uiCfg.Enabled:
		log.Println("PGLENS_UI_ENABLED=false; UI disabled")
	case uiCfg.Password == "":
		log.Println("PGLENS_UI_ENABLED=true; UI enabled but no password configured; API requests will be rejected")
	default:
		log.Println("PGLENS_UI_ENABLED=true; UI enabled")
	}
	// PGLENS_LANG is the language of the notifications and the console's
	// default (en, it); PGLENS_TZ the IANA zone both write times in
	// (Europe/Rome). Empty or unknown keeps en and UTC.
	lang := i18n.Resolve(os.Getenv("PGLENS_LANG"))
	loc := notificationLocation(os.Getenv("PGLENS_TZ"))
	uiCfg.Language, uiCfg.TimeZone = lang, loc.String()
	sessionStore := server.NewSessionStore(uiCfg.SessionTTL)
	var alertStore alert.Store
	var alertSources []alert.Source
	var alertNotifier alert.Notifier
	// The channels are built with or without a database, so the console can
	// read their status and send a test message through them either way. The
	// notifier holds the slot of every kind, configured or not, so an address
	// set from the console later is delivered to without a restart.
	channels := wireNotificationChannels(startupCtx, api, alertCfg)
	if pool != nil {
		alertStore = alert.NewPgStore(pool)
		alertSources = []alert.Source{alert.NewMetricSource(pool, alertCfg.Interval), alert.NewEventSource(pool, alertCfg.Interval)}
		// The detail names the table, the row, the sessions and what to do.
		log.Printf("notifications in %q, times in %s", lang, loc)
		alertNotifier = alert.NewChannelNotifierWith(alertStore, server.NewAlertDescriber(pool, lang).InLocation(loc), channels...)
	}
	alertEngine := alert.NewEngineWithInterval(pool, nil, alertCfg.Interval, alertStore, alertNotifier, alertSources)
	alertEngine.Start(engineCtx)
	advisorEngine := advisor.NewEngine(pool, nil, 0)
	// The rules disabled from the console (11.4) are read by the server and
	// handed to the engine, which never reads their table itself.
	advisorEngine.SetOverridesSource(server.AdvisorOverridesSource(pool))
	// The observation windows set from the console (13.2) reach the rules the
	// same way.
	advisorEngine.SetWindowsSource(server.AdvisorWindowsSource(pool))
	advisorEngine.Start(engineCtx)
	alertAPI := server.NewAlertAPI(pool, alertStore)
	assets, err := webui.Assets()
	if err != nil {
		log.Fatalf("web UI assets: %v", err)
	}
	router := server.NewRouter(uiCfg, assets, sessionStore, auth, inv, pipeline, api, topoAPI, ashAPI, alertAPI)
	// Requests inherit requestCtx. Shutdown waits for the requests in flight
	// but does not cancel them, so one stuck on a lock would keep its pooled
	// connection, and the pool close would wait for it past the budget.
	requestCtx, cancelRequests := context.WithCancel(context.Background())
	srv := newHTTPServer(listen, router, requestCtx)
	listenErr := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			// Reported, not log.Fatal'd from inside a goroutine: os.Exit skips
			// the engines' Stop and the pool close, leaving the advisory locks
			// held until PostgreSQL times the sessions out.
			listenErr <- err
		}
	}()
	// Wait for a signal, or for the listener to fail. A listener that fails
	// is an error exit, so a supervisor that restarts on failure does.
	exitCode := 0
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	select {
	case <-ch:
	case err := <-listenErr:
		log.Printf("listen: %v", err)
		exitCode = 1
	}
	// The engines stop while the requests finish, so the two share one budget.
	engines := stopAll(cancelEngines, shutdownBudget, staleness.Stop, alertEngine.Stop, advisorEngine.Stop)
	if err := shutdownServer(srv, cancelRequests, shutdownBudget); err != nil {
		log.Printf("shutdown: %v", err)
	}
	<-engines
	if pool != nil {
		<-stopAll(func() {}, shutdownPoolBudget, pool.Close)
	}
	return exitCode
}

// The stop has to end within the 10 seconds Docker gives a container before it
// kills it: the budget of the requests and of the engines, then the one of the
// database connections.
const (
	shutdownBudget     = 5 * time.Second
	shutdownPoolBudget = 2 * time.Second
)

// stopAll runs the stops together and returns a channel that is closed when all
// have returned, or a second after budget. cancel is called when the budget is
// spent, to end what a stop is still waiting for.
func stopAll(cancel context.CancelFunc, budget time.Duration, stops ...func()) <-chan struct{} {
	var wg sync.WaitGroup
	for _, stop := range stops {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop()
		}()
	}
	returned := make(chan struct{})
	go func() {
		wg.Wait()
		close(returned)
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-returned:
			return
		case <-time.After(budget):
			cancel()
		}
		select {
		case <-returned:
		case <-time.After(time.Second):
		}
	}()
	return done
}

// newHTTPServer builds the HTTP server for router. Its requests inherit
// requestCtx, which shutdownServer cancels, and learn from the server when a
// stop begins (server.WithDraining).
func newHTTPServer(listen string, router http.Handler, requestCtx context.Context) *http.Server {
	draining, drain := context.WithCancel(context.Background())
	requestCtx = server.WithDraining(requestCtx, draining)
	srv := &http.Server{
		Addr:    listen,
		Handler: router,
		BaseContext: func(net.Listener) context.Context {
			return requestCtx
		},
		// Without these a peer that opens a connection and dribbles (or never
		// finishes) its request headers pins a server goroutine and a
		// connection slot indefinitely — the classic Slowloris shape, and the
		// reason gosec flags a bare http.Server. ReadTimeout has to cover a
		// full 32 MiB ingest body over a slow link, hence the asymmetry with
		// ReadHeaderTimeout.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 16,
	}
	srv.RegisterOnShutdown(drain)
	return srv
}

// shutdownServer stops srv and gives its requests budget to finish. Requests
// still running when the budget is spent are cancelled, so they release their
// database connections before the caller closes the pool.
func shutdownServer(srv *http.Server, cancelRequests context.CancelFunc, budget time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	err := srv.Shutdown(ctx)
	cancelRequests()
	return err
}

// runHealthcheck is invoked as `pglens-server --healthcheck` from the
// container's own HEALTHCHECK directive. It reads PGLENS_LISTEN the same way
// main() does, so it always checks the address the running server actually
// bound, even if PGLENS_LISTEN is overridden from the default.
func runHealthcheck() int {
	listen := os.Getenv("PGLENS_LISTEN")
	if listen == "" {
		listen = ":8080"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(healthcheckURL(listen, "/readyz"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "healthcheck: /readyz returned", resp.StatusCode)
		return 1
	}
	return 0
}

// healthcheckURL is the URL the --healthcheck probe requests for path on the
// address the process listens on. A specific host is probed as it is, because
// a bind to one address does not accept on loopback. Only an unspecified host
// (empty, 0.0.0.0 or ::) falls back to 127.0.0.1, which such a bind accepts on.
//
// cmd/pglens-agent/main.go has the same function. TestHealthcheckURL in
// cmd/pglens-agent/main_test.go and in this package's main_test.go check the
// same cases, and the two binaries do not share a package, so the copies change
// together.
func healthcheckURL(listen, path string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		// A bare port has no host part to keep.
		host, port = "", listen
	}
	if host == "" || net.ParseIP(host).IsUnspecified() {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + path
}

// notificationLocation loads the IANA zone name; empty or unknown is UTC.
func notificationLocation(name string) *time.Location {
	if name == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		log.Printf("warning: PGLENS_TZ %q: %v; notification times stay in UTC", name, err)
		return time.UTC
	}
	return loc
}
