package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/manprint/pglens/internal/alert"
	"github.com/manprint/pglens/internal/i18n"
	"github.com/manprint/pglens/internal/pgtype"
	"github.com/manprint/pglens/internal/store"
)

// AlertAPI exposes the alert catalogue and the operator-managed alert state.
type AlertAPI struct {
	pool  dbPool
	store alert.Store
}

func NewAlertAPI(pool *pgxpool.Pool, store alert.Store) *AlertAPI {
	return &AlertAPI{pool: asDBPool(pool), store: store}
}

func newAlertAPIForTest(pool dbPool, store alert.Store) *AlertAPI {
	return &AlertAPI{pool: pool, store: store}
}

func (a *AlertAPI) RegisterRoutes(r chi.Router) {
	r.Get("/api/v1/alerts", a.listAlerts)
	r.Get("/api/v1/alerts/{alert_key}", a.alertDetail)
	r.Get("/api/v1/alert-rules", a.listRules)
	r.Put("/api/v1/alert-rules/{rule_id}", a.updateRule)
	r.Get("/api/v1/silences", a.listSilences)
	r.Post("/api/v1/silences", a.createSilence)
	r.Delete("/api/v1/silences/{id}", a.deleteSilence)
}

type alertJSON struct {
	Key        string            `json:"alert_key"`
	RuleID     string            `json:"rule_id"`
	Severity   alert.Severity    `json:"severity"`
	State      alert.State       `json:"state"`
	ClusterID  *string           `json:"cluster_id"`
	InstanceID *string           `json:"instance_id"`
	Datname    string            `json:"datname"`
	Labels     map[string]string `json:"labels"`
	Value      float64           `json:"value"`
	Summary    string            `json:"summary"`
	StartedAt  time.Time         `json:"started_at"`
	LastEvalAt time.Time         `json:"last_eval_at"`
	ResolvedAt *time.Time        `json:"resolved_at"`
	Suppressed bool              `json:"suppressed"`
}

type alertRuleJSON struct {
	ID         string         `json:"id"`
	Severity   alert.Severity `json:"severity"`
	Scope      alert.Scope    `json:"scope"`
	Needs      []string       `json:"needs"`
	MinTier    string         `json:"min_tier"`
	Enabled    bool           `json:"enabled"`
	Threshold  float64        `json:"threshold"`
	ForSeconds int            `json:"for_seconds"`
}

func renderAlertRule(v alert.Rule) alertRuleJSON {
	needs := make([]string, 0, 1)
	if v.Metric != "" {
		needs = append(needs, v.Metric)
	}
	if v.EventType != "" {
		needs = append(needs, v.EventType)
	}
	return alertRuleJSON{
		ID:         v.ID,
		Severity:   v.Severity,
		Scope:      v.Scope,
		Needs:      needs,
		MinTier:    "T" + strconv.Itoa(int(v.Tier)),
		Enabled:    v.Enabled,
		Threshold:  v.Threshold,
		ForSeconds: int(v.For / time.Second),
	}
}

// renderAlert is an alert as the API answers it. With a locale the summary is the
// catalog title of its rule; an operator's own rule keeps the text it has.
func renderAlert(v alert.Alert, locale string) alertJSON {
	o := alertJSON{Key: v.Key, RuleID: v.RuleID, Severity: v.Severity, State: v.State, Datname: v.Datname, Labels: v.Labels, Value: v.Value, Summary: v.Summary, StartedAt: v.StartedAt, LastEvalAt: v.LastEvalAt, ResolvedAt: v.ResolvedAt, Suppressed: v.Suppressed}
	if key := "rule." + v.RuleID + ".title"; locale != "" && i18n.Has(key) {
		o.Summary = i18n.T(locale, key, nil)
	}
	// The spec makes labels a required object, and a nil map encodes as null.
	// Rows written while the store still stored a nil map come back as nil, so
	// the empty object is filled in here rather than only on write.
	if o.Labels == nil {
		o.Labels = map[string]string{}
	}
	// The column holds the uint64 system identifier's bit pattern: render it
	// unsigned, like every other endpoint (ClusterId in the spec). It was
	// rendered signed, so an identifier above 2^63 did not match its cluster.
	if v.ClusterID != nil {
		s := store.FromDB(*v.ClusterID).String()
		o.ClusterID = &s
	}
	if v.InstanceID != nil {
		s := v.InstanceID.String()
		o.InstanceID = &s
	}
	return o
}

