package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AshAPI provides ASH query endpoints.
type AshAPI struct {
	pool dbPool
	// retention is the policy store a test sets; nil reads the pool.
	retention policyStore
}

func (a *AshAPI) retentionStore() policyStore {
	if a.retention != nil {
		return a.retention
	}
	if a.pool == nil {
		return nil
	}
	return pgPolicyStore{pool: a.pool}
}

// ashRollup decides the source of a range starting at from: the raw table, or
// the hourly rollup (unit 5.3), which keeps none of rollupDropped. A request
// on the rollup that groups or filters by one of them is answered 400 and
// ok is false.
func (a *AshAPI) ashRollup(w http.ResponseWriter, r *http.Request, from time.Time, groupByCols []string, filters *ashFilters) (rollup, ok bool) {
	if !routeToRollup(r.Context(), a.retentionStore(), "metrics_ash", from, time.Now()) {
		return false, true
	}
	q := r.URL.Query()
	for _, name := range rollupDropped {
		if slices.Contains(groupByCols, name) || q.Get(name) != "" {
			writeError(w, http.StatusBadRequest, rollupDroppedMessage(name), "choose a range within the raw retention to use "+name)
			return false, false
		}
	}
	filters.source = rollupSources["metrics_ash"] + " AS ash_1h"
	return true, true
}

// NewAshAPI creates an AshAPI backed by the given pool.
// Pool may be nil in unit tests that exercise only validation logic.
func NewAshAPI(pool *pgxpool.Pool) *AshAPI {
	return &AshAPI{pool: asDBPool(pool)}
}

// RegisterRoutes mounts all ASH API handlers onto r.
func (a *AshAPI) RegisterRoutes(r chi.Router) {
	r.Get("/api/v1/ash", a.handleASH)
	r.Get("/api/v1/ash/top", a.handleASHTop)
	r.Get("/api/v1/ash/compare", a.handleASHCompare)
}

// ASH response types

type ashBucket struct {
	TS                time.Time `json:"ts"`
	Samples           int       `json:"samples"`
	Ticks             int       `json:"ticks"`
	AvgActiveSessions *float64  `json:"avg_active_sessions"` // null if ticks==0
	Datname           string    `json:"datname,omitempty"`
	WaitEventType     string    `json:"wait_event_type,omitempty"`
	WaitEvent         string    `json:"wait_event,omitempty"`
	State             string    `json:"state,omitempty"`
	// PostgreSQL query IDs are int64 values. Keep them as decimal strings in
	// JSON so browsers cannot round them past Number.MAX_SAFE_INTEGER.
	QueryID *string `json:"queryid,omitempty"`
	// The text dimensions are set only when grouped or filtered by them; an
	// unknown value reads as "".
	Usename         *string `json:"usename,omitempty"`
	ClientAddr      *string `json:"client_addr,omitempty"`
	ApplicationName *string `json:"application_name,omitempty"`
	Service         *string `json:"service,omitempty"`
	Endpoint        *string `json:"endpoint,omitempty"`
}

type ashResponse struct {
	Buckets           []ashBucket `json:"buckets"`
	ResolutionSeconds int         `json:"resolution_seconds"`
	Statistical       bool        `json:"statistical"`
	Warning           *string     `json:"warning,omitempty"`
	// Enabled is only set (to false) when the instance's own agent reports
	// ASH switched off — SYS-ASH-002: "no data" and "feature switched off"
	// must not render identically. Omitted (nil) whenever ASH is enabled or
	// the instance has never reported, which is indistinguishable from an
	// idle database and therefore correctly not flagged either way.
	Enabled *bool `json:"enabled,omitempty"`
	// Resolution is "1h" when the range was read from the hourly rollup.
	Resolution string `json:"resolution"`
	// Sampled is set on a grouped answer: the stretches of the range the agent
	// sampled in. A bucket inside one and absent from Buckets had no session
	// to show, a zero; outside them nothing was sampled, a gap.
	Sampled []ashSpan `json:"sampled,omitempty"`
}

