package agent

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manprint/pglens/internal/store"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// TestConfig_UnknownKeyIsAnError verifies that unknown YAML keys cause parse errors.
func TestConfig_UnknownKeyIsAnError(t *testing.T) {
	yaml := `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
push_interval: 15s
buffer:
  path: /var/lib/pglens/buffer
  max_size: 512MiB
  max_age: 6h
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
    cluster_name: test-cluster
    databases:
      max: 10
checks:
  activity:
    interval: 10s
unknown_key: should_fail
`
	tmpfile := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(tmpfile) }()

	_, err := LoadConfig(tmpfile)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown")
}

// TestConfig_Defaults verifies that omitted fields take documented defaults.
func TestConfig_Defaults(t *testing.T) {
	yaml := `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity: {}
`
	tmpfile := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(tmpfile) }()

	cfg, err := LoadConfig(tmpfile)
	require.NoError(t, err)
	// If not specified in YAML, GetParsedPushInterval returns default of 15s
	require.Equal(t, 15*time.Second, cfg.GetParsedPushInterval())
}

func TestConfig_LocksDefaultInterval(t *testing.T) {
	yaml := `server: {url: http://localhost:8080, token: test}
identity_path: /tmp/id
buffer: {path: /tmp/buf}
targets: [{name: pg, dsn: postgres://localhost/app}]
checks: {locks: {}}`
	path := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(path) }()
	cfg, err := LoadConfig(path)
	require.NoError(t, err)
	require.Equal(t, time.Duration(0), cfg.GetCheckInterval("locks"))
}

func loadChecksYAML(t *testing.T, checks string) *Config {
	t.Helper()
	yaml := `server: {url: http://localhost:8080, token: test}
identity_path: /tmp/id
buffer: {path: /tmp/buf}
targets: [{name: pg, dsn: postgres://localhost/app}]
checks: ` + checks
	path := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(path) }()
	cfg, err := LoadConfig(path)
	require.NoError(t, err)
	return cfg
}

// ACTCFG-001, -004
func TestConfig_ByApplicationDefaultsTrue(t *testing.T) {
	cfg := loadChecksYAML(t, `{activity: {}}`)
	require.Nil(t, cfg.Checks["activity"].ByApplication, "an omitted key stays nil")
	require.True(t, cfg.Checks["activity"].ByApplicationEnabled())
	require.True(t, CheckConfig{}.ByApplicationEnabled())

	round, err := yaml.Marshal(cfg.Checks)
	require.NoError(t, err)
	require.NotContains(t, string(round), "by_application")
	var back ChecksConfig
	require.NoError(t, yaml.Unmarshal(round, &back))
	require.Nil(t, back["activity"].ByApplication)
}

// ACTCFG-002, -003
func TestConfig_ByApplicationExplicitFalse(t *testing.T) {
	cfg := loadChecksYAML(t, `{activity: {by_application: false}}`)
	require.NotNil(t, cfg.Checks["activity"].ByApplication)
	require.False(t, *cfg.Checks["activity"].ByApplication)
	require.False(t, cfg.Checks["activity"].ByApplicationEnabled())

	cfg = loadChecksYAML(t, `{activity: {by_application: true}}`)
	require.True(t, cfg.Checks["activity"].ByApplicationEnabled())
}

// ACTCFG-005: the raw session text is opt-in.
func TestConfig_SessionQueryTextDefaultsFalse(t *testing.T) {
	require.False(t, loadChecksYAML(t, `{locks: {}}`).Checks["locks"].SessionQueryTextEnabled())
	require.False(t, loadChecksYAML(t, `{locks: {session_query_text: false}}`).Checks["locks"].SessionQueryTextEnabled())
	require.True(t, loadChecksYAML(t, `{locks: {session_query_text: true}}`).Checks["locks"].SessionQueryTextEnabled())
}

func TestConfig_ExampleFileParses(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "deploy", "agent.example.yaml"))
	require.NoError(t, err)
	text := strings.Replace(string(data), "token_file: /run/secrets/pglens_token", "token: test", 1)
	path := writeConfigFile(t, text)
	defer func() { _ = os.Remove(path) }()
	_, err = LoadConfig(path)
	require.NoError(t, err)
}

func TestConfig_ParsesBufferAndCheckOverrides(t *testing.T) {
	yaml := `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
  max_size: 64KiB
  max_age: 2h
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity:
    interval: 2s
    top_n: 7
`
	cfg, err := LoadConfig(writeConfigFile(t, yaml))
	require.NoError(t, err)
	require.Equal(t, int64(64*1024), cfg.GetParsedBufferMaxSize())
	require.Equal(t, 2*time.Hour, cfg.GetParsedBufferMaxAge())
	require.Equal(t, 2*time.Second, cfg.GetCheckInterval("activity"))
}

