package advisor

import (
	"strings"
	"testing"
	"time"

	"github.com/manprint/pglens/internal/pgtype"
	"github.com/stretchr/testify/require"
)

func ruleByID(t *testing.T, id string) Rule {
	t.Helper()
	for _, r := range All() {
		if r.ID() == id {
			return r
		}
	}
	t.Fatalf("rule %s is not registered", id)
	return nil
}

func statementSnapshot(q StatementStat) *Snapshot {
	return &Snapshot{Statements: []StatementStat{q}, Metrics: map[string]map[string]float64{}, Settings: map[string]string{"work_mem_bytes": "64"}}
}

func TestRule_query_slow_mean_FiresWhenAboveThreshold(t *testing.T) {
	assertRuleContract(t, ruleByID(t, "query.slow_mean"), statementSnapshot(StatementStat{QueryID: 1, Calls: 10, MeanExecTimeMs: 501}))
}
func TestRule_query_slow_mean_QuietWhenBelow(t *testing.T) {
	require.Empty(t, ruleByID(t, "query.slow_mean").Evaluate(statementSnapshot(StatementStat{Calls: 10, MeanExecTimeMs: 500})))
}
func TestRule_query_total_time_share_FiresWhenAboveThreshold(t *testing.T) {
	s := &Snapshot{Statements: []StatementStat{{QueryID: 1, TotalExecTimeMs: 46000}, {QueryID: 2, TotalExecTimeMs: 54000}}}
	assertRuleContract(t, ruleByID(t, "query.total_time_share"), s)
}

// An idle instance: 36 calls of 208 ms are 30.5% of the total, but 7.5 s of a
// 15-minute window is not a budget worth a warning.
func TestRule_query_total_time_share_QuietWhenIdle(t *testing.T) {
	s := &Snapshot{Statements: []StatementStat{{QueryID: 1, Calls: 36, TotalExecTimeMs: 7500}, {QueryID: 2, TotalExecTimeMs: 17100}}}
	require.Empty(t, ruleByID(t, "query.total_time_share").Evaluate(s))
	s.Statements[0].TotalExecTimeMs = 45000
	s.Statements[1].TotalExecTimeMs = 100000
	// Both statements now take at least 45 s and more than 30% of the total.
	require.Len(t, ruleByID(t, "query.total_time_share").Evaluate(s), 2)
}
func TestRule_query_total_time_share_QuietWhenBelow(t *testing.T) {
	s := &Snapshot{Statements: []StatementStat{{TotalExecTimeMs: 25}, {TotalExecTimeMs: 25}, {TotalExecTimeMs: 25}, {TotalExecTimeMs: 25}}}
	require.Empty(t, ruleByID(t, "query.total_time_share").Evaluate(s))
}
func TestRule_query_regression_FiresWhenAboveThreshold(t *testing.T) {
	s := statementSnapshot(StatementStat{QueryID: 1, Calls: 5, MeanExecTimeMs: 301})
	s.Baseline = &Baseline{MeanExecTimeByQueryID: map[int64]float64{1: 100}}
	assertRuleContract(t, ruleByID(t, "query.regression"), s)
}
func TestRule_query_regression_QuietWhenBelow(t *testing.T) {
	s := statementSnapshot(StatementStat{QueryID: 1, Calls: 5, MeanExecTimeMs: 299})
	s.Baseline = &Baseline{MeanExecTimeByQueryID: map[int64]float64{1: 100}}
	require.Empty(t, ruleByID(t, "query.regression").Evaluate(s))
}

// Two executions after a load peak, the table read back from disk: 12.5 s
// and 1.4 s against a 172 ms median. Not a plan regression.
func TestRule_query_regression_QuietWithFewCalls(t *testing.T) {
	s := statementSnapshot(StatementStat{QueryID: 1, Calls: 2, MeanExecTimeMs: 6947.8})
	s.Baseline = &Baseline{MeanExecTimeByQueryID: map[int64]float64{1: 172.4}}
	require.Empty(t, ruleByID(t, "query.regression").Evaluate(s))
	s.Statements[0].Calls = 5
	f := ruleByID(t, "query.regression").Evaluate(s)
	require.Len(t, f, 1)
	require.Equal(t, float64(5), f[0].Evidence["calls"])
}
func TestRule_query_regression_DegradesWithoutBaseline(t *testing.T) {
	f := ruleByID(t, "query.regression").Evaluate(statementSnapshot(StatementStat{QueryID: 1}))
	require.Len(t, f, 1)
	require.Equal(t, StateDegraded, f[0].State)
	assertRuleContract(t, ruleByID(t, "query.regression"), statementSnapshot(StatementStat{QueryID: 1}))
}
func TestRule_query_temp_bytes_high_FiresWhenAboveThreshold(t *testing.T) {
	assertRuleContract(t, ruleByID(t, "query.temp_bytes_high"), statementSnapshot(StatementStat{QueryID: 1, Calls: 10, TempBytes: 1000}))
}
func TestRule_query_temp_bytes_high_QuietWhenBelow(t *testing.T) {
	require.Empty(t, ruleByID(t, "query.temp_bytes_high").Evaluate(statementSnapshot(StatementStat{Calls: 10, TempBytes: 1})))
}
func TestRule_query_cache_miss_high_FiresWhenAboveThreshold(t *testing.T) {
	assertRuleContract(t, ruleByID(t, "query.cache_miss_high"), statementSnapshot(StatementStat{QueryID: 1, Calls: 1001, SharedBlksRead: 4, SharedBlksHit: 1}))
}
func TestRule_query_cache_miss_high_QuietWhenBelow(t *testing.T) {
	require.Empty(t, ruleByID(t, "query.cache_miss_high").Evaluate(statementSnapshot(StatementStat{Calls: 1001, SharedBlksRead: 3, SharedBlksHit: 7})))
}