// ashSpan is a run of whole buckets, To excluded.
type ashSpan struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type ashTopEntry struct {
	QueryID   string   `json:"queryid"`
	QueryText string   `json:"query_text"`
	Samples   int      `json:"samples"`
	Ticks     int      `json:"ticks"`
	AvgActive *float64 `json:"avg_active_sessions"`
}

type ashTopResponse struct {
	Entries           []ashTopEntry `json:"entries"`
	ResolutionSeconds int           `json:"resolution_seconds"`
	Statistical       bool          `json:"statistical"`
	Warning           *string       `json:"warning,omitempty"`
	Resolution        string        `json:"resolution"`
}

// ----- /api/v1/ash -----

func (a *AshAPI) handleASH(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	instanceIDStr := q.Get("instance_id")
	fromStr := q.Get("from")
	toStr := q.Get("to")
	groupByStr := q.Get("group_by")
	database := q.Get("database")
	limitStr := q.Get("limit")
	filters := ashFiltersFrom(q)

	if instanceIDStr == "" {
		writeError(w, http.StatusBadRequest, "missing instance_id", "query param instance_id is required")
		return
	}

	iid, err := uuid.Parse(instanceIDStr)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid instance_id", err.Error())
		return
	}

	limit, err := parseLimitParam(limitStr, 1000, 10000)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid limit", err.Error())
		return
	}

	var fromPtr, toPtr *time.Time
	if fromStr != "" {
		t, perr := parseTimeParam(fromStr)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid from", perr.Error())
			return
		}
		fromPtr = &t
	}
	if toStr != "" {
		t, perr := parseTimeParam(toStr)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid to", perr.Error())
			return
		}
		toPtr = &t
	}
	if fromPtr != nil && toPtr != nil && !fromPtr.Before(*toPtr) {
		writeError(w, http.StatusBadRequest, "invalid range", "from must be before to")
		return
	}

	// Parse and validate group_by
	groupByCols := []string{}
	if groupByStr != "" {
		parts := strings.Split(groupByStr, ",")
		for _, part := range parts {
			col := strings.TrimSpace(part)
			if col == "" {
				continue
			}
			if !ashGroupColumns[col] {
				writeError(w, http.StatusBadRequest, "invalid group_by", fmt.Sprintf("unknown column %q", col))
				return
			}
			groupByCols = append(groupByCols, col)
		}
	}

	if a.pool == nil {
		resp := ashResponse{
			Buckets:           []ashBucket{},
			ResolutionSeconds: ashWindowSeconds,
			Statistical:       true,
			Resolution:        resolutionRaw,
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	ctx := r.Context()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// An instance explicitly reporting ASH disabled short-circuits before
	// ever touching metrics_ash — an empty bucket list there would otherwise
	// be indistinguishable from "no data yet" (SYS-ASH-002).
	var ashEnabled *bool
	if err := a.pool.QueryRow(ctx, `SELECT ash_enabled FROM instances WHERE instance_id=$1`, iid).Scan(&ashEnabled); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "query instance failed", err.Error())
		return
	}
	if ashEnabled != nil && !*ashEnabled {
		disabled := false
		writeJSON(w, http.StatusOK, ashResponse{
			Buckets:           []ashBucket{},
			ResolutionSeconds: ashWindowSeconds,
			Statistical:       true,
			Enabled:           &disabled,
			Resolution:        resolutionRaw,
		})
		return
	}

	// The ungrouped rows are the agent's windows, ashWindowSeconds apart. A
	// grouped answer replaces this with its bucket size below.
	resp := ashResponse{ResolutionSeconds: ashWindowSeconds, Statistical: true, Resolution: resolutionRaw}
	var totalTicks int
	if len(groupByCols) == 0 {
		if fromPtr == nil {
			fromPtr = ashDefaultFrom(toPtr)
		}
		rollup, ok := a.ashRollup(w, r, *fromPtr, nil, &filters)
		if !ok {
			return
		}
		if rollup {
			start := fromPtr.Truncate(time.Hour)
			fromPtr = &start
			resp.ResolutionSeconds = 3600
			resp.Resolution = resolutionHourly
		}
		resp.Buckets, totalTicks, err = a.queryASHBuckets(ctx, iid, fromPtr, toPtr, database, filters, limit)
	} else {
		to := time.Now().UTC()
		if toPtr != nil {
			to = *toPtr
		}
		from := to.Add(-time.Hour)
		if fromPtr != nil {
			from = *fromPtr
		}
		rollup, ok := a.ashRollup(w, r, from, groupByCols, &filters)
		if !ok {
			return
		}
		resp.ResolutionSeconds = ashResolution(from, to)
		if rollup {
			// Hourly rows fill whole hours: buckets are whole hours too.
			from = from.Truncate(time.Hour)
			resp.ResolutionSeconds = (resp.ResolutionSeconds + 3599) / 3600 * 3600
			resp.Resolution = resolutionHourly
		}
		resp.Buckets, resp.Sampled, totalTicks, err = a.queryASHGrouped(ctx, iid, from, to, resp.ResolutionSeconds, database, filters, groupByCols, limit)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "query failed", err.Error())
		return
	}
	if resp.Buckets == nil {
		resp.Buckets = []ashBucket{}
	}

	// Significance guard
	if totalTicks < 60 {
		msg := "fewer than 60 sampling ticks in range (the agent samples once per second); results are not statistically significant"
		resp.Warning = &msg
	}

	writeJSON(w, http.StatusOK, resp)
}

