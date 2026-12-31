//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/manprint/pglens/internal/pgtype"
	"github.com/manprint/pglens/internal/store"
	"github.com/stretchr/testify/require"
)

// INT-API-010: After ingesting a primary-standby pair, /clusters reports one
// primary, one standby and one edge.
func TestAPI_Topology_INT_API_010_PrimaryStandbyCluster(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)

	cid := pgtype.ClusterID(111)
	cidDB := store.ToDB(cid)

	// Insert cluster
	_, err := pool.Exec(context.Background(),
		`INSERT INTO clusters (tenant_id, cluster_id, id_source) VALUES ('default',$1,'manual')`,
		cidDB)
	require.NoError(t, err)

	// Insert primary instance
	primaryID := uuid.New()
	agent1 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent1)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'primary.local',5432,170000,'primary','T0', now())`,
		primaryID, cidDB, agent1)
	require.NoError(t, err)

	// Insert standby instance
	standbyID := uuid.New()
	agent2 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent2)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'standby.local',5432,170000,'standby','T0', now())`,
		standbyID, cidDB, agent2)
	require.NoError(t, err)

	// Insert one replication edge
	_, err = pool.Exec(context.Background(),
		`INSERT INTO topology_edges (tenant_id, cluster_id, from_instance, to_instance, edge_type, sync_state, confidence)
		 VALUES ('default',$1,$2,$3,'streaming','async','high')`,
		cidDB, standbyID, primaryID)
	require.NoError(t, err)

	// Query /api/v1/clusters
	api := NewAPI(pool)
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp []clusterResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp, 1)

	c := resp[0]
	require.Equal(t, cid.String(), c.ClusterID)
	require.NotNil(t, c.Primary)
	require.Equal(t, primaryID.String(), *c.Primary)
	require.Equal(t, 2, c.InstanceCount)
	require.Equal(t, 1, c.StandbyCount)
	require.Len(t, c.Topology, 1)
	require.Equal(t, standbyID.String(), c.Topology[0].From)
	require.Equal(t, primaryID.String(), c.Topology[0].To)
	require.Equal(t, "streaming", c.Topology[0].Type)
	require.NotNil(t, c.Topology[0].SyncState)
	require.Equal(t, "async", *c.Topology[0].SyncState)
	require.Equal(t, "high", c.Topology[0].Confidence)
}

