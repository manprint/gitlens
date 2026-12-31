package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/manprint/pglens/internal/alert"
	"github.com/manprint/pglens/internal/pgtype"
	"github.com/manprint/pglens/internal/store"
)

func serveAlert(t *testing.T, api *AlertAPI, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	alertRouter(api).ServeHTTP(w, req)
	return w
}

type alertAPITestStore struct {
	alerts  []alert.Alert
	rules   []alert.Rule
	filters []alert.Filter
	filter  alert.Filter // the filter of the last listing
}

func (s *alertAPITestStore) Rules(context.Context) ([]alert.Rule, error) { return s.rules, nil }
func (s *alertAPITestStore) Silences(context.Context, time.Time) ([]alert.Silence, error) {
	return nil, nil
}
func (s *alertAPITestStore) Upsert(context.Context, alert.Alert) error { return nil }
func (s *alertAPITestStore) ClaimNotification(context.Context, string, string, string, alert.Alert) (bool, error) {
	return true, nil
}
func (s *alertAPITestStore) MarkNotification(context.Context, string, string, string, bool, int, error) error {
	return nil
}
func (s *alertAPITestStore) Active(_ context.Context, f alert.Filter) ([]alert.Alert, error) {
	s.filters = append(s.filters, f)
	s.filter = f
	// Like the store, it returns no more rows than the query limit.
	if f.Limit > 0 && len(s.alerts) > f.Limit {
		return s.alerts[:f.Limit], nil
	}
	return s.alerts, nil
}

func alertRouter(api *AlertAPI) http.Handler { r := chi.NewRouter(); api.RegisterRoutes(r); return r }

func TestAlerts_DefaultFilterIsPendingAndFiring(t *testing.T) {
	st := &alertAPITestStore{alerts: []alert.Alert{{Key: "a", State: alert.StatePending}, {Key: "b", State: alert.StateFiring}}}
	r := httptest.NewRecorder()
	alertRouter(newAlertAPIForTest(nil, st)).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/alerts", nil))
	require.Equal(t, 200, r.Code)
	var got []alertJSON
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &got))
	require.Len(t, got, 2)
	// The default must send no state filter: a pending filter asked the store for
	// pending rows only, and the engine never persists those, so it returned [].
	require.Equal(t, []alert.Filter{{Limit: 501}}, st.filters)
}

// TestAlerts_InstanceIDMustBeAUUID: a malformed instance_id is the client's
// error. It is refused with 400 before the store sees it. Passed on, it
// reaches the uuid column, and the driver error comes back as a 500 with the
// raw text.
func TestAlerts_InstanceIDMustBeAUUID(t *testing.T) {
	st := &alertAPITestStore{}
	r := httptest.NewRecorder()
	alertRouter(newAlertAPIForTest(nil, st)).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/alerts?instance_id=abc", nil))
	require.Equal(t, http.StatusBadRequest, r.Code, r.Body.String())
	require.Contains(t, r.Body.String(), "invalid instance_id")
	require.Empty(t, st.filters)

	iid := uuid.NewString()
	st = &alertAPITestStore{}
	r = httptest.NewRecorder()
	alertRouter(newAlertAPIForTest(nil, st)).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/alerts?instance_id="+iid, nil))
	require.Equal(t, http.StatusOK, r.Code, r.Body.String())
	require.Equal(t, []alert.Filter{{InstanceID: iid, Limit: 501}}, st.filters)
}

func TestAlerts_RejectsUnknownState(t *testing.T) {
	r := httptest.NewRecorder()
	alertRouter(newAlertAPIForTest(nil, &alertAPITestStore{})).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/alerts?state=bogus", nil))
	require.Equal(t, 400, r.Code)
}

// TestAlerts_FilterLiftsResolvedOnlyWhenAsked: the store leaves resolved alerts
// out unless the listing names them, and every listing is capped in the query.
func TestAlerts_FilterLiftsResolvedOnlyWhenAsked(t *testing.T) {
	for _, tc := range []struct {
		query    string
		state    alert.State
		resolved bool
	}{
		{"", "", false},
		{"?state=firing", alert.StateFiring, false},
		{"?state=resolved", alert.StateResolved, false},
		{"?state=all", "", true},
	} {
		st := &alertAPITestStore{}
		r := httptest.NewRecorder()
		alertRouter(newAlertAPIForTest(nil, st)).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/alerts"+tc.query, nil))
		require.Equal(t, 200, r.Code, tc.query)
		require.Equal(t, tc.state, st.filter.State, tc.query)
		require.Equal(t, tc.resolved, st.filter.IncludeResolved, tc.query)
		require.Equal(t, 501, st.filter.Limit, tc.query)
	}
}