// ashDefaultFrom is the start of the last hour before a raw or top request's
// to, or before now when the request gives no to. Only the start is filled
// in: a request with no to stays open at the top, so a window stamped just
// ahead of this server's clock still counts.
func ashDefaultFrom(to *time.Time) *time.Time {
	end := time.Now().UTC()
	if to != nil {
		end = *to
	}
	from := end.Add(-time.Hour)
	return &from
}

// queryASHBuckets returns the stored rows unaggregated, newest first: every
// dimension, one row per window and key. A window that ticked with no sampled
// session is stored as a zero-count row carrying its ticks; it is left out of
// the rows, so it does not take a place under limit, and queryASHTicks sums
// its ticks instead.
func (a *AshAPI) queryASHBuckets(ctx context.Context, instanceID uuid.UUID, from, to *time.Time, database string, filters ashFilters, limit int) ([]ashBucket, int, error) {
	where, args := ashWhere(instanceID, from, to, database, filters)
	// One row past the limit is read, because only a row beyond it shows that
	// the answer was cut. A complete answer of exactly limit rows has none.
	query := fmt.Sprintf(`SELECT ts, samples, window_ticks, datname, wait_event_type, wait_event, state, queryid
		FROM %s WHERE %s AND samples > 0 ORDER BY ts DESC LIMIT %d`, filters.table(), where, limit+1)

	rows, err := a.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var buckets []ashBucket
	for rows.Next() {
		var bucket ashBucket
		var qid *int64
		if err := rows.Scan(&bucket.TS, &bucket.Samples, &bucket.Ticks, &bucket.Datname, &bucket.WaitEventType, &bucket.WaitEvent, &bucket.State, &qid); err != nil {
			return nil, 0, err
		}
		bucket.QueryID = formatQueryID(qid)
		bucket.AvgActiveSessions = avgActive(bucket.Samples, bucket.Ticks)
		buckets = append(buckets, bucket)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// A truncated answer counts the ticks of the windows it shows. The rows come
	// newest first, so its last shown row is the oldest, and the tick scan starts
	// there rather than at the start of the range, which keeps a dense filter
	// from reading the whole retained history on every request. The scan still
	// runs to the range end and drops the filters, so a filter that matches
	// sparsely over a long history scans the windows from that row to the end of
	// the range. A complete answer already read everything it matched, so it
	// counts the range it was asked for.
	truncated := len(buckets) > limit
	if truncated {
		buckets = buckets[:limit]
	}
	tickFrom := from
	if truncated {
		oldest := buckets[limit-1].TS
		tickFrom = &oldest
	}
	totalTicks, err := a.queryASHTicks(ctx, instanceID, tickFrom, to, filters.table())
	if err != nil {
		return nil, 0, err
	}
	return buckets, totalTicks, nil
}

// queryASHTicks counts the instance's sampling ticks over the range, every
// window once. The filters narrow the samples, never the ticks, so the
// significance guard reads them here. Summing the rows instead, as the
// buckets and groups did, reported zero ticks, and a false warning, whenever
// a filter or the database matched nothing.
//
// On the rollup a row is one key over an hour, so MAX(window_ticks) of an
// hour is the ticks of its busiest key: exact when one key (the idle row,
// say) was seen in every window of the hour, an undercount otherwise.
func (a *AshAPI) queryASHTicks(ctx context.Context, instanceID uuid.UUID, from, to *time.Time, table string) (int, error) {
	where, args := ashWhere(instanceID, from, to, "", ashFilters{})
	var ticks int
	err := a.pool.QueryRow(ctx, fmt.Sprintf(`SELECT COALESCE(SUM(t), 0)::int FROM (SELECT ts, MAX(window_ticks) AS t FROM %s WHERE %s GROUP BY ts) w`, table, where), args...).Scan(&ticks)
	return ticks, err
}

// ashFilters narrows the rows to one wait event type or wait event: the
// drill-down from a type to its events and from an event to its queries.
type ashFilters struct {
	waitEventType, waitEvent string
	// dims holds the text-dimension filters by column name; the value ashUnknown
	// matches empty. A column name is only ever one of ashDimColumns.
	dims map[string]string
	// source is the relation read, set to the rollup by ashRollup; empty is
	// metrics_ash.
	source string
}

func (f ashFilters) table() string {
	if f.source == "" {
		return "metrics_ash"
	}
	return f.source
}

// ashGroupColumns are the columns group_by may name, on /api/v1/ash and
// /api/v1/ash/compare.
var ashGroupColumns = map[string]bool{
	"wait_event_type":  true,
	"wait_event":       true,
	"state":            true,
	"queryid":          true,
	"datname":          true,
	"usename":          true,
	"client_addr":      true,
	"application_name": true,
	"service":          true,
	"endpoint":         true,
}

// ashDimColumns are the text dimensions a request may filter or group by.
var ashDimColumns = []string{"usename", "client_addr", "application_name", "service", "endpoint"}

// ashUnknown in a dimension filter selects the samples whose value is empty.
const ashUnknown = "-"

func ashFiltersFrom(q url.Values) ashFilters {
	f := ashFilters{waitEventType: q.Get("wait_event_type"), waitEvent: q.Get("wait_event")}
	for _, col := range ashDimColumns {
		if v := q.Get(col); v != "" {
			if f.dims == nil {
				f.dims = make(map[string]string, len(ashDimColumns))
			}
			f.dims[col] = v
		}
	}
	return f
}

func ashWhere(instanceID uuid.UUID, from, to *time.Time, database string, filters ashFilters) (string, []any) {
	frags := []string{"instance_id = $1"}
	args := []any{instanceID}
	add := func(frag string, arg any) {
		args = append(args, arg)
		frags = append(frags, fmt.Sprintf(frag, len(args)))
	}
	if from != nil {
		add("ts >= $%d", *from)
	}
	if to != nil {
		add("ts < $%d", *to)
	}
	if database != "" {
		add("datname = $%d", database)
	}
	if filters.waitEventType != "" {
		add("wait_event_type = $%d", filters.waitEventType)
	}
	if filters.waitEvent != "" {
		add("wait_event = $%d", filters.waitEvent)
	}
	for _, col := range ashDimColumns {
		v, ok := filters.dims[col]
		if !ok {
			continue
		}
		if v == ashUnknown {
			v = ""
		}
		add(col+" = $%d", v)
	}
	return strings.Join(frags, " AND "), args
}

const (
	// ashWindowSeconds is the agent's aggregation window, the finest
	// resolution the stored rows have.
	ashWindowSeconds = 10
	// ashMaxPoints bounds the time buckets of a grouped answer, whatever the
	// range.
	ashMaxPoints = 180
	// ashMaxGroups bounds the distinct groups of a grouped answer; the
	// smaller ones are folded into one "other" group, so the total is kept.
	ashMaxGroups = 24
	ashOther     = "other"
)

// ashResolution is the time bucket, a multiple of the agent's window, that
// fits the range into ashMaxPoints buckets.
func ashResolution(from, to time.Time) int {
	span := int(math.Ceil(to.Sub(from).Seconds() / ashMaxPoints))
	if span <= ashWindowSeconds {
		return ashWindowSeconds
	}
	return (span + ashWindowSeconds - 1) / ashWindowSeconds * ashWindowSeconds
}

// queryASHGrouped aggregates the range into time buckets of resolution
// seconds, one row per bucket and group.
//
// group_by used to aggregate nothing: it selected the requested columns from
// the raw rows, newest first, cut at limit. Each window came back once per
// stored key, the chart kept whichever of them it read last, and the limit
// cut the range to its newest minutes. The requested columns were not even
// filled in: each was copied out of its scan variable before the scan ran,
// so every row read as CPU. And ticks were summed per row, so every key
// counted its window's ticks again, understating the average active sessions
// and hiding the significance warning.
//
// ticks is now the instance's sampling ticks in the bucket: every window
// counted once, from every row of the instance, whatever the filters, so the
// average active sessions of a group is its share of the instance's time. An
// idle window has a zero-count row with no group to show: its ticks join the
// bucket, but the row is not a group; the returned spans tell such a bucket
// from one the agent never sampled. Groups beyond the largest ones are
// folded into "other" so the stacked total is conserved; filter values are
// echoed on every row, so a drill-down can tell which type or event it is
// looking at. Grouped by wait event without its type, each row still names
// the event's type, so the console can group the events by type.
func (a *AshAPI) queryASHGrouped(ctx context.Context, instanceID uuid.UUID, from, to time.Time, resolution int, database string, filters ashFilters, groupByCols []string, limit int) ([]ashBucket, []ashSpan, int, error) {
	where, args := ashWhere(instanceID, &from, &to, database, filters)
	res := time.Duration(resolution) * time.Second
	args = append(args, res, from, to)
	resArg, fromArg, toArg := len(args)-2, len(args)-1, len(args)
	cols := strings.Join(groupByCols, ", ")
	gcols := "g." + strings.Join(groupByCols, ", g.")
	carryType := slices.Contains(groupByCols, "wait_event") && !slices.Contains(groupByCols, "wait_event_type")
	selectCols := cols
	if carryType {
		// An event name belongs to one type; MIN only picks it without
		// splitting the group should a name ever repeat across types.
		selectCols += ", MIN(wait_event_type) AS wait_event_type"
		gcols += ", g.wait_event_type"
	}
	query := fmt.Sprintf(`
WITH ticks AS (
  SELECT bucket, SUM(t)::int AS ticks
    FROM (SELECT time_bucket($%[1]d::interval, ts) AS bucket, ts, MAX(window_ticks) AS t
            FROM %[8]s
           WHERE instance_id = $1 AND ts >= $%[2]d AND ts < $%[3]d
           GROUP BY 1, 2) w
   GROUP BY bucket
)
SELECT g.bucket, g.samples, t.ticks, %[4]s
  FROM (SELECT time_bucket($%[1]d::interval, ts) AS bucket, %[7]s, SUM(samples)::int AS samples
          FROM %[8]s
         WHERE %[6]s
         GROUP BY 1, %[5]s) g
  JOIN ticks t ON t.bucket = g.bucket
 ORDER BY g.bucket`, resArg, fromArg, toArg, gcols, cols, where, selectCols, filters.table())

	rows, err := a.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, nil, 0, err
	}
	defer rows.Close()

	var raw []ashBucket
	sampledBuckets := make(map[time.Time]struct{})
	for rows.Next() {
		var b ashBucket
		dests := []any{&b.TS, &b.Samples, &b.Ticks}
		var qid *int64
		for _, col := range groupByCols {
			switch col {
			case "datname":
				dests = append(dests, &b.Datname)
			case "wait_event_type":
				dests = append(dests, &b.WaitEventType)
			case "wait_event":
				dests = append(dests, &b.WaitEvent)
			case "state":
				dests = append(dests, &b.State)
			case "queryid":
				dests = append(dests, &qid)
			case "usename":
				b.Usename = new(string)
				dests = append(dests, b.Usename)
			case "client_addr":
				b.ClientAddr = new(string)
				dests = append(dests, b.ClientAddr)
			case "application_name":
				b.ApplicationName = new(string)
				dests = append(dests, b.ApplicationName)
			case "service":
				b.Service = new(string)
				dests = append(dests, b.Service)
			case "endpoint":
				b.Endpoint = new(string)
				dests = append(dests, b.Endpoint)
			}
		}
		if carryType {
			dests = append(dests, &b.WaitEventType)
		}
		if err := rows.Scan(dests...); err != nil {
			return nil, nil, 0, err
		}
		b.QueryID = formatQueryID(qid)
		if b.Samples == 0 {
			continue
		}
		sampledBuckets[b.TS] = struct{}{}
		raw = append(raw, b)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, 0, err
	}

	buckets := foldASHGroups(raw, groupByCols, len(sampledBuckets), limit)
	for i := range buckets {
		if filters.waitEventType != "" {
			buckets[i].WaitEventType = filters.waitEventType
		}
		if filters.waitEvent != "" {
			buckets[i].WaitEvent = filters.waitEvent
		}
		echoASHDims(&buckets[i], filters)
		buckets[i].AvgActiveSessions = avgActive(buckets[i].Samples, buckets[i].Ticks)
	}
	sampled, totalTicks, err := a.queryASHSampled(ctx, instanceID, from, to, res, filters.table())
	if err != nil {
		return nil, nil, 0, err
	}
	return buckets, sampled, totalTicks, nil
}