// TestConfig_EnvOverrides verifies that environment variables override file settings.
func TestConfig_EnvOverrides(t *testing.T) {
	yaml := `
server:
  url: http://localhost:8080
  token: file-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity: {}
`
	tmpfile := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(tmpfile) }()

	// Set environment overrides
	t.Setenv("PGLENS_SERVER_URL", "http://override:9999")
	t.Setenv("PGLENS_BOOTSTRAP_TOKEN", "env-token")

	cfg, err := LoadConfig(tmpfile)
	require.NoError(t, err)
	require.Equal(t, "http://override:9999", cfg.Server.URL)
	require.Equal(t, "env-token", cfg.Server.Token)
}

// TestConfig_TokenFileRead verifies that token files are read and trailing whitespace is stripped.
func TestConfig_TokenFileRead(t *testing.T) {
	tmpdir := t.TempDir()
	tokenFile := filepath.Join(tmpdir, "token")
	err := os.WriteFile(tokenFile, []byte("secret-token\n  \n"), 0600)
	require.NoError(t, err)

	yaml := fmt.Sprintf(`
server:
  url: http://localhost:8080
  token_file: %s
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity: {}
`, tokenFile)
	tmpfile := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(tmpfile) }()

	cfg, err := LoadConfig(tmpfile)
	require.NoError(t, err)
	require.Equal(t, "secret-token", cfg.Server.Token)
}

// TestConfig_TokenFileRead_Unreadable verifies that unreadable token files produce clear errors.
func TestConfig_TokenFileRead_Unreadable(t *testing.T) {
	yaml := `
server:
  url: http://localhost:8080
  token_file: /nonexistent/token/file
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity: {}
`
	tmpfile := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(tmpfile) }()

	_, err := LoadConfig(tmpfile)
	require.Error(t, err)
	require.Contains(t, err.Error(), "token file")
}

// TestConfig_DSNNeverLogged verifies that the DSN (with password) never appears in Config string or error messages.
func TestConfig_DSNNeverLogged(t *testing.T) {
	yaml := `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens:secretpassword@localhost/postgres
checks:
  activity: {}
`
	tmpfile := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(tmpfile) }()

	cfg, err := LoadConfig(tmpfile)
	require.NoError(t, err)

	// Check that Config.String() doesn't contain the password
	configStr := cfg.String()
	require.NotContains(t, configStr, "secretpassword")
	require.NotContains(t, configStr, "postgres://pglens:secretpassword")
}

// TestConfig_Validation verifies that invalid configurations are rejected with clear messages.
func TestConfig_Validation(t *testing.T) {
	tests := []struct {
		name   string
		yaml   string
		errMsg string
	}{
		{
			name: "empty_targets",
			yaml: `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets: []
checks:
  activity: {}
`,
			errMsg: "targets",
		},
		{
			name: "malformed_dsn",
			yaml: `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: not-a-dsn
checks:
  activity: {}
`,
			errMsg: "dsn",
		},
		{
			name: "negative_max_databases",
			yaml: `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
    databases:
      max: -1
checks:
  activity: {}
`,
			errMsg: "max",
		},
		{
			name: "duplicate_target_name",
			yaml: `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost:5432/postgres
  - name: pg-app
    dsn: postgres://pglens@localhost:5433/postgres
checks:
  activity: {}
`,
			errMsg: "duplicates",
		},
		{
			// A push interval that is not positive has no ticker: the agent
			// would panic at start rather than refuse the config.
			name: "zero_push_interval",
			yaml: `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
push_interval: 0s
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost:5432/postgres
checks:
  activity: {}
`,
			errMsg: "push_interval",
		},
		{
			name: "negative_push_interval",
			yaml: `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
push_interval: -5s
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost:5432/postgres
checks:
  activity: {}
`,
			errMsg: "push_interval",
		},
		{
			// The server counts a target as down after 90 s without a push, so
			// a longer interval would flag every healthy target between pushes.
			name: "push_interval_past_staleness",
			yaml: `
server:
  url: http://localhost:8080
  token: test-token
identity_path: /var/lib/pglens/identity.json
push_interval: 90s
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost:5432/postgres
checks:
  activity: {}
`,
			errMsg: "push_interval: must be less than 1m30s",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpfile := writeConfigFile(t, tt.yaml)
			defer func() { _ = os.Remove(tmpfile) }()

			_, err := LoadConfig(tmpfile)
			require.Error(t, err, "expected validation error for %s", tt.name)
			require.Contains(t, err.Error(), tt.errMsg, "error should mention %s", tt.errMsg)
		})
	}
}

// Helper function to write config to temp file
func writeConfigFile(t *testing.T, yaml string) string {
	tmpfile, err := os.CreateTemp(t.TempDir(), "config-*.yaml")
	require.NoError(t, err)
	defer func() { _ = tmpfile.Close() }()

	_, err = tmpfile.WriteString(yaml)
	require.NoError(t, err)

	return tmpfile.Name()
}