// INT-API-011: After a promote, `primary` points at the new instance and
// `/clusters/{id}/topology` lists the `failover_detected` event.
func TestAPI_Topology_INT_API_011_PromoteUpdatesTopology(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)

	cid := pgtype.ClusterID(222)
	cidDB := store.ToDB(cid)

	// Insert cluster
	_, err := pool.Exec(context.Background(),
		`INSERT INTO clusters (tenant_id, cluster_id, id_source) VALUES ('default',$1,'manual')`,
		cidDB)
	require.NoError(t, err)

	// Insert old primary
	oldPrimaryID := uuid.New()
	agent1 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent1)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'old-primary.local',5432,170000,'standby','T0', now())`,
		oldPrimaryID, cidDB, agent1)
	require.NoError(t, err)

	// Insert new primary (formerly standby)
	newPrimaryID := uuid.New()
	agent2 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent2)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'new-primary.local',5432,170000,'primary','T0', now())`,
		newPrimaryID, cidDB, agent2)
	require.NoError(t, err)

	// Insert failover_detected event
	payload := json.RawMessage(`{"old_primary":"` + oldPrimaryID.String() + `","new_primary":"` + newPrimaryID.String() + `"}`)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO events (tenant_id, cluster_id, type, instance_id, payload, ts) VALUES ('default',$1,'failover_detected',$2,$3, now())`,
		cidDB, newPrimaryID, payload)
	require.NoError(t, err)

	// Query /api/v1/clusters/{id}/topology
	topo := NewTopologyAPI(pool)
	r := chi.NewRouter()
	topo.RegisterRoutes(r)
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/clusters/%s/topology", cid.String()), http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp topologyResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, cid.String(), resp.ClusterID)
	require.Len(t, resp.Events, 1)
	require.Equal(t, "failover_detected", resp.Events[0].Type)
	require.NotNil(t, resp.Events[0].ClusterID)
	require.Equal(t, cid.String(), *resp.Events[0].ClusterID)
}

// INT-API-012: A lagging replica flips `health` to `degraded`.
func TestAPI_Topology_INT_API_012_LagDegradedHealth(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)

	cid := pgtype.ClusterID(333)
	cidDB := store.ToDB(cid)

	// Insert cluster
	_, err := pool.Exec(context.Background(),
		`INSERT INTO clusters (tenant_id, cluster_id, id_source) VALUES ('default',$1,'manual')`,
		cidDB)
	require.NoError(t, err)

	// Insert primary
	primaryID := uuid.New()
	agent1 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent1)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'primary.local',5432,170000,'primary','T0', now())`,
		primaryID, cidDB, agent1)
	require.NoError(t, err)

	// Insert standby
	standbyID := uuid.New()
	agent2 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent2)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'standby.local',5432,170000,'standby','T0', now())`,
		standbyID, cidDB, agent2)
	require.NoError(t, err)

	// Insert replication metric with lag
	_, err = pool.Exec(context.Background(),
		`INSERT INTO metrics_replication (tenant_id, cluster_id, instance_id, upstream_id, edge_type, replay_lag_sec, ts)
		 VALUES ('default',$1,$2,$3,'streaming', 150.5, now())`,
		cidDB, standbyID, primaryID)
	require.NoError(t, err)

	// Query /api/v1/clusters
	api := NewAPI(pool)
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp []clusterResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp, 1)

	c := resp[0]
	// Should be degraded because lag > 0
	require.Equal(t, "degraded", c.Health)
	require.NotNil(t, c.MaxReplayLagSeconds)
	require.Greater(t, *c.MaxReplayLagSeconds, 0.0)
}

// INT-API-013: A low-confidence edge (the standby is not streaming from its
// last-known upstream) is returned with confidence: "low" and a note.
func TestAPI_Topology_INT_API_013_LowConfidenceEdgeWithNote(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)

	cid := pgtype.ClusterID(444)
	cidDB := store.ToDB(cid)

	// Insert cluster
	_, err := pool.Exec(context.Background(),
		`INSERT INTO clusters (tenant_id, cluster_id, id_source) VALUES ('default',$1,'manual')`,
		cidDB)
	require.NoError(t, err)

	// Insert standby instance
	standbyID := uuid.New()
	agent1 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent1)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'standby.local',5432,170000,'standby','T0', now())`,
		standbyID, cidDB, agent1)
	require.NoError(t, err)

	// Insert edge with low confidence (receiver not streaming)
	unknownUpstream := uuid.New()
	_, err = pool.Exec(context.Background(),
		`INSERT INTO topology_edges (tenant_id, cluster_id, from_instance, to_instance, edge_type, confidence)
		 VALUES ('default',$1,$2,$3,'streaming','low')`,
		cidDB, standbyID, unknownUpstream)
	require.NoError(t, err)

	// Query /api/v1/clusters
	api := NewAPI(pool)
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp []clusterResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp, 1)

	c := resp[0]
	require.Len(t, c.Topology, 1)
	edge := c.Topology[0]
	require.Equal(t, "low", edge.Confidence)
	require.NotNil(t, edge.Note)
	require.Contains(t, *edge.Note, "not streaming")
}