// queryASHSampled returns the runs of buckets the agent sampled in, idle ones
// included, and the instance's sampling ticks over the range (queryASHTicks).
func (a *AshAPI) queryASHSampled(ctx context.Context, instanceID uuid.UUID, from, to time.Time, res time.Duration, table string) ([]ashSpan, int, error) {
	rows, err := a.pool.Query(ctx, fmt.Sprintf(`
SELECT time_bucket($4::interval, ts) AS bucket, SUM(t)::int
  FROM (SELECT ts, MAX(window_ticks) AS t FROM %s WHERE instance_id = $1 AND ts >= $2 AND ts < $3 GROUP BY ts) w
 GROUP BY bucket
 ORDER BY bucket`, table), instanceID, from, to, res)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var spans []ashSpan
	total := 0
	for rows.Next() {
		var ts time.Time
		var ticks int
		if err := rows.Scan(&ts, &ticks); err != nil {
			return nil, 0, err
		}
		if ticks == 0 {
			continue
		}
		total += ticks
		if n := len(spans); n > 0 && spans[n-1].To.Equal(ts) {
			spans[n-1].To = ts.Add(res)
			continue
		}
		spans = append(spans, ashSpan{From: ts, To: ts.Add(res)})
	}
	return spans, total, rows.Err()
}