func metricSnapshot(name string, value float64) *Snapshot {
	return &Snapshot{Metrics: map[string]map[string]float64{name: {"": value}}}
}
func TestRule_txn_long_running_FiresWhenAboveThreshold(t *testing.T) {
	assertRuleContract(t, ruleByID(t, "txn.long_running"), metricSnapshot("pg_max_xact_age_seconds", 901))
}
func TestRule_txn_long_running_QuietWhenBelow(t *testing.T) {
	require.Empty(t, ruleByID(t, "txn.long_running").Evaluate(metricSnapshot("pg_max_xact_age_seconds", 900)))
}
func TestRule_txn_idle_in_transaction_FiresWhenAboveThreshold(t *testing.T) {
	assertRuleContract(t, ruleByID(t, "txn.idle_in_transaction"), metricSnapshot("pg_max_idle_in_transaction_seconds", 301))
}
func TestRule_txn_idle_in_transaction_QuietWhenBelow(t *testing.T) {
	require.Empty(t, ruleByID(t, "txn.idle_in_transaction").Evaluate(metricSnapshot("pg_max_idle_in_transaction_seconds", 300)))
}
func TestRule_txn_prepared_orphan_FiresWhenAboveThreshold(t *testing.T) {
	assertRuleContract(t, ruleByID(t, "txn.prepared_orphan"), metricSnapshot("pg_oldest_prepared_xact_seconds", 3601))
}
func TestRule_txn_prepared_orphan_QuietWhenBelow(t *testing.T) {
	require.Empty(t, ruleByID(t, "txn.prepared_orphan").Evaluate(metricSnapshot("pg_oldest_prepared_xact_seconds", 3600)))
}
func TestRule_txn_high_rollback_ratio_FiresWhenAboveThreshold(t *testing.T) {
	assertRuleContract(t, ruleByID(t, "txn.high_rollback_ratio"), metricSnapshot("pg_xact_rollback_ratio", .11))
}
func TestRule_txn_high_rollback_ratio_QuietWhenBelow(t *testing.T) {
	require.Empty(t, ruleByID(t, "txn.high_rollback_ratio").Evaluate(metricSnapshot("pg_xact_rollback_ratio", .10)))
}
func TestRule_txn_wraparound_risk_FiresWhenAboveThreshold(t *testing.T) {
	assertRuleContract(t, ruleByID(t, "txn.wraparound_risk"), metricSnapshot("pg_max_datfrozenxid_age", wraparoundAge+1))
}
func TestRule_txn_wraparound_risk_QuietWhenBelow(t *testing.T) {
	require.Empty(t, ruleByID(t, "txn.wraparound_risk").Evaluate(metricSnapshot("pg_max_datfrozenxid_age", wraparoundAge)))
}

// TestRule_query_temp_bytes_high_ComparesWithWorkMem: without a work_mem
// setting the PostgreSQL default applies, and a statement without calls is
// skipped rather than divided by zero.
func TestRule_query_temp_bytes_high_ComparesWithWorkMem(t *testing.T) {
	r := ruleByID(t, "query.temp_bytes_high")
	unknown := &Snapshot{Statements: []StatementStat{{QueryID: 1, Calls: 10, TempBytes: 10 * 1024 * 1024}}}
	require.Empty(t, r.Evaluate(unknown), "1 MiB per call fits the default 4 MiB work_mem")
	unknown.Statements[0].TempBytes = 100 * 1024 * 1024
	require.Len(t, r.Evaluate(unknown), 1)
	noCalls := &Snapshot{Statements: []StatementStat{{QueryID: 1, TempBytes: 1 << 30}}}
	require.Empty(t, r.Evaluate(noCalls))
}

// TestRule_query_FindingsAreQualifiedByDatabase: one queryid in two
// databases yields two findings with two identities.
func TestRule_query_FindingsAreQualifiedByDatabase(t *testing.T) {
	s := &Snapshot{Statements: []StatementStat{
		{Datname: "app1", QueryID: 7, Calls: 10, MeanExecTimeMs: 900},
		{Datname: "app2", QueryID: 7, Calls: 10, MeanExecTimeMs: 900},
	}}
	f := ruleByID(t, "query.slow_mean").Evaluate(s)
	require.Len(t, f, 2)
	require.NotEqual(t, f[0].ID(), f[1].ID())
	require.Equal(t, "query.slow_mean/app1/queryid:7", f[0].ID())
}