func TestAlertRules_Tier0IsRejectedWithConflict(t *testing.T) {
	r := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/alert-rules/agent_down", strings.NewReader(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	alertRouter(newAlertAPIForTest(nil, &alertAPITestStore{})).ServeHTTP(r, req)
	require.Equal(t, 409, r.Code)
}

func TestAlertRules_InvalidBodyIsBadRequest(t *testing.T) {
	r := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/alert-rules/custom", strings.NewReader(`{"severity":"bad"}`))
	req.Header.Set("Content-Type", "application/json")
	alertRouter(newAlertAPIForTest(nil, &alertAPITestStore{})).ServeHTTP(r, req)
	require.Equal(t, 400, r.Code)
}

func TestSilences_CreateValidates(t *testing.T) {
	r := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/silences", strings.NewReader(`{"matchers":[],"reason":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	alertRouter(newAlertAPIForTest(nil, &alertAPITestStore{})).ServeHTTP(r, req)
	require.Equal(t, 400, r.Code)
}

func TestAlerts_ClusterIDIsAString(t *testing.T) {
	n := int64(42)
	id := uuid.New()
	st := &alertAPITestStore{alerts: []alert.Alert{{Key: "a", State: alert.StateFiring, ClusterID: &n, InstanceID: &id}}}
	r := httptest.NewRecorder()
	alertRouter(newAlertAPIForTest(nil, st)).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/alerts?state=firing", nil))
	require.Equal(t, 200, r.Code)
	require.Contains(t, r.Body.String(), `"cluster_id":"42"`)
}

// TestAlerts_ClusterIDIsUnsigned: the column holds the uint64 identifier's
// bit pattern. Rendered signed, an identifier above 2^63 came out negative
// and matched no cluster; the filter rejected the unsigned form.
func TestAlerts_ClusterIDIsUnsigned(t *testing.T) {
	const big = "18000000000000000000"
	cid, err := pgtype.ParseClusterID(big)
	require.NoError(t, err)
	n := store.ToDB(cid)
	require.Negative(t, n)
	st := &alertAPITestStore{alerts: []alert.Alert{{Key: "a", State: alert.StateFiring, ClusterID: &n}}}
	r := httptest.NewRecorder()
	alertRouter(newAlertAPIForTest(nil, st)).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/alerts?state=firing&cluster_id="+big, nil))
	require.Equal(t, 200, r.Code, r.Body.String())
	require.Contains(t, r.Body.String(), `"cluster_id":"`+big+`"`)
}

