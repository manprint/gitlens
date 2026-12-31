//go:build integration

package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/manprint/pglens/test/pgtest"
)

// INT-CHECK-001: `pglens-agent check` reports a read-only monitoring role as
// fit (status 0), a superuser as one that could write (status 1), and a server
// it cannot reach as an error, not as a report.
func TestINTCHECK001_ReportAndStatus(t *testing.T) {
	pgtest.ForEach(t, func(t *testing.T, pg *pgtest.PG) {
		identity := filepath.Join(t.TempDir(), "identity.json")

		var out bytes.Buffer
		code, err := runCheck(&out, pg.DSN("postgres", pgtest.RoleT1), identity)
		require.NoError(t, err)
		report := out.String()
		require.Contains(t, report, " — supported\n")
		require.Contains(t, report, "role             : primary")
		require.Contains(t, report, " — read-only")
		require.Regexp(t, `extensions +: .*pg_stat_statements`, report)
		require.Regexp(t, `(?m)^  table_stats +enabled$`, report)
		require.Equal(t, 0, code, report)

		out.Reset()
		code, err = runCheck(&out, pg.DSN("postgres", pgtest.RoleSuperuser), identity)
		require.NoError(t, err)
		require.Contains(t, out.String(), "COULD WRITE")
		require.Equal(t, 1, code, out.String())
	})
}

func TestINTCHECK002_UnreachableServer(t *testing.T) {
	var out bytes.Buffer
	_, err := runCheck(&out, "postgres://pglens@127.0.0.1:1/postgres?connect_timeout=2", "identity.json")
	require.ErrorContains(t, err, "connect to database")
	require.Empty(t, out.String())
	_, err = runCheck(&out, "postgres://%zz", "identity.json")
	require.ErrorContains(t, err, "parse DSN")
}
