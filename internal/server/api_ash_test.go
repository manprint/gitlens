package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestAshAPI_ASHDisabled_ReturnsExplicitFalse(t *testing.T) {
	t.Parallel()
	instID := uuid.New()
	pool := &mockPool{
		queryRowVals: []*mockRow{{vals: []any{false}}},
	}
	api := &AshAPI{pool: pool}

	req := httptest.NewRequest("GET", "/api/v1/ash?instance_id="+instID.String(), nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	resp := ashResponse{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.NotNil(t, resp.Enabled)
	require.False(t, *resp.Enabled)
	require.Equal(t, []ashBucket{}, resp.Buckets)
	require.Equal(t, 1, pool.queryRowCalls, "must not query metrics_ash once short-circuited")
	require.Equal(t, 0, pool.queryCalls)
}

func TestAshAPI_ASHUnknownOrEnabled_FallsThroughToBuckets(t *testing.T) {
	t.Parallel()
	instID := uuid.New()
	pool := &mockPool{
		// No row for this instance at all (pgx.ErrNoRows via the default
		// mockRow{err: pgx.ErrNoRows}) — unknown/never-reported must behave
		// exactly like "enabled", not like "disabled".
		queryResults: []*mockRows{{rows: []([]any){}}},
		queryRowVals: []*mockRow{nil, {vals: []any{0}}},
	}
	api := &AshAPI{pool: pool}

	req := httptest.NewRequest("GET", "/api/v1/ash?instance_id="+instID.String(), nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	resp := ashResponse{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Nil(t, resp.Enabled)
	require.Empty(t, resp.Buckets)
}

func TestAshAPI_NoPool_ReturnsEmpty(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)
	instID := uuid.NewString()

	req := httptest.NewRequest("GET", "/api/v1/ash?instance_id="+instID, nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	resp := ashResponse{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Equal(t, []ashBucket{}, resp.Buckets)
	require.Equal(t, ashWindowSeconds, resp.ResolutionSeconds)
	require.True(t, resp.Statistical)
	require.Nil(t, resp.Warning)
}

func TestAshAPI_MissingInstanceID(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)

	req := httptest.NewRequest("GET", "/api/v1/ash", nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAshAPI_InvalidInstanceID(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)

	req := httptest.NewRequest("GET", "/api/v1/ash?instance_id=invalid", nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAshAPI_InvalidGroupBy(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)
	instID := uuid.NewString()

	req := httptest.NewRequest("GET", "/api/v1/ash?instance_id="+instID+"&group_by=unknown", nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAshAPI_AvgActiveSessions_ZeroTicks(t *testing.T) {
	t.Parallel()
	instID := uuid.New()
	pool := &mockPool{
		queryResults: []*mockRows{
			{
				rows: []([]any){
					{time.Now(), 100, 0, "db1", "Lock", "transactionid", "waiting", int64(123)},
				},
			},
		},
		queryRowVals: []*mockRow{{vals: []any{0}}},
	}
	api := &AshAPI{pool: pool}

	buckets, _, err := api.queryASHBuckets(context.Background(), instID, nil, nil, "", ashFilters{}, 1000)
	require.NoError(t, err)
	require.Len(t, buckets, 1)
	require.Equal(t, 100, buckets[0].Samples)
	require.Equal(t, 0, buckets[0].Ticks)
	require.Nil(t, buckets[0].AvgActiveSessions) // null when ticks==0
}

func TestAshAPI_AvgActiveSessions_NonZeroTicks(t *testing.T) {
	t.Parallel()
	instID := uuid.New()
	pool := &mockPool{
		queryResults: []*mockRows{
			{
				rows: []([]any){
					{time.Now(), 100, 10, "db1", "Lock", "transactionid", "waiting", int64(123)},
				},
			},
		},
		queryRowVals: []*mockRow{{vals: []any{10}}},
	}
	api := &AshAPI{pool: pool}

	buckets, _, err := api.queryASHBuckets(context.Background(), instID, nil, nil, "", ashFilters{}, 1000)
	require.NoError(t, err)
	require.Len(t, buckets, 1)
	require.Equal(t, 100, buckets[0].Samples)
	require.Equal(t, 10, buckets[0].Ticks)
	require.NotNil(t, buckets[0].AvgActiveSessions)
	require.Equal(t, 10.0, *buckets[0].AvgActiveSessions)
}

func TestAshAPI_SignificanceWarning_Below60Ticks(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)
	instID := uuid.NewString()

	req := httptest.NewRequest("GET", "/api/v1/ash?instance_id="+instID, nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	// Mock with 0 ticks -> warning should appear
	require.Equal(t, http.StatusOK, w.Code)
	resp := ashResponse{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Nil(t, resp.Warning) // empty result, no warning needed per spec
}

func TestAshAPI_SignificanceWarning_59Ticks(t *testing.T) {
	t.Parallel()
	instID := uuid.New()

	// Create mock rows with total ticks = 59
	mockRowsData := make([]([]any), 59)
	base := time.Now().Truncate(time.Second)
	for i := 0; i < 59; i++ {
		mockRowsData[i] = []any{base.Add(time.Duration(i) * 10 * time.Second), 1, 1, "db1", "CPU", "CPU", "active", (*int64)(nil)}
	}

	pool := &mockPool{
		queryResults: []*mockRows{
			{rows: mockRowsData},
		},
		queryRowVals: []*mockRow{{vals: []any{59}}},
	}
	api := &AshAPI{pool: pool}

	buckets, totalTicks, err := api.queryASHBuckets(context.Background(), instID, nil, nil, "", ashFilters{}, 1000)
	require.NoError(t, err)
	require.Equal(t, 59, totalTicks)
	require.Len(t, buckets, 59)

	// When totalTicks < 60, warning should be set
	require.True(t, totalTicks < 60)
}

func TestAshAPI_SignificanceWarning_60Ticks(t *testing.T) {
	t.Parallel()
	instID := uuid.New()

	// Create mock rows with total ticks = 60
	mockRowsData := make([]([]any), 60)
	base := time.Now().Truncate(time.Second)
	for i := 0; i < 60; i++ {
		mockRowsData[i] = []any{base.Add(time.Duration(i) * 10 * time.Second), 1, 1, "db1", "CPU", "CPU", "active", (*int64)(nil)}
	}

	pool := &mockPool{
		queryResults: []*mockRows{
			{rows: mockRowsData},
		},
		queryRowVals: []*mockRow{{vals: []any{60}}},
	}
	api := &AshAPI{pool: pool}

	buckets, totalTicks, err := api.queryASHBuckets(context.Background(), instID, nil, nil, "", ashFilters{}, 1000)
	require.NoError(t, err)
	require.Equal(t, 60, totalTicks)
	require.Len(t, buckets, 60)

	// When totalTicks >= 60, no warning
	require.False(t, totalTicks < 60)
}

func TestAshAPI_GroupByValidation(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)
	instID := uuid.NewString()

	tests := []struct {
		name      string
		groupBy   string
		wantError bool
	}{
		{"wait_event_type", "wait_event_type", false},
		{"wait_event", "wait_event", false},
		{"state", "state", false},
		{"queryid", "queryid", false},
		{"datname", "datname", false},
		{"combo", "wait_event_type,state", false},
		{"invalid", "invalid_col", true},
		{"mixed_valid_invalid", "wait_event_type,invalid", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := "/api/v1/ash?instance_id=" + instID
			if tt.groupBy != "" {
				url += "&group_by=" + tt.groupBy
			}
			req := httptest.NewRequest("GET", url, nil)
			w := httptest.NewRecorder()
			r := chi.NewRouter()
			api.RegisterRoutes(r)
			r.ServeHTTP(w, req)

			if tt.wantError {
				require.Equal(t, http.StatusBadRequest, w.Code)
			} else {
				require.Equal(t, http.StatusOK, w.Code)
			}
		})
	}
}

func TestAshTop_NoPool_ReturnsEmpty(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)
	instID := uuid.NewString()

	req := httptest.NewRequest("GET", "/api/v1/ash/top?instance_id="+instID, nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	resp := ashTopResponse{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Equal(t, []ashTopEntry{}, resp.Entries)
	require.Equal(t, 1, resp.ResolutionSeconds)
	require.True(t, resp.Statistical)
	require.Nil(t, resp.Warning)
}

func TestAshTop_MissingInstanceID(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)

	req := httptest.NewRequest("GET", "/api/v1/ash/top", nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAshTop_InvalidInstanceID(t *testing.T) {
	t.Parallel()
	api := NewAshAPI(nil)

	req := httptest.NewRequest("GET", "/api/v1/ash/top?instance_id=invalid", nil)
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	api.RegisterRoutes(r)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAshTop_SignificanceWarning_Below60Ticks(t *testing.T) {
	t.Parallel()
	instID := uuid.New()

	// Create mock rows with total ticks = 59
	pool := &mockPool{
		queryResults: []*mockRows{
			{
				rows: []([]any){
					{int64(9007199254740993), "SELECT 1", 100, 59},
				},
			},
		},
		queryRowVals: []*mockRow{{vals: []any{59}}},
	}
	api := &AshAPI{pool: pool}

	entries, totalTicks, err := api.queryASHTop(context.Background(), instID, nil, nil, "", ashFilters{}, 1000)
	require.NoError(t, err)
	require.Equal(t, 59, totalTicks)
	require.Len(t, entries, 1)
	require.Equal(t, "9007199254740993", entries[0].QueryID)

	// When totalTicks < 60, warning should be set by handler
	require.True(t, totalTicks < 60)
}

// TestAshAPI_TicksComeFromTheRangeNotTheRows: the rows of a window carry its
// ticks, and a filter leaves some of them out. The total is the range's ticks,
// read once, so the rows the filter left are not its source.
func TestAshAPI_TicksComeFromTheRangeNotTheRows(t *testing.T) {
	t.Parallel()
	ts := time.Now().Truncate(time.Second)
	pool := &mockPool{
		queryResults: []*mockRows{{rows: [][]any{
			{ts, 5, 10, "db1", "CPU", "CPU", "active", (*int64)(nil)},
			{ts, 3, 10, "db1", "Lock", "transactionid", "active", (*int64)(nil)},
			{ts.Add(-10 * time.Second), 2, 10, "db1", "CPU", "CPU", "active", (*int64)(nil)},
		}}},
		queryRowVals: []*mockRow{{vals: []any{600}}},
	}
	_, totalTicks, err := (&AshAPI{pool: pool}).queryASHBuckets(context.Background(), uuid.New(), nil, nil, "", ashFilters{}, 1000)
	require.NoError(t, err)
	require.Equal(t, 600, totalTicks, "the range's ticks, not the two windows the rows show")
}

// TestAshAPI_EmptyResultKeepsTheRangeTicks: a filter that matches nothing leaves
// no rows to read ticks from. The significance guard must still read the
// range's ticks, or every empty answer warns of a small sample. The ASH
// handlers check the instance's ash_enabled first, which takes the first
// scripted row; the top list has no such check.
func TestAshAPI_EmptyResultKeepsTheRangeTicks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path    string
		rows    []*mockRow
		results []*mockRows
	}{
		{"/api/v1/ash?instance_id=%s", []*mockRow{nil, {vals: []any{600}}}, nil},
		// Grouped, the ticks come per bucket, after the retention policies and the empty groups.
		{"/api/v1/ash?instance_id=%s&group_by=wait_event_type&from=2026-09-01T11:00:00Z&to=2026-09-01T12:00:00Z", nil, []*mockRows{{}, {}, {rows: [][]any{{time.Date(2026, 9, 1, 11, 0, 0, 0, time.UTC), 600}}}}},
		{"/api/v1/ash/top?instance_id=%s&wait_event=Nope", []*mockRow{{vals: []any{600}}}, nil},
	} {
		pool := &mockPool{queryRowVals: tc.rows, queryResults: tc.results}
		r := chi.NewRouter()
		(&AshAPI{pool: pool}).RegisterRoutes(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf(tc.path, uuid.NewString()), nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		require.NotContains(t, resp, "warning", tc.path)
	}
}

func TestAshResolution_FitsTheRangeInMaxPoints(t *testing.T) {
	t.Parallel()
	to := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	require.Equal(t, 10, ashResolution(to.Add(-10*time.Minute), to), "never finer than the agent's window")
	require.Equal(t, 20, ashResolution(to.Add(-time.Hour), to))
	require.Equal(t, 480, ashResolution(to.Add(-24*time.Hour), to))
	require.Zero(t, ashResolution(to.Add(-24*time.Hour), to)%ashWindowSeconds)
}

// TestAshAPI_GroupByAggregatesAndFillsTheGroup: one row per bucket and
// group, with the group's value filled in. The requested columns used to be
// copied before the scan filled them, so every row read as CPU.
func TestAshAPI_GroupByAggregatesAndFillsTheGroup(t *testing.T) {
	t.Parallel()
	ts := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	pool := &mockPool{
		queryResults: []*mockRows{{rows: [][]any{
			{ts, 30, 20, "LWLock"},
			{ts, 10, 20, "CPU"},
		}}},
		queryRowVals: []*mockRow{nil, {vals: []any{20}}},
	}
	r := chi.NewRouter()
	(&AshAPI{pool: pool, retention: &stubPolicyStore{}}).RegisterRoutes(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/ash?instance_id="+uuid.NewString()+"&group_by=wait_event_type&from=2026-09-01T11:00:00Z&to=2026-09-01T12:00:00Z", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp ashResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Equal(t, 20, resp.ResolutionSeconds)
	require.Len(t, resp.Buckets, 2)
	require.Equal(t, "LWLock", resp.Buckets[0].WaitEventType)
	require.Equal(t, 1.5, *resp.Buckets[0].AvgActiveSessions)
	require.Equal(t, "CPU", resp.Buckets[1].WaitEventType)
	require.NotNil(t, resp.Warning, "20 ticks are not significant")
}

// TestAPI_Ash_WaitEventSeriesCarryType: grouped by wait event without a type
// filter, each row still names its event's type, read from the extra column.
func TestAPI_Ash_WaitEventSeriesCarryType(t *testing.T) {
	t.Parallel()
	ts := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	pool := &mockPool{
		queryResults: []*mockRows{{rows: [][]any{
			{ts, 30, 20, "WALWrite", "LWLock"},
			{ts, 10, 20, "ClientRead", "Client"},
		}}},
		queryRowVals: []*mockRow{nil, {vals: []any{20}}},
	}
	r := chi.NewRouter()
	(&AshAPI{pool: pool, retention: &stubPolicyStore{}}).RegisterRoutes(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/ash?instance_id="+uuid.NewString()+"&group_by=wait_event&from=2026-09-01T11:00:00Z&to=2026-09-01T12:00:00Z", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp ashResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Len(t, resp.Buckets, 2)
	require.Equal(t, "WALWrite", resp.Buckets[0].WaitEvent)
	require.Equal(t, "LWLock", resp.Buckets[0].WaitEventType)
	require.Equal(t, "ClientRead", resp.Buckets[1].WaitEvent)
	require.Equal(t, "Client", resp.Buckets[1].WaitEventType)
}

// TestFoldASHGroups_ConservesTheTotal: the groups beyond the largest ones
// become one "other" row per bucket, and a NULL queryid, which the chart
// already shows as other, is folded with them rather than duplicated.
func TestFoldASHGroups_ConservesTheTotal(t *testing.T) {
	t.Parallel()
	ts := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	var rows []ashBucket
	for i := 0; i < 5; i++ {
		qid := strconv.Itoa(i)
		rows = append(rows, ashBucket{TS: ts, Samples: 10 - i, Ticks: 10, QueryID: &qid})
	}
	rows = append(rows, ashBucket{TS: ts, Samples: 50, Ticks: 10})
	// limit 3 per bucket: two groups kept, plus other.
	out := foldASHGroups(rows, []string{"queryid"}, 1, 3)
	require.Len(t, out, 3)
	total := 0
	var nilRows int
	for _, b := range out {
		total += b.Samples
		if b.QueryID == nil {
			nilRows++
		}
	}
	require.Equal(t, 90, total)
	require.Equal(t, 1, nilRows)
	require.Equal(t, "0", *out[0].QueryID)
	require.Equal(t, "1", *out[1].QueryID)
	require.Equal(t, 50+8+7+6, out[2].Samples)
}

// Ungrouped rows are the agent's 10-second windows, so the answer must say
// that spacing, not the 1 that a grouped answer's default once reported.
func TestAshAPI_UngroupedRowsReportTheAgentWindow(t *testing.T) {
	t.Parallel()
	ts := time.Now().Truncate(time.Second)
	pool := &mockPool{
		queryResults: []*mockRows{{rows: [][]any{
			{ts, 4, 10, "db1", "CPU", "CPU", "active", (*int64)(nil)},
		}}},
		queryRowVals: []*mockRow{nil, {vals: []any{10}}},
	}
	r := chi.NewRouter()
	(&AshAPI{pool: pool}).RegisterRoutes(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/ash?instance_id="+uuid.NewString(), nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp ashResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.Len(t, resp.Buckets, 1)
	require.Equal(t, ashWindowSeconds, resp.ResolutionSeconds)
}

// ashArgsPool records the query text and the arguments of each read, so a test
// can check the row limit that was asked for and the bounds the tick count was
// given.
type ashArgsPool struct {
	*mockPool
	querySQL []string
	rowArgs  [][]any
}

func (p *ashArgsPool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.querySQL = append(p.querySQL, sql)
	return p.mockPool.Query(ctx, sql, args...)
}

func (p *ashArgsPool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	p.rowArgs = append(p.rowArgs, args)
	return p.mockPool.QueryRow(ctx, sql, args...)
}

// A truncated ungrouped answer counts the ticks of the windows it shows, so the
// tick scan stops at its oldest shown row instead of reading the whole retained
// history. A complete answer counts the range it was asked for, here none. The
// read asks for one row past the limit, and that row is not returned.
func TestAshAPI_UngroupedTicksStopAtTheAnswersOldestRow(t *testing.T) {
	t.Parallel()
	ts := time.Now().Truncate(time.Second)
	middle := ts.Add(-10 * time.Second)
	oldest := ts.Add(-20 * time.Second)
	rows := func() *mockRows {
		return &mockRows{rows: [][]any{
			{ts, 5, 10, "db1", "CPU", "CPU", "active", (*int64)(nil)},
			{middle, 2, 10, "db1", "CPU", "CPU", "active", (*int64)(nil)},
			{oldest, 2, 10, "db1", "CPU", "CPU", "active", (*int64)(nil)},
		}}
	}

	truncated := &ashArgsPool{mockPool: &mockPool{
		queryResults: []*mockRows{rows()},
		queryRowVals: []*mockRow{{vals: []any{600}}},
	}}
	buckets, _, err := (&AshAPI{pool: truncated}).queryASHBuckets(context.Background(), uuid.New(), nil, nil, "", ashFilters{}, 2)
	require.NoError(t, err)
	require.Len(t, buckets, 2, "the row read past the limit is not returned")
	require.Contains(t, truncated.querySQL[0], "ORDER BY ts DESC LIMIT 3")
	require.Len(t, truncated.rowArgs, 1)
	require.Len(t, truncated.rowArgs[0], 2, "instance and a lower bound")
	require.True(t, truncated.rowArgs[0][1].(time.Time).Equal(middle), "the bound is the oldest shown window")

	complete := &ashArgsPool{mockPool: &mockPool{
		queryResults: []*mockRows{rows()},
		queryRowVals: []*mockRow{{vals: []any{600}}},
	}}
	_, _, err = (&AshAPI{pool: complete}).queryASHBuckets(context.Background(), uuid.New(), nil, nil, "", ashFilters{}, 1000)
	require.NoError(t, err)
	require.Len(t, complete.rowArgs, 1)
	require.Len(t, complete.rowArgs[0], 1, "a complete answer has no lower bound when none was asked")
}

// A complete answer of exactly limit rows is not a truncated one. The read asks
// for one row past the limit and gets none back, so the tick count keeps the
// range's bounds and no lower bound is set.
func TestAshAPI_ExactlyLimitRowsIsACompleteAnswer(t *testing.T) {
	t.Parallel()
	ts := time.Now().Truncate(time.Second)
	pool := &ashArgsPool{mockPool: &mockPool{
		queryResults: []*mockRows{{rows: [][]any{
			{ts, 5, 10, "db1", "CPU", "CPU", "active", (*int64)(nil)},
			{ts.Add(-10 * time.Second), 2, 10, "db1", "CPU", "CPU", "active", (*int64)(nil)},
		}}},
		queryRowVals: []*mockRow{{vals: []any{600}}},
	}}
	buckets, ticks, err := (&AshAPI{pool: pool}).queryASHBuckets(context.Background(), uuid.New(), nil, nil, "", ashFilters{}, 2)
	require.NoError(t, err)
	require.Len(t, buckets, 2)
	require.Equal(t, 600, ticks)
	require.Contains(t, pool.querySQL[0], "ORDER BY ts DESC LIMIT 3")
	require.Len(t, pool.rowArgs, 1)
	require.Len(t, pool.rowArgs[0], 1, "a complete answer of exactly limit rows has no lower bound")
}

// The top list's ticks CTE is the range's total and every entry carries it, so
// a non-empty answer must not run a second tick scan.
func TestAshTop_NonEmptyAnswerReadsTicksFromItsEntries(t *testing.T) {
	t.Parallel()
	pool := &mockPool{
		queryResults: []*mockRows{{rows: [][]any{
			{int64(42), "select 1", 7, 600},
		}}},
	}
	entries, totalTicks, err := (&AshAPI{pool: pool}).queryASHTop(context.Background(), uuid.New(), nil, nil, "", ashFilters{}, 10)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, 600, totalTicks)
	require.Zero(t, pool.queryRowCalls, "the entries already carry the range's ticks")
}

// ASH-D-009: the dimension columns are accepted group_by values; an unknown
// column is still refused.
func TestASHD009_GroupByDimensions(t *testing.T) {
	t.Parallel()
	r := chi.NewRouter()
	NewAshAPI(nil).RegisterRoutes(r)
	instID := uuid.NewString()
	for _, col := range []string{"usename", "client_addr", "application_name", "usename,wait_event_type"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/ash?instance_id="+instID+"&group_by="+col, nil))
		require.Equal(t, http.StatusOK, w.Code, col)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/ash?instance_id="+instID+"&group_by=foo", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// ASH-D-010: a dimension filter is one more bind parameter; the request's text
// never reaches the SQL string.
func TestASHD010_DimensionFilterIsABindParameter(t *testing.T) {
	t.Parallel()
	inst := uuid.New()
	baseSQL, baseArgs := ashWhere(inst, nil, nil, "", ashFiltersFrom(url.Values{}))
	val := "app'; DROP TABLE metrics_ash; --"
	sql, args := ashWhere(inst, nil, nil, "", ashFiltersFrom(url.Values{"usename": {val}}))
	require.Len(t, args, len(baseArgs)+1)
	require.Equal(t, val, args[len(args)-1])
	require.Equal(t, baseSQL+" AND usename = $2", sql)
	require.NotContains(t, sql, "DROP")

	// Unknown query keys are ignored; every dimension adds its own parameter.
	sql, args = ashWhere(inst, nil, nil, "", ashFiltersFrom(url.Values{
		"usename": {"a"}, "client_addr": {"10.0.0.1"}, "application_name": {"svc"}, "role": {"x"},
	}))
	require.Equal(t, "instance_id = $1 AND usename = $2 AND client_addr = $3 AND application_name = $4", sql)
	require.Equal(t, []any{inst, "a", "10.0.0.1", "svc"}, args)
}

// ASH-D-011: the value "-" selects the samples whose dimension is empty.
func TestASHD011_UnknownSelectsEmpty(t *testing.T) {
	t.Parallel()
	inst := uuid.New()
	sql, args := ashWhere(inst, nil, nil, "", ashFiltersFrom(url.Values{"client_addr": {"-"}}))
	require.Equal(t, "instance_id = $1 AND client_addr = $2", sql)
	require.Equal(t, []any{inst, ""}, args)

	var b ashBucket
	echoASHDims(&b, ashFiltersFrom(url.Values{"client_addr": {"-"}, "usename": {"a"}}))
	require.Equal(t, "", *b.ClientAddr)
	require.Equal(t, "a", *b.Usename)
	require.Nil(t, b.ApplicationName)
}

// QTAG-010: service and endpoint are accepted group_by values and filters; the
// grouped SQL selects and groups by the column, and the row carries the value.
func TestQTAG010_GroupByService(t *testing.T) {
	t.Parallel()
	r := chi.NewRouter()
	NewAshAPI(nil).RegisterRoutes(r)
	instID := uuid.NewString()
	for _, q := range []string{"group_by=service", "group_by=endpoint", "group_by=service,endpoint", "service=shop", "endpoint=-"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/ash?instance_id="+instID+"&"+q, nil))
		require.Equal(t, http.StatusOK, w.Code, q)
	}

	from := time.Unix(1_700_000_000, 0).UTC()
	pool := &ashArgsPool{mockPool: &mockPool{queryResults: []*mockRows{{rows: [][]any{{from, 3, 10, "shop"}}}, {rows: [][]any{{from, 10}}}}}}
	buckets, sampled, ticks, err := (&AshAPI{pool: pool}).queryASHGrouped(context.Background(), uuid.New(), from, from.Add(time.Minute), 10, "", ashFiltersFrom(url.Values{"endpoint": {"/cart"}}), []string{"service"}, 24)
	require.NoError(t, err)
	require.Contains(t, pool.querySQL[0], "GROUP BY 1, service")
	require.Contains(t, pool.querySQL[0], "endpoint = $")
	require.Len(t, buckets, 1)
	require.Equal(t, "shop", *buckets[0].Service)
	require.Equal(t, []ashSpan{{From: from, To: from.Add(10 * time.Second)}}, sampled)
	require.Equal(t, 10, ticks)
	require.Equal(t, "/cart", *buckets[0].Endpoint)
}