// foldASHGroups keeps the largest groups (by samples over the range) and
// folds the others into one "other" group per bucket. The number kept is
// ashMaxGroups, fewer when limit rows could not hold them for every bucket.
// A group that already reads as "other" (a NULL queryid, a value named
// other) is folded too, so no bucket carries "other" twice.
func foldASHGroups(rows []ashBucket, groupByCols []string, nBuckets, limit int) []ashBucket {
	keyOf := func(b ashBucket) string {
		qid := ""
		if b.QueryID != nil {
			qid = *b.QueryID
		}
		return strings.Join([]string{b.Datname, b.WaitEventType, b.WaitEvent, b.State, qid, deref(b.Usename), deref(b.ClientAddr), deref(b.ApplicationName), deref(b.Service), deref(b.Endpoint)}, "\x00")
	}
	var template ashBucket
	for _, col := range groupByCols {
		switch col {
		case "datname":
			template.Datname = ashOther
		case "wait_event_type":
			template.WaitEventType = ashOther
		case "wait_event":
			template.WaitEvent = ashOther
		case "state":
			template.State = ashOther
		case "usename":
			template.Usename = ptr(ashOther)
		case "client_addr":
			template.ClientAddr = ptr(ashOther)
		case "application_name":
			template.ApplicationName = ptr(ashOther)
		case "service":
			template.Service = ptr(ashOther)
		case "endpoint":
			template.Endpoint = ptr(ashOther)
		}
	}
	otherKey := keyOf(template)

	totals := make(map[string]int)
	for _, b := range rows {
		totals[keyOf(b)] += b.Samples
	}
	keep := ashMaxGroups
	if nBuckets > 0 {
		if fit := limit/nBuckets - 1; fit < keep {
			keep = max(fit, 1)
		}
	}
	if len(totals) <= keep+1 {
		return rows
	}
	keys := make([]string, 0, len(totals))
	for k := range totals {
		if k != otherKey {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if totals[keys[i]] != totals[keys[j]] {
			return totals[keys[i]] > totals[keys[j]]
		}
		return keys[i] < keys[j]
	})
	kept := make(map[string]struct{}, keep)
	for _, k := range keys[:min(keep, len(keys))] {
		kept[k] = struct{}{}
	}
	var out []ashBucket
	other := make(map[time.Time]int) // bucket -> index of its "other" row in out
	for _, b := range rows {
		if _, ok := kept[keyOf(b)]; ok {
			out = append(out, b)
			continue
		}
		if i, ok := other[b.TS]; ok {
			out[i].Samples += b.Samples
			continue
		}
		folded := template
		folded.TS, folded.Samples, folded.Ticks = b.TS, b.Samples, b.Ticks
		other[b.TS] = len(out)
		out = append(out, folded)
	}
	return out
}