// TestConfig_ServerURLLosesTrailingSlash: the push path is appended to
// server.url, so a trailing slash from the file or from PGLENS_SERVER_URL is
// removed before anything builds a request from it.
func TestConfig_ServerURLLosesTrailingSlash(t *testing.T) {
	yaml := `
server:
  url: http://localhost:8080/
  token: file-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity: {}
`
	tmpfile := writeConfigFile(t, yaml)
	defer func() { _ = os.Remove(tmpfile) }()

	cfg, err := LoadConfig(tmpfile)
	require.NoError(t, err)
	require.Equal(t, "http://localhost:8080", cfg.Server.URL)

	t.Setenv("PGLENS_SERVER_URL", "http://override:9999//")
	cfg, err = LoadConfig(tmpfile)
	require.NoError(t, err)
	require.Equal(t, "http://override:9999", cfg.Server.URL)
}

// TestConfig_PlainHTTPServerURLIsLogged: the bearer token goes unencrypted over
// plain http to any host but this machine, so the config load says so. Loopback
// and https stay quiet, and an environment override is checked like the file.
func TestConfig_PlainHTTPServerURLIsLogged(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		env     string
		wantLog bool
	}{
		{name: "remote_hostname_http", url: "http://pglens.example.com:8080", wantLog: true},
		{name: "compose_service_http", url: "http://pglens-server:8080", wantLog: true},
		{name: "private_address_http", url: "http://10.0.0.5:8080", wantLog: true},
		{name: "localhost_http", url: "http://localhost:8080", wantLog: false},
		{name: "loopback_ipv4_http", url: "http://127.0.0.1:8080", wantLog: false},
		{name: "loopback_ipv6_http", url: "http://[::1]:8080", wantLog: false},
		{name: "remote_https", url: "https://pglens.example.com", wantLog: false},
		{name: "env_override_remote_http", url: "http://localhost:8080", env: "http://pglens.example.com:8080", wantLog: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yaml := fmt.Sprintf(`
server:
  url: %s
  token: file-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity: {}
`, tt.url)
			t.Setenv("PGLENS_SERVER_URL", tt.env)

			var logged bytes.Buffer
			prev := log.Writer()
			log.SetOutput(&logged)
			t.Cleanup(func() { log.SetOutput(prev) })

			_, err := LoadConfig(writeConfigFile(t, yaml))
			require.NoError(t, err)
			require.Equal(t, tt.wantLog, strings.Contains(logged.String(), "plain http"), "log: %q", logged.String())
		})
	}
}

// TestConfig_PlainHTTPWarningNamesOnlyTheHost: the warning names the server
// host without its port, and a load writes it once.
func TestConfig_PlainHTTPWarningNamesOnlyTheHost(t *testing.T) {
	yaml := `
server:
  url: http://pglens.example.com:8080
  token: file-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity: {}
`
	t.Setenv("PGLENS_SERVER_URL", "")

	var logged bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(prev) })

	_, err := LoadConfig(writeConfigFile(t, yaml))
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(logged.String(), "plain http"), "log: %q", logged.String())
	require.Contains(t, logged.String(), "host pglens.example.com is reached")
	require.NotContains(t, logged.String(), "8080")
}

