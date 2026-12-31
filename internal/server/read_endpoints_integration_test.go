//go:build integration

package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/manprint/pglens/internal/pgtype"
	"github.com/manprint/pglens/internal/store"
)

// INT-API-016: the databases of an instance come with the reason a skipped one
// is not monitored, and their count.
func TestINTAPI016_DatabasesOfAnInstance(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)
	instanceID, _ := seedCommandInstance(t, pool)
	_, err := pool.Exec(context.Background(), `INSERT INTO databases (instance_id, datname, monitored, skip_reason)
		VALUES ($1,'shop',true,NULL), ($1,'archive',false,'excluded')`, instanceID)
	require.NoError(t, err)
	r := chi.NewRouter()
	NewAPI(pool).RegisterRoutes(r)

	rec := doJSON(t, r, http.MethodGet, "/api/v1/instances/"+instanceID.String()+"/databases", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.JSONEq(t, `{"instance_id":"`+instanceID.String()+`","not_monitored_count":1,"databases":[
		{"datname":"archive","monitored":false,"skip_reason":"excluded"},
		{"datname":"shop","monitored":true}]}`, rec.Body.String())
	require.Equal(t, http.StatusBadRequest, doJSON(t, r, http.MethodGet, "/api/v1/instances/nope/databases", "").Code)
}

// INT-API-017: one finding is read by its id; an unknown id is a 404.
func TestINTAPI017_OneFinding(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)
	id := "int-api-017"
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM findings WHERE finding_id=$1`, id) })
	_, err := pool.Exec(context.Background(), `INSERT INTO findings (finding_id, rule_id, severity, state, scope, title, detail, first_seen, last_seen)
		VALUES ($1,'integration.rule','warning','open','instance','one finding','detail',now(),now())`, id)
	require.NoError(t, err)
	r := chi.NewRouter()
	NewAPI(pool).RegisterRoutes(r)

	rec := doJSON(t, r, http.MethodGet, "/api/v1/findings/"+id, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"title":"one finding"`)
	require.Equal(t, http.StatusNotFound, doJSON(t, r, http.MethodGet, "/api/v1/findings/unknown", "").Code)
}

// INT-API-018: the sync state of each standby comes from its primary's newest
// pg_stat_replication row, matched by target name, and an old row is ignored.
func TestINTAPI018_SyncStatePerStandby(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)
	ctx := context.Background()
	cid := store.ToDB(pgtype.ClusterID(118))
	primary, near, far, gone := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	insert := func(name, state string, ago time.Duration) {
		_, err := pool.Exec(ctx, `INSERT INTO metrics_replication (ts, cluster_id, instance_id, slot_name, source, sync_state)
			VALUES (now() - $1::interval, $2, $3, $4, 'standby', $5)`, ago, cid, primary, name, state)
		require.NoError(t, err)
	}
	insert("near", "potential", 30*time.Second)
	insert("near", "sync", time.Second)
	insert("far@10.0.0.3:5432", "async", time.Second)
	insert("gone", "sync", 5*time.Minute)

	resolver := &standbyResolver{byTargetName: map[string]uuid.UUID{"near": near, "far": far, "gone": gone}}
	got, err := loadSyncStates(ctx, asDBPool(pool), []int64{cid}, map[int64]*standbyResolver{cid: resolver})
	require.NoError(t, err)
	require.True(t, got[cid].seen)
	require.Equal(t, 1, got[cid].synchronous)
	require.Equal(t, map[uuid.UUID]string{near: "sync", far: "async"}, got[cid].states)
}