// TestAPI_Topology_ReplicationSeries_WithMetrics tests the replication
// endpoint returns lag series with null gaps.
func TestAPI_Topology_ReplicationSeries_WithMetrics(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)

	cid := pgtype.ClusterID(555)
	cidDB := store.ToDB(cid)

	// Insert cluster
	_, err := pool.Exec(context.Background(),
		`INSERT INTO clusters (tenant_id, cluster_id, id_source) VALUES ('default',$1,'manual')`,
		cidDB)
	require.NoError(t, err)

	// Insert standby instance
	standbyID := uuid.New()
	agent1 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent1)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'standby.local',5432,170000,'standby','T0', now())`,
		standbyID, cidDB, agent1)
	require.NoError(t, err)

	// Insert primary instance
	primaryID := uuid.New()
	agent2 := uuid.New()
	_, err = pool.Exec(context.Background(), `INSERT INTO agents (agent_id) VALUES ($1)`, agent2)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
		 VALUES ($1,'default',$2,$3,'primary.local',5432,170000,'primary','T0', now())`,
		primaryID, cidDB, agent2)
	require.NoError(t, err)

	// Insert replication metrics
	now := time.Now().UTC()
	_, err = pool.Exec(context.Background(),
		`INSERT INTO metrics_replication (tenant_id, cluster_id, instance_id, upstream_id, edge_type, sync_state, ts, replay_lag_sec)
		 VALUES ('default',$1,$2,$3,'streaming','async',$4, 50.0)`,
		cidDB, standbyID, primaryID, now)
	require.NoError(t, err)

	// Query /api/v1/clusters/{id}/replication
	from := now.Add(-1 * time.Hour)
	to := now.Add(1 * time.Hour)
	topo := NewTopologyAPI(pool)
	r := chi.NewRouter()
	topo.RegisterRoutes(r)
	req := httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/v1/clusters/%s/replication?from=%s&to=%s",
			cid.String(),
			from.Format(time.RFC3339),
			to.Format(time.RFC3339)),
		http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp replicationResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, cid.String(), resp.ClusterID)
	// One row in metrics_replication expands into one edge per lag metric
	// (write/flush/replay) so a consumer can chart each independently and see
	// "null gaps" for the metrics that weren't reported — only replay_lag_sec
	// was inserted here, so write/flush and the byte lag come back with a nil
	// series value.
	require.Len(t, resp.Edges, 4)

	byMetric := make(map[string]replicationSeriesResp, len(resp.Edges))
	for _, e := range resp.Edges {
		require.Equal(t, standbyID.String(), e.From)
		require.Equal(t, primaryID.String(), e.To)
		require.NotNil(t, e.SyncState)
		require.Equal(t, "async", *e.SyncState)
		require.Len(t, e.Series, 1)
		byMetric[e.Metric] = e
	}

	replay, ok := byMetric["replay_lag_sec"]
	require.True(t, ok, "expected a replay_lag_sec edge")
	require.NotNil(t, replay.Series[0].Value)
	require.Equal(t, 50.0, *replay.Series[0].Value)

	for _, metric := range []string{"write_lag_sec", "flush_lag_sec"} {
		e, ok := byMetric[metric]
		require.True(t, ok, "expected a %s edge", metric)
		require.Nil(t, e.Series[0].Value, "%s was never inserted, so its series value must be a null gap, not 0", metric)
	}
}

// INT-API-014: A cluster with more failovers than the topology answer carries
// returns only the newest ones, so a long-lived cluster does not load its whole
// retained history on every render.
func TestAPI_Topology_INT_API_014_FailoverEventsAreCapped(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)

	cid := pgtype.ClusterID(333)
	cidDB := store.ToDB(cid)
	total := topologyFailoverLimit + 5
	// Failover n is n minutes old, so the newest is one minute old.
	_, err := pool.Exec(context.Background(),
		`INSERT INTO events (tenant_id, cluster_id, type, payload, ts)
		 SELECT 'default', $1, 'failover_detected', '{}'::jsonb, now() - make_interval(mins => g)
		 FROM generate_series(1, $2) AS g`,
		cidDB, total)
	require.NoError(t, err)

	topo := NewTopologyAPI(pool)
	r := chi.NewRouter()
	topo.RegisterRoutes(r)
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/clusters/%s/topology", cid.String()), http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp topologyResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Events, topologyFailoverLimit)
	oldest := resp.Events[len(resp.Events)-1].TS
	require.True(t, oldest.After(time.Now().Add(-time.Duration(topologyFailoverLimit+1)*time.Minute)),
		"the kept events must be the newest, but the oldest kept is %s", oldest)
}