// activeSilencesSQL leads with the tenant because silences_window_idx does: the
// tenant is constant, but without it the window index cannot seek before
// PostgreSQL 18, and every list and detail call read the whole table.
const activeSilencesSQL = `SELECT silence_id,matchers,reason,starts_at,ends_at FROM silences WHERE tenant_id='default' AND starts_at <= now() AND ends_at > now()`

func (a *AlertAPI) activeSilences(ctx context.Context) ([]alert.Silence, error) {
	if a.pool == nil {
		return nil, nil
	}
	rows, err := a.pool.Query(ctx, activeSilencesSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []alert.Silence
	for rows.Next() {
		var s alert.Silence
		var raw []byte
		if err := rows.Scan(&s.ID, &raw, &s.Reason, &s.StartsAt, &s.EndsAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &s.Matchers); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (a *AlertAPI) listAlerts(w http.ResponseWriter, r *http.Request) {
	if a.store == nil {
		writeError(w, http.StatusServiceUnavailable, "alerts unavailable", "alert store is not configured")
		return
	}
	f := alert.Filter{State: alert.State(r.URL.Query().Get("state")), Severity: alert.Severity(r.URL.Query().Get("severity")), RuleID: r.URL.Query().Get("rule_id")}
	// Without a state the store answers every active alert, pending and firing.
	// A pending filter matched nothing, because the engine does not persist
	// pending episodes yet.
	if state := r.URL.Query().Get("state"); state == "all" {
		f.State = ""
		f.IncludeResolved = true
	}
	// The history of resolved alerts grows without bound, so the row cap is
	// applied in the query rather than after reading every row.
	f.Limit = 501
	if f.State != "" && f.State != alert.StatePending && f.State != alert.StateFiring && f.State != alert.StateResolved {
		writeError(w, http.StatusBadRequest, "invalid state", "state must be pending, firing, resolved, or all")
		return
	}
	if v := r.URL.Query().Get("cluster_id"); v != "" {
		cid, err := pgtype.ParseClusterID(v)
		if err != nil {
			writeError(w, 400, "invalid cluster_id", err.Error())
			return
		}
		n := store.ToDB(cid)
		f.ClusterID = &n
	}
	// The store compares instance_id with a uuid column, so a value that is
	// not a uuid must be refused here, not reach the query as a 500.
	if v := r.URL.Query().Get("instance_id"); v != "" {
		iid, err := uuid.Parse(v)
		if err != nil {
			writeError(w, 400, "invalid instance_id", err.Error())
			return
		}
		f.InstanceID = iid.String()
	}
	rows, err := a.store.Active(r.Context(), f)
	if err != nil {
		writeError(w, 500, "alert query failed", err.Error())
		return
	}
	silences, err := a.activeSilences(r.Context())
	if err != nil {
		writeError(w, 500, "silence query failed", err.Error())
		return
	}
	if len(rows) > 500 {
		// A client that reads a full page as the whole set would miss the rows
		// past it, so the header says the listing was cut short.
		w.Header().Set("X-Result-Truncated", "true")
		rows = rows[:500]
	}
	out := make([]alertJSON, 0, len(rows))
	for _, v := range rows {
		v.Suppressed = alert.FirstMatch(silences, v, time.Now()) != nil
		out = append(out, renderAlert(v, requestLocale(r)))
	}
	writeJSON(w, 200, out)
}

func (a *AlertAPI) listRules(w http.ResponseWriter, r *http.Request) {
	if a.store == nil {
		writeError(w, 503, "alert store unavailable", "")
		return
	}
	stored, err := a.store.Rules(r.Context())
	if err != nil {
		writeError(w, 500, "rule query failed", err.Error())
		return
	}
	all := append(alert.Builtin(), stored...)
	out := make([]alertRuleJSON, 0, len(all))
	for _, v := range all {
		out = append(out, renderAlertRule(v))
	}
	writeJSON(w, 200, out)
}

type ruleUpdate struct {
	Enabled    *bool           `json:"enabled"`
	Severity   *alert.Severity `json:"severity"`
	Threshold  *float64        `json:"threshold"`
	ForSeconds *int            `json:"for_seconds"`
}

func (a *AlertAPI) updateRule(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "rule_id")
	for _, v := range alert.Builtin() {
		if v.ID == id {
			writeError(w, 409, "tier 0 rule cannot be changed", id)
			return
		}
	}
	var in ruleUpdate
	if !decodeJSONBody(w, r, &in) {
		return
	}
	if in.Severity != nil && *in.Severity != "critical" && *in.Severity != "warning" && *in.Severity != "info" {
		writeError(w, 400, "invalid rule", "unknown severity")
		return
	}
	if in.ForSeconds != nil && *in.ForSeconds < 0 {
		writeError(w, 400, "invalid rule", "for_seconds must be non-negative")
		return
	}
	if a.pool == nil {
		writeError(w, 503, "alert store unavailable", "")
		return
	}
	// One statement reads and writes the row. COALESCE keeps every column the
	// body left out, and a request that waits on the row lock re-evaluates the
	// SET list against the version the other edit committed. Reading the row
	// first and writing every column back let a concurrent edit to another
	// field revert.
	var enabled bool
	var severity alert.Severity
	var threshold *float64
	var seconds int
	row := a.pool.QueryRow(r.Context(), `UPDATE alert_rules SET enabled=COALESCE($1::boolean,enabled),severity=COALESCE($2::text,severity),threshold=COALESCE($3::double precision,threshold),for_seconds=COALESCE($4::integer,for_seconds),updated_at=now() WHERE rule_id=$5 RETURNING enabled,severity,threshold,for_seconds`, in.Enabled, in.Severity, in.Threshold, in.ForSeconds, id)
	if err := row.Scan(&enabled, &severity, &threshold, &seconds); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "rule not found", id)
		} else {
			writeError(w, 500, "rule update failed", err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]any{"rule_id": id, "enabled": enabled, "severity": severity, "threshold": threshold, "for_seconds": seconds})
}

