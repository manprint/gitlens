//go:build integration

package check

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/manprint/pglens/test/pgtest"
	"github.com/stretchr/testify/require"
)

// findingChecks are the "How to verify" scripts of the console, one per advisor
// rule, as web/src/lib/findingLibs.test.ts writes them.
const findingChecks = "../../web/src/lib/testdata/finding-checks.json"

// findingCheckSince names the scripts that read a view a later major added;
// each says so in its comment.
var findingCheckSince = map[string]int{
	"subscription.disabled":      15,
	"subscription.errors":        15,
	"subscription.not_receiving": 15,
	"logical_slot.spill_high":    14,
}

// INT-FCHK-001: every script the console gives to verify a finding runs, start
// to end, on every supported major, and leaves nothing behind.
func TestINTFCHK001_FindingCheckScriptsRun(t *testing.T) {
	raw, err := os.ReadFile(findingChecks)
	require.NoError(t, err)
	var scripts map[string]string
	require.NoError(t, json.Unmarshal(raw, &scripts))
	require.NotEmpty(t, scripts)

	pgtest.ForEach(t, func(t *testing.T, pg *pgtest.PG) {
		pg.Lock(t)
		ctx := context.Background()
		admin := pg.Pool(t, "app", pgtest.RoleSuperuser)
		const drop = "DROP FUNCTION IF EXISTS public.f1(); DROP TABLE IF EXISTS public.t1 CASCADE"
		_, err := admin.Exec(ctx, drop+`;
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;
CREATE TABLE public.t1 (id bigserial PRIMARY KEY, v int);
CREATE INDEX t1_v_idx ON public.t1 (v);
CREATE FUNCTION public.f1() RETURNS int LANGUAGE sql AS 'SELECT 1'`)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = admin.Exec(context.Background(), drop) })

		conn, err := admin.Acquire(ctx)
		require.NoError(t, err)
		defer conn.Release()
		for rule, script := range scripts {
			t.Run(rule, func(t *testing.T) {
				if since := findingCheckSince[rule]; pg.Major < since {
					t.Skipf("reads a view of PostgreSQL %d", since)
				}
				if strings.HasPrefix(rule, "postgis.srid") {
					t.Skip("reads geometry_columns, which only PostGIS has")
				}
				_, err := conn.Conn().PgConn().Exec(ctx, script).ReadAll()
				if err != nil {
					_, _ = conn.Exec(ctx, "ROLLBACK")
				}
				require.NoError(t, err)
			})
		}
	})
}
