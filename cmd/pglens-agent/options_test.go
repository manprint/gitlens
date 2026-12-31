package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/manprint/pglens/internal/agent"
)

// The target's databases section replaces the defaults it names and keeps the
// rest: the connection bounds, and the templates left out by default.
func TestConnOptionsFromConfig(t *testing.T) {
	opts, err := connOptionsFromConfig(agent.TargetConfig{Name: "t", ClusterName: "orders"})
	require.NoError(t, err)
	def := agent.DefaultConnOptions()
	require.Equal(t, def.MaxDatabases, opts.MaxDatabases)
	require.Equal(t, def.MaxConnsPerInstance, opts.MaxConnsPerInstance)
	require.Equal(t, "orders", opts.ClusterName)
	require.Empty(t, opts.Include)
	require.True(t, opts.Exclude[0].MatchString("template1"))

	tc := agent.TargetConfig{Name: "t"}
	tc.Databases.Max = 3
	tc.Databases.Include = []string{"^app"}
	tc.Databases.Exclude = []string{"_old$"}
	opts, err = connOptionsFromConfig(tc)
	require.NoError(t, err)
	require.Equal(t, 3, opts.MaxDatabases)
	require.Len(t, opts.Include, 1)
	require.True(t, opts.Include[0].MatchString("app_main"))
	require.Len(t, opts.Exclude, 1, "a target's own exclude list replaces the default")
	require.True(t, opts.Exclude[0].MatchString("app_old"))

	tc.Databases.Exclude = []string{"("}
	_, err = connOptionsFromConfig(tc)
	require.ErrorContains(t, err, "databases.exclude")
}

// The buffer directory is created when it is missing, and one that cannot be
// created is an error the agent stops on, not a buffer that drops everything.
func TestOpenAgentBuffer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state", "buffer")
	cfg := &agent.Config{}
	cfg.Buffer.Path = dir
	buf, err := openAgentBuffer(cfg)
	require.NoError(t, err)
	require.NoError(t, buf.Append([]byte("envelope")))
	require.NoError(t, buf.Close())
	segments, err := filepath.Glob(filepath.Join(dir, "*.seg"))
	require.NoError(t, err)
	require.Len(t, segments, 1)

	file := filepath.Join(t.TempDir(), "taken")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	cfg.Buffer.Path = filepath.Join(file, "buffer")
	_, err = openAgentBuffer(cfg)
	require.Error(t, err)
}

// checks.logs.path names the mounted log directory; without it the agent reads
// the one PostgreSQL reports.
func TestLogDir(t *testing.T) {
	l := &logLoop{cur: agent.LogSettings{DataDirectory: "/data", LogDirectory: "log"}}
	require.Equal(t, "/data/log", l.logDir())
	l.cfg.Path = "/mnt/pglog"
	require.Equal(t, "/mnt/pglog", l.logDir())
}