// A long range comes back in buckets, each with its highest lag: a month of
// readings every 15 seconds was one point each.
func TestIntegration_ReplicationLongRangeIsBucketed(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)
	ctx := context.Background()
	cidDB := int64(7002)
	ids := []uuid.UUID{uuid.New(), uuid.New()}
	_, err := pool.Exec(ctx, `INSERT INTO clusters (tenant_id, cluster_id, id_source) VALUES ('default',$1,'system_identifier')`, cidDB)
	require.NoError(t, err)
	for i, role := range []string{"primary", "standby"} {
		agent := uuid.New()
		_, err = pool.Exec(ctx, `INSERT INTO agents (agent_id) VALUES ($1)`, agent)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `INSERT INTO instances (instance_id, tenant_id, cluster_id, agent_id, addr, port, pg_version, role, perm_tier, last_seen)
			VALUES ($1,'default',$2,$3,$4,5432,180000,$4,'T0', now())`, ids[i], cidDB, agent, role)
		require.NoError(t, err)
	}
	to := time.Now().UTC().Truncate(time.Hour)
	from := to.Add(-10 * 24 * time.Hour)
	_, err = pool.Exec(ctx, `INSERT INTO metrics_replication (tenant_id, cluster_id, instance_id, upstream_id, edge_type, sync_state, source, ts, replay_lag_sec)
		SELECT 'default', $1, $2, $3, 'streaming', CASE WHEN g > $5::timestamptz - interval '1 hour' THEN 'sync' ELSE 'async' END, 'receiver', g,
		       CASE WHEN g = $4::timestamptz + interval '3 days' THEN 99 ELSE 1 END
		  FROM generate_series($4::timestamptz, $5::timestamptz - interval '1 minute', interval '1 minute') g`, cidDB, ids[1], ids[0], from, to)
	require.NoError(t, err)

	r := chi.NewRouter()
	NewTopologyAPI(pool).RegisterRoutes(r)
	get := func(from time.Time) map[string]replicationSeriesResp {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/clusters/7002/replication?from=%s&to=%s", from.Format(time.RFC3339), to.Format(time.RFC3339)), http.NoBody))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp replicationResp
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		out := map[string]replicationSeriesResp{}
		for _, e := range resp.Edges {
			out[e.Metric] = e
		}
		return out
	}
	replay := get(from)["replay_lag_sec"]
	require.LessOrEqual(t, len(replay.Series), replicationMaxPoints+3)
	require.Equal(t, to.Add(-time.Minute), replay.Series[len(replay.Series)-1].TS.UTC(),
		"the newest reading keeps its own time: the console takes the lag now from it")
	require.Greater(t, len(replay.Series), 900)
	require.Equal(t, "sync", *replay.SyncState)
	highest, last := 0.0, from.Add(-time.Second)
	for _, p := range replay.Series {
		highest = max(highest, *p.Value)
		require.True(t, p.TS.After(last), "in time order, none before the range")
		last = p.TS
	}
	require.Equal(t, 99.0, highest, "a one-minute peak is kept")
	require.Len(t, get(to.Add(-2 * time.Hour))["replay_lag_sec"].Series, 120, "a short range keeps every reading")
}

// INT-API-015: the slots endpoint returns the newest reading of each slot. An
// inactive one keeps the time it was last active; one not reported for five
// minutes is gone.
func TestAPI_Slots_INT_API_015_NewestReadingAndLastActive(t *testing.T) {
	pool := getSharedPool(t)
	truncateAll(t, pool)
	ctx := context.Background()
	cid := store.ToDB(pgtype.ClusterID(112))
	instance := uuid.New()
	insert := func(ago time.Duration, slot, source string, active any, retained int64) time.Time {
		var ts time.Time
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO metrics_replication (ts, cluster_id, instance_id, slot_name, slot_type, source, slot_active, slot_wal_status, slot_retained_bytes)
			VALUES (now() - $1::interval, $2, $3, $4, 'physical', $5, $6, 'extended', $7) RETURNING ts`, ago, cid, instance, slot, source, active, retained).Scan(&ts))
		return ts
	}
	lastActive := insert(2*time.Hour, "idle_slot", "slot", true, 10)
	insert(time.Hour, "idle_slot", "slot", false, 20)
	insert(time.Minute, "idle_slot", "slot", false, 30)
	newest := insert(time.Minute, "busy_slot", "slot", true, 5)
	insert(10*time.Minute, "dropped_slot", "slot", false, 99)
	// A standby's lag row names the slot it uses; it is not a slot reading.
	insert(30*time.Second, "busy_slot", "standby", nil, 7)

	router := chi.NewRouter()
	NewTopologyAPI(pool).RegisterRoutes(router)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/clusters/112/slots", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got slotsResp
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.Slots, 2)
	busy, idle := got.Slots[0], got.Slots[1]
	require.Equal(t, "busy_slot", busy.SlotName)
	require.True(t, *busy.Active)
	require.EqualValues(t, 5, *busy.RetainedBytes)
	require.WithinDuration(t, newest, *busy.LastActiveAt, time.Millisecond)
	require.Equal(t, "idle_slot", idle.SlotName)
	require.False(t, *idle.Active)
	require.EqualValues(t, 30, *idle.RetainedBytes, "the newest reading")
	require.WithinDuration(t, lastActive, *idle.LastActiveAt, time.Millisecond)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/clusters/not-a-number/slots", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