type silenceJSON struct {
	ID       uuid.UUID       `json:"silence_id"`
	Matchers []alert.Matcher `json:"matchers"`
	Reason   string          `json:"reason"`
	StartsAt time.Time       `json:"starts_at"`
	EndsAt   time.Time       `json:"ends_at"`
}

func (a *AlertAPI) listSilences(w http.ResponseWriter, r *http.Request) {
	if a.pool == nil {
		writeError(w, 503, "alert store unavailable", "")
		return
	}
	all := r.URL.Query().Get("all") == "true"
	q := `SELECT silence_id,matchers,reason,starts_at,ends_at FROM silences WHERE tenant_id='default'`
	if !all {
		q += ` AND starts_at <= now() AND ends_at > now()`
	}
	// The history of silences has no bound either, so the full listing is capped
	// as the alert listing is: one row past the cap tells whether it was cut.
	// The cap keeps the latest ending rows, so the active and future silences
	// are never the ones cut; the rows are put back in ending order below.
	if all {
		q += ` ORDER BY ends_at DESC LIMIT 501`
	} else {
		q += ` ORDER BY ends_at`
	}
	rows, err := a.pool.Query(r.Context(), q)
	if err != nil {
		writeError(w, 500, "silence query failed", err.Error())
		return
	}
	defer rows.Close()
	out := []silenceJSON{}
	for rows.Next() {
		var s silenceJSON
		var raw []byte
		if err := rows.Scan(&s.ID, &raw, &s.Reason, &s.StartsAt, &s.EndsAt); err != nil {
			writeError(w, 500, "silence decode failed", err.Error())
			return
		}
		if err := json.Unmarshal(raw, &s.Matchers); err != nil {
			writeError(w, 500, "silence decode failed", err.Error())
			return
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		writeError(w, 500, "silence query failed", err.Error())
		return
	}
	if all {
		if len(out) > 500 {
			w.Header().Set("X-Result-Truncated", "true")
			out = out[:500]
		}
		slices.Reverse(out)
	}
	writeJSON(w, 200, out)
}
func (a *AlertAPI) createSilence(w http.ResponseWriter, r *http.Request) {
	var s silenceJSON
	if !decodeJSONBody(w, r, &s) {
		return
	}
	if s.ID == uuid.Nil {
		s.ID = uuid.New()
	}
	z := alert.Silence{ID: s.ID, Matchers: s.Matchers, Reason: s.Reason, StartsAt: s.StartsAt, EndsAt: s.EndsAt}
	if err := z.Validate(); err != nil {
		writeError(w, 400, "invalid silence", err.Error())
		return
	}
	if a.pool == nil {
		writeError(w, 503, "alert store unavailable", "")
		return
	}
	raw, _ := json.Marshal(s.Matchers)
	if _, err := a.pool.Exec(r.Context(), `INSERT INTO silences (silence_id,matchers,reason,starts_at,ends_at) VALUES ($1,$2,$3,$4,$5)`, s.ID, raw, s.Reason, s.StartsAt, s.EndsAt); err != nil {
		// The silence id is the row's primary key. A second create with the
		// same id is a conflict the client can resolve, not a server failure.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, 409, "silence id already exists", s.ID.String())
			return
		}
		writeError(w, 500, "silence create failed", err.Error())
		return
	}
	writeJSON(w, 201, s)
}
func (a *AlertAPI) deleteSilence(w http.ResponseWriter, r *http.Request) {
	if a.pool == nil {
		writeError(w, 503, "alert store unavailable", "")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, 400, "invalid silence id", err.Error())
		return
	}
	// Ending a silence that has not started at now() would put ends_at before
	// starts_at. Such a silence ends at its own start instead, which keeps the
	// row ordered and inactive. An active silence ends now, and an expired one
	// keeps the end it had, so a delete never moves the silence's history.
	tag, err := a.pool.Exec(r.Context(), `UPDATE silences SET ends_at = CASE WHEN starts_at > now() THEN starts_at ELSE LEAST(ends_at, now()) END WHERE silence_id=$1`, id)
	if err != nil {
		writeError(w, 500, "silence delete failed", err.Error())
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, 404, "silence not found", id.String())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// alertDetailSQL leads with the tenant so the primary key (tenant_id, alert_key,
// started_at) serves the lookup on every PostgreSQL major. Without it, PostgreSQL
// 15 to 17 cannot seek on alert_key alone and read the whole alerts table.
const alertDetailSQL = `SELECT alert_key,rule_id,severity,state,cluster_id,instance_id,datname,labels,value,summary,started_at,last_eval_at,resolved_at FROM alerts WHERE tenant_id='default' AND alert_key=$1 ORDER BY started_at DESC LIMIT 1`