// TestRule_txn_high_rollback_ratio_IsPerDatabase: database_stats labels the
// ratio with its database; the rule read only the unlabelled series.
func TestRule_txn_high_rollback_ratio_IsPerDatabase(t *testing.T) {
	s := &Snapshot{Metrics: map[string]map[string]float64{"pg_xact_rollback_ratio": {
		"database=app": .5,
		"database=ok":  .01,
	}}}
	f := ruleByID(t, "txn.high_rollback_ratio").Evaluate(s)
	require.Len(t, f, 1)
	require.Equal(t, "app", f[0].Datname)
	require.Equal(t, "txn.high_rollback_ratio/app", f[0].ID())
	require.Equal(t, "app", canonicalLabel("a=1\x1fdatabase=app", "database"))
}

// A database name is free text, so a name holding a separator or the escape
// byte must come back exactly as written from the canonical label set.
func TestCanonicalLabel_ReadsEscapedNamesBack(t *testing.T) {
	for _, name := range []string{"a\x1fb", "a\x1eb", "a\x1e1b", "a=b"} {
		canonical := pgtype.CanonicalLabels(map[string]string{"database": name, "state": "active"})
		require.Equal(t, name, canonicalLabel(canonical, "database"))
		require.Equal(t, "active", canonicalLabel(canonical, "state"))
	}
}

func TestPackA_AllRulesSatisfyContract(t *testing.T) {
	s := &Snapshot{Metrics: map[string]map[string]float64{}, Statements: []StatementStat{}}
	for _, r := range All() {
		assertRuleContract(t, r, s)
	}
}

// TestRule_query_temp_bytes_high_EvidenceCarriesTempFiles: the instance's count
// of temporary files rides with each statement's finding when the metric is
// present, and is left out when it is not.
func TestRule_query_temp_bytes_high_EvidenceCarriesTempFiles(t *testing.T) {
	r := ruleByID(t, "query.temp_bytes_high")
	s := statementSnapshot(StatementStat{QueryID: 1, Calls: 10, TempBytes: 1000})
	s.Metrics["pg_temp_files_total"] = map[string]float64{
		pgtype.CanonicalLabels(map[string]string{"database": "app1"}): 4,
	}
	got := r.Evaluate(s)
	require.Len(t, got, 1)
	require.Equal(t, 4.0, got[0].Evidence["pg_temp_files_total"])

	s.Metrics = map[string]map[string]float64{}
	got = r.Evaluate(s)
	require.Len(t, got, 1)
	require.NotContains(t, got[0].Evidence, "pg_temp_files_total")
}

// MXW-003: the multixact wraparound rule fires just above one billion and
// stays quiet at or below it.
func TestMXW003_MultixactRuleThreshold(t *testing.T) {
	r := ruleByID(t, "txn.multixact_wraparound_risk")
	require.Equal(t, SeverityCritical, r.Severity())
	assertRuleContract(t, r, metricSnapshot("pg_max_datminmxid_age", 1_000_000_001))
	require.Empty(t, r.Evaluate(metricSnapshot("pg_max_datminmxid_age", 999_999_999)))
}

// MXW-004: the finding reads in English and Italian and both carry the age.
func TestMXW004_MultixactFindingTextInEveryLocale(t *testing.T) {
	f := ruleByID(t, "txn.multixact_wraparound_risk").Evaluate(metricSnapshot("pg_max_datminmxid_age", 1_234_567_890))
	require.Len(t, f, 1)
	require.Equal(t, "Multixact ID wraparound risk", f[0].Title)
	for _, lang := range []string{"en", "it"} {
		title, detail, remediation := f[0].Message.Render(lang)
		require.NotEmpty(t, title, lang)
		require.NotEmpty(t, remediation, lang)
		digits := strings.NewReplacer(",", "", ".", "", " ", "", " ", "", " ", "").Replace(detail)
		require.Contains(t, digits, "1234567890", lang+": "+detail)
		require.NotContains(t, title+detail+remediation, "{", lang)
	}
}

// The ratio over the last day says so; the cumulative fallback says it runs
// since the statistics reset.
func TestRule_HighRollbackRatioNamesItsWindow(t *testing.T) {
	labels := pgtype.CanonicalLabels(map[string]string{"database": "app"})
	s := &Snapshot{Metrics: map[string]map[string]float64{"pg_xact_rollback_ratio": {labels: 0.3}}}
	f := ruleByID(t, "txn.high_rollback_ratio").Evaluate(s)
	require.Len(t, f, 1)
	require.Contains(t, f[0].Detail, "since its statistics were reset")
	s.RollbackWindow = 24 * time.Hour
	f = ruleByID(t, "txn.high_rollback_ratio").Evaluate(s)
	require.Len(t, f, 1)
	require.Contains(t, f[0].Detail, "in the last 24 hours")
}