// echoASHDims names the filtered dimension values on a grouped row, as the
// wait event filters are echoed, so a drill-down can tell where it is.
func echoASHDims(b *ashBucket, filters ashFilters) {
	for col, v := range filters.dims {
		if v == ashUnknown {
			v = ""
		}
		switch col {
		case "usename":
			b.Usename = ptr(v)
		case "client_addr":
			b.ClientAddr = ptr(v)
		case "application_name":
			b.ApplicationName = ptr(v)
		case "service":
			b.Service = ptr(v)
		case "endpoint":
			b.Endpoint = ptr(v)
		}
	}
}

func ptr(s string) *string { return &s }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func avgActive(samples, ticks int) *float64 {
	if ticks <= 0 {
		return nil
	}
	avg := float64(samples) / float64(ticks)
	return &avg
}

// ----- /api/v1/ash/top -----

func (a *AshAPI) handleASHTop(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	instanceIDStr := q.Get("instance_id")
	fromStr := q.Get("from")
	toStr := q.Get("to")
	database := q.Get("database")
	limitStr := q.Get("limit")
	// The drill-down filters, so the queries listed under a wait event are
	// the ones seen in it: the list used to rank every query of the range
	// whatever wait event the chart above had narrowed to.
	filters := ashFiltersFrom(q)

	if instanceIDStr == "" {
		writeError(w, http.StatusBadRequest, "missing instance_id", "query param instance_id is required")
		return
	}

	iid, err := uuid.Parse(instanceIDStr)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid instance_id", err.Error())
		return
	}

	limit, err := parseLimitParam(limitStr, 20, 1000)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid limit", err.Error())
		return
	}

	var fromPtr, toPtr *time.Time
	if fromStr != "" {
		t, perr := parseTimeParam(fromStr)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid from", perr.Error())
			return
		}
		fromPtr = &t
	}
	if toStr != "" {
		t, perr := parseTimeParam(toStr)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid to", perr.Error())
			return
		}
		toPtr = &t
	}
	if fromPtr != nil && toPtr != nil && !fromPtr.Before(*toPtr) {
		writeError(w, http.StatusBadRequest, "invalid range", "from must be before to")
		return
	}

	if a.pool == nil {
		resp := ashTopResponse{
			Entries:           []ashTopEntry{},
			ResolutionSeconds: 1,
			Statistical:       true,
			Resolution:        resolutionRaw,
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	ctx := r.Context()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if fromPtr == nil {
		fromPtr = ashDefaultFrom(toPtr)
	}
	rollup, ok := a.ashRollup(w, r, *fromPtr, nil, &filters)
	if !ok {
		return
	}
	if rollup {
		start := fromPtr.Truncate(time.Hour)
		fromPtr = &start
	}
	entries, totalTicks, err := a.queryASHTop(ctx, iid, fromPtr, toPtr, database, filters, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "query failed", err.Error())
		return
	}

	resp := ashTopResponse{
		Entries:           entries,
		ResolutionSeconds: 1,
		Statistical:       true,
		Resolution:        resolutionOf(rollup),
	}
	if rollup {
		resp.ResolutionSeconds = 3600
	}

	if totalTicks < 60 {
		msg := "fewer than 60 sampling ticks in range (the agent samples once per second); results are not statistically significant"
		resp.Warning = &msg
	}

	writeJSON(w, http.StatusOK, resp)
}