func (a *AlertAPI) alertDetail(w http.ResponseWriter, r *http.Request) {
	if a.pool == nil {
		writeError(w, 503, "alert store unavailable", "")
		return
	}
	key := chi.URLParam(r, "alert_key")
	// Keys contain '/' separators, so the client sends one percent-encoded path
	// segment. chi routes on the escaped path and hands the segment back still
	// encoded, which matched no row and 404ed every alert. Decode it once, and
	// only when the escaped path was routed: without RawPath chi already used
	// the decoded path, and decoding again would corrupt a key with a literal '%'.
	if r.URL.RawPath != "" {
		decoded, err := url.PathUnescape(key)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid alert key", err.Error())
			return
		}
		key = decoded
	}
	var v alert.Alert
	var raw []byte
	var cluster *int64
	var iid *uuid.UUID
	err := a.pool.QueryRow(r.Context(), alertDetailSQL, key).Scan(&v.Key, &v.RuleID, &v.Severity, &v.State, &cluster, &iid, &v.Datname, &raw, &v.Value, &v.Summary, &v.StartedAt, &v.LastEvalAt, &v.ResolvedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "alert not found", key)
		return
	}
	if err != nil {
		writeError(w, 500, "alert query failed", err.Error())
		return
	}
	v.ClusterID = cluster
	v.InstanceID = iid
	if err := json.Unmarshal(raw, &v.Labels); err != nil {
		writeError(w, 500, "alert decode failed", err.Error())
		return
	}
	silences, err := a.activeSilences(r.Context())
	if err != nil {
		writeError(w, 500, "silence query failed", err.Error())
		return
	}
	v.Suppressed = alert.FirstMatch(silences, v, time.Now()) != nil
	writeJSON(w, 200, renderAlert(v, requestLocale(r)))
}