func TestAlertAPI_DatabaseBackedBranches(t *testing.T) {
	store := &alertAPITestStore{rules: []alert.Rule{{ID: "custom", Tier: alert.Tier1, Enabled: true, Severity: alert.SeverityWarning, Scope: alert.ScopeInstance, Metric: "m", Comparator: alert.GT, Summary: "s"}}}
	pool := &mockPool{}
	api := newAlertAPIForTest(pool, store)
	require.Equal(t, 200, serveAlert(t, api, http.MethodGet, "/api/v1/alert-rules", "").Code)
	pool.queryRowVals = []*mockRow{{vals: []any{true, alert.SeverityWarning, 1.0, 10}}}
	pool.execErrs = []error{nil}
	pool.execRows = []int64{1}
	require.Equal(t, 200, serveAlert(t, api, http.MethodPut, "/api/v1/alert-rules/custom", `{"enabled":false,"threshold":2}`).Code)
	pool.queryRowVals = []*mockRow{{err: pgx.ErrNoRows}}
	require.Equal(t, 404, serveAlert(t, api, http.MethodPut, "/api/v1/alert-rules/missing", `{}`).Code)
	silenceID := uuid.New()
	pool.queryResults = []*mockRows{{rows: [][]any{{silenceID[:], []byte(`[{"name":"rule_id","value":"custom"}]`), "maintenance", time.Now().Add(-time.Hour), time.Now().Add(time.Hour)}}}}
	wSilences := serveAlert(t, api, http.MethodGet, "/api/v1/silences", "")
	require.Equal(t, 200, wSilences.Code, wSilences.Body.String())
	require.Equal(t, 200, serveAlert(t, api, http.MethodGet, "/api/v1/silences?all=true", "").Code)
	pool.execErrs = []error{nil}
	pool.execRows = []int64{0, 0, 1}
	w := serveAlert(t, api, http.MethodPost, "/api/v1/silences", `{"matchers":[{"name":"rule_id","value":"custom"}],"reason":"maintenance","starts_at":"2026-08-29T00:00:00Z","ends_at":"2026-08-30T00:00:00Z"}`)
	require.Equal(t, 201, w.Code)
	pool.execErrs = []error{nil}
	pool.execRows = []int64{1, 1, 1, 1, 1, 1}
	require.Equal(t, 204, serveAlert(t, api, http.MethodDelete, "/api/v1/silences/"+uuid.NewString(), "").Code)
	id := uuid.New()
	n := int64(7)
	now := time.Now()
	pool.queryRowVals = make([]*mockRow, pool.queryRowCalls+1)
	pool.queryRowVals[pool.queryRowCalls] = &mockRow{vals: []any{"key", "custom", alert.SeverityWarning, alert.StateFiring, &n, &id, "db", []byte(`{"x":"y"}`), 1.0, "s", now, now, nil}}
	require.Equal(t, 200, serveAlert(t, api, http.MethodGet, "/api/v1/alerts/key", "").Code)
	pool.queryRowVals = make([]*mockRow, pool.queryRowCalls+1)
	pool.queryRowVals[pool.queryRowCalls] = &mockRow{err: pgx.ErrNoRows}
	require.Equal(t, 404, serveAlert(t, api, http.MethodGet, "/api/v1/alerts/missing", "").Code)
}

// alertKeyPool records the key each detail query runs with. The shared mockPool
// ignores query arguments, so it cannot show what the handler sent.
type alertKeyPool struct {
	*mockPool
	keys []string
}

func (p *alertKeyPool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	p.keys = append(p.keys, args[0].(string))
	return p.mockPool.QueryRow(ctx, sql, args...)
}

// encodeURIComponent escapes a path parameter the way the web client does, so
// the tests send the same bytes the UI sends.
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

func TestAlertAPI_DetailDecodesKeyOnce(t *testing.T) {
	t.Parallel()
	iid := uuid.New()
	// The evaluator's key shapes: a '/' separator, a database subject holding a
	// literal '%', labels joined by \x1f with '=' inside, and a key with no
	// escaping at all, whose request path chi routes on the decoded form.
	keys := []string{
		"agent_down/" + iid.String() + "/",
		"replica_lag/" + iid.String() + ":app%41/team=dba\x1fcluster=7",
		"plain%41",
		"plainkey",
	}
	for _, key := range keys {
		now := time.Now()
		row := &mockRow{vals: []any{key, "custom", alert.SeverityWarning, alert.StateFiring, nil, nil, "db", []byte(`{}`), 1.0, "s", now, now, nil}}
		pool := &alertKeyPool{mockPool: &mockPool{queryRowVals: []*mockRow{row}}}
		w := serveAlert(t, newAlertAPIForTest(pool, &alertAPITestStore{}), http.MethodGet, "/api/v1/alerts/"+encodeURIComponent(key), "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, []string{key}, pool.keys)
	}
}

// TestAlertJSON_ActiveAlertCarriesEverySpecField renders an active alert and
// checks it against the openapi Alert schema: every required field is present,
// resolved_at is null rather than absent, and labels is an object, not null.
func TestAlertJSON_ActiveAlertCarriesEverySpecField(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	body, err := json.Marshal(renderAlert(alert.Alert{Key: "agent_down/x/", RuleID: "agent_down", Severity: alert.SeverityCritical, State: alert.StateFiring, Summary: "s", StartedAt: now, LastEvalAt: now}, ""))
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(body, &got))

	raw, err := os.ReadFile("../../api/openapi.yaml")
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &document))
	schema := document["components"].(map[string]any)["schemas"].(map[string]any)["Alert"].(map[string]any)
	for _, field := range schema["required"].([]any) {
		require.Contains(t, got, field, "rendered alert lacks a field the spec requires")
	}
	require.Contains(t, got, "resolved_at")
	require.Nil(t, got["resolved_at"])
	require.Equal(t, map[string]any{}, got["labels"])
}