// ashTopTextSQL is the newest text of a top entry's queryid in its cluster. The
// primary key leads with datname, which the join never binds, so each entry
// scanned the cluster's whole text table. query_texts_cluster_queryid_idx
// serves the join on the cluster and the queryid.
const ashTopTextSQL = `(SELECT q.query_text FROM query_texts q WHERE q.tenant_id = 'default' AND q.cluster_id = top.cluster_id AND q.queryid = top.queryid ORDER BY q.last_seen DESC LIMIT 1)`

// queryASHTop ranks the queries by samples over the range.
//
// The text used to be joined from query_texts row by row: that table keeps
// one row per PostgreSQL major, so a queryid seen before and after an upgrade
// counted its samples twice. ticks was summed over each query's rows, once
// per wait event and state the query was seen in, which understated its
// average active sessions; it is the instance's sampling ticks over the
// range, every window counted once, the same denominator for every query.
// The filters narrow the samples, not the ticks, as they do for group_by.
func (a *AshAPI) queryASHTop(ctx context.Context, instanceID uuid.UUID, from, to *time.Time, database string, filters ashFilters, limit int) ([]ashTopEntry, int, error) {
	where, args := ashWhere(instanceID, from, to, database, filters)
	tickWhere, _ := ashWhere(instanceID, from, to, "", ashFilters{})
	args = append(args, limit)
	query := fmt.Sprintf(`
WITH ticks AS (
  SELECT COALESCE(SUM(t), 0)::int AS ticks
    FROM (SELECT ts, MAX(window_ticks) AS t FROM %[1]s WHERE %[2]s GROUP BY ts) w
), top AS (
  SELECT queryid, MIN(cluster_id) AS cluster_id, SUM(samples)::int AS samples
    FROM %[1]s
   WHERE %[3]s AND queryid IS NOT NULL
   GROUP BY queryid
   ORDER BY SUM(samples) DESC, queryid
   LIMIT $%[4]d
)
SELECT top.queryid,
       COALESCE(%[5]s, ''),
       top.samples, ticks.ticks
  FROM top CROSS JOIN ticks
 ORDER BY top.samples DESC, top.queryid`, filters.table(), tickWhere, where, len(args), ashTopTextSQL)

	rows, err := a.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	entries := []ashTopEntry{}
	for rows.Next() {
		var qid int64
		var entry ashTopEntry
		if err := rows.Scan(&qid, &entry.QueryText, &entry.Samples, &entry.Ticks); err != nil {
			return nil, 0, err
		}
		entry.QueryID = strconv.FormatInt(qid, 10)
		entry.AvgActive = avgActive(entry.Samples, entry.Ticks)
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// The ticks CTE above is the range's total, so every entry already carries
	// it. Only an empty answer, which has no entry to read it from, counts it
	// apart.
	if len(entries) > 0 {
		return entries, entries[0].Ticks, nil
	}
	totalTicks, err := a.queryASHTicks(ctx, instanceID, from, to, filters.table())
	if err != nil {
		return nil, 0, err
	}
	return entries, totalTicks, nil
}

func formatQueryID(qid *int64) *string {
	if qid == nil {
		return nil
	}
	value := strconv.FormatInt(*qid, 10)
	return &value
}