// TestConfig_TopNIsBounded: top_n sizes the cardinality cap, so a value outside
// 0 to maxTopN is refused at load and the bound itself is accepted.
func TestConfig_TopNIsBounded(t *testing.T) {
	tests := []struct {
		name    string
		topN    int
		wantErr bool
	}{
		{name: "default", topN: 0},
		{name: "shipped_value", topN: 50},
		{name: "bound", topN: maxTopN},
		{name: "above_bound", topN: maxTopN + 1, wantErr: true},
		{name: "negative", topN: -1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yaml := fmt.Sprintf(`
server:
  url: https://pglens.example.com
  token: file-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  table_stats: { top_n: %d }
`, tt.topN)

			_, err := LoadConfig(writeConfigFile(t, yaml))
			if tt.wantErr {
				require.ErrorContains(t, err, "table_stats.top_n must be between 0 and 1000")
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestMaxPushIntervalIsTheServerStaleness keeps the agent's limit on
// push_interval equal to the server's staleness threshold.
func TestMaxPushIntervalIsTheServerStaleness(t *testing.T) {
	require.Equal(t, store.InstanceStaleAfter, maxPushInterval)
}

// ASH-D-006: an unknown dimension is a configuration error with the exact
// message; dimensions under another check are refused.
func TestASHD006_UnknownDimensionFails(t *testing.T) {
	base := `server: {url: http://localhost:8080, token: test}
identity_path: /tmp/id
buffer: {path: /tmp/buf}
targets: [{name: pg, dsn: postgres://localhost/app}]
checks: `
	path := writeConfigFile(t, base+`{ash: {dimensions: [foo]}}`)
	_, err := LoadConfig(path)
	require.ErrorContains(t, err, `checks.ash.dimensions: unknown dimension "foo"`)

	path = writeConfigFile(t, base+`{activity: {dimensions: [usename]}}`)
	_, err = LoadConfig(path)
	require.ErrorContains(t, err, "only checks.ash takes dimensions")

	cfg := loadChecksYAML(t, `{ash: {dimensions: [usename, client_addr]}}`)
	u, c, a := cfg.Checks["ash"].ASHDimensions()
	require.Equal(t, []bool{true, true, false}, []bool{u, c, a})
	u, c, a = CheckConfig{}.ASHDimensions()
	require.Equal(t, []bool{true, true, true}, []bool{u, c, a})

	sv, ep := cfg.Checks["ash"].ASHTagDimensions()
	require.Equal(t, []bool{false, false}, []bool{sv, ep})
	cfg = loadChecksYAML(t, `{ash: {dimensions: [endpoint]}}`)
	sv, ep = cfg.Checks["ash"].ASHTagDimensions()
	require.Equal(t, []bool{false, true}, []bool{sv, ep})
	sv, ep = CheckConfig{}.ASHTagDimensions()
	require.Equal(t, []bool{true, true}, []bool{sv, ep})
}

func TestPROC006_HostProcessesConfig(t *testing.T) {
	load := func(host string) (*Config, error) {
		path := writeConfigFile(t, `server: {url: http://localhost:8080, token: test}
identity_path: /tmp/id
buffer: {path: /tmp/buf}
targets: [{name: pg, dsn: postgres://localhost/app}]
`+host)
		defer func() { _ = os.Remove(path) }()
		return LoadConfig(path)
	}
	cfg, err := load("")
	require.NoError(t, err)
	require.True(t, cfg.HostProcessesEnabled())
	require.Equal(t, 20, cfg.HostProcessesTopN())

	cfg, err = load("host: {processes: {enabled: false, top_n: 100}}")
	require.NoError(t, err)
	require.False(t, cfg.HostProcessesEnabled())
	require.Equal(t, 100, cfg.HostProcessesTopN())

	cfg, err = load("host: {enabled: false}")
	require.NoError(t, err)
	require.False(t, cfg.HostProcessesEnabled(), "host metrics off turns processes off")

	for _, n := range []string{"0", "101", "-1"} {
		_, err := load("host: {processes: {top_n: " + n + "}}")
		require.ErrorContains(t, err, "host.processes.top_n", n)
	}
}

// TestConfig_IgnoredCheckKeysAreReported: a check name nothing has and a key
// its check does not read change nothing, so loading says so and goes on. The
// shipped example must have none.
func TestConfig_IgnoredCheckKeysAreReported(t *testing.T) {
	t.Setenv("PGLENS_SERVER_URL", "")
	yaml := `
server:
  url: http://localhost:8080
  token: file-token
identity_path: /var/lib/pglens/identity.json
buffer:
  path: /var/lib/pglens/buffer
targets:
  - name: pg-app
    dsn: postgres://pglens@localhost/postgres
checks:
  activity: { interval: 10s, by_application: false, top_n: 5 }
  ash: { enabled: false }
  index_stats: { top_n: 20 }
  io: { by_application: true, session_query_text: true }
  locks: { session_query_text: true }
  logs: { enabled: false, interval: 30s }
  table_stat: { interval: 5m }
  wal: { enabled: false }
  watch: { enabled: true, interval: 5s }
`
	var logged bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(prev) })

	cfg, err := LoadConfig(writeConfigFile(t, yaml))
	require.NoError(t, err)
	warnings := cfg.checkWarnings()
	require.Len(t, warnings, 6)
	for i, prefix := range []string{
		"checks.activity.top_n is ignored", "checks.io.by_application is ignored", "checks.io.session_query_text is ignored",
		"checks.table_stat: no check has this name", "checks.wal.enabled is ignored", "checks.watch.interval is ignored",
	} {
		require.True(t, strings.HasPrefix(warnings[i], prefix), "%q", warnings[i])
		require.Contains(t, logged.String(), warnings[i])
	}

	t.Setenv("PGLENS_BOOTSTRAP_TOKEN", "x")
	example, err := LoadConfig("../../deploy/agent.example.yaml")
	require.NoError(t, err)
	require.Empty(t, example.checkWarnings())
	usename, clientAddr, application := example.Checks["ash"].ASHDimensions()
	service, endpoint := example.Checks["ash"].ASHTagDimensions()
	require.True(t, usename && clientAddr && application && service && endpoint)
}