func TestAlertAPI_UnavailableBranches(t *testing.T) {
	routes := []struct {
		method string
		path   string
		body   string
		status int
	}{
		{http.MethodGet, "/api/v1/alerts/key", "", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/v1/alert-rules", "", http.StatusServiceUnavailable},
		{http.MethodPut, "/api/v1/alert-rules/custom", `{}`, http.StatusServiceUnavailable},
		{http.MethodGet, "/api/v1/silences", "", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/v1/silences", `{"matchers":[{"name":"rule_id","value":"custom"}],"reason":"x","starts_at":"2026-08-29T00:00:00Z","ends_at":"2026-08-30T00:00:00Z"}`, http.StatusServiceUnavailable},
		{http.MethodDelete, "/api/v1/silences/" + uuid.NewString(), "", http.StatusServiceUnavailable},
	}
	api := newAlertAPIForTest(nil, nil)
	for _, tc := range routes {
		require.Equal(t, tc.status, serveAlert(t, api, tc.method, tc.path, tc.body).Code, tc.path)
	}
}

// TestAlerts_DuplicateSilenceIDIs409: a silence id the client chose is the
// key of the row. The store refuses a second insert with it, and that is a
// conflict for the client, not a server failure.
func TestAlerts_DuplicateSilenceIDIs409(t *testing.T) {
	pool := &mockPool{execErrs: []error{&pgconn.PgError{Code: "23505"}}}
	api := newAlertAPIForTest(pool, nil)
	w := serveAlert(t, api, http.MethodPost, "/api/v1/silences", `{"silence_id":"`+uuid.NewString()+`","matchers":[{"name":"rule_id","value":"custom"}],"reason":"maintenance","starts_at":"2026-08-29T00:00:00Z","ends_at":"2026-08-30T00:00:00Z"}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

// TestAlerts_ListingSaysWhenRowsAreLeftOut — a listing is cut at 500 rows, and
// the response says so, so that a full page is not taken for the whole set.
func TestAlerts_ListingSaysWhenRowsAreLeftOut(t *testing.T) {
	for _, tc := range []struct {
		rows      int
		truncated bool
	}{
		{rows: 500, truncated: false},
		{rows: 501, truncated: true},
	} {
		st := &alertAPITestStore{}
		for i := 0; i < tc.rows; i++ {
			st.alerts = append(st.alerts, alert.Alert{Key: uuid.NewString(), RuleID: "r", State: alert.StateFiring, StartedAt: time.Unix(1, 0), LastEvalAt: time.Unix(1, 0)})
		}
		r := httptest.NewRecorder()
		alertRouter(newAlertAPIForTest(nil, st)).ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/v1/alerts?state=firing", nil))
		require.Equal(t, 200, r.Code)
		var got []alertJSON
		require.NoError(t, json.Unmarshal(r.Body.Bytes(), &got))
		require.Len(t, got, min(tc.rows, 500))
		require.Equal(t, tc.truncated, r.Header().Get("X-Result-Truncated") == "true", "%d rows", tc.rows)
	}
}

// With a language the summary reads as the rule's title in it; a rule of the
// operator's own has no catalog text and keeps its summary.
func TestRenderAlert_SummaryLanguage(t *testing.T) {
	require.Equal(t, "L'agent non invia dati", renderAlert(alert.Alert{RuleID: "agent_down", Summary: "No payload received from the agent"}, "it").Summary)
	require.Equal(t, "No payload received from the agent", renderAlert(alert.Alert{RuleID: "agent_down", Summary: "No payload received from the agent"}, "").Summary)
	require.Equal(t, "mine", renderAlert(alert.Alert{RuleID: "custom", Summary: "mine"}, "it").Summary)
}
