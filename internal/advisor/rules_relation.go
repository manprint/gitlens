package advisor

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/manprint/pglens/internal/i18n"
	"github.com/manprint/pglens/internal/indexadvice"
	"github.com/manprint/pglens/internal/pgtype"
)

const (
	unusedIndexBytes = 10 * 1024 * 1024
	indexBloatBytes  = 50 * 1024 * 1024
	tableBloatBytes  = 100 * 1024 * 1024
	deadTupleLimit   = 10000
	deadTupleRatio   = .2
	autoAnalyzeRatio = .2
	// defaultAnalyzeThreshold and defaultAnalyzeScaleFactor are PostgreSQL's
	// autovacuum_analyze_threshold and autovacuum_analyze_scale_factor defaults.
	defaultAnalyzeThreshold   = 50
	defaultAnalyzeScaleFactor = .1
	// defaultVacuumThreshold and defaultVacuumScaleFactor are those of
	// autovacuum_vacuum_threshold and autovacuum_vacuum_scale_factor.
	defaultVacuumThreshold   = 50
	defaultVacuumScaleFactor = .2
	largeTableRows           = 100000
	wraparoundRelationAge    = 1_000_000_000
)

type relationRule struct {
	id       string
	severity Severity
	needs    []string
	eval     func(*Snapshot) []Finding
}

func (r relationRule) ID() string                     { return r.id }
func (r relationRule) Severity() Severity             { return r.severity }
func (r relationRule) Scope() Scope                   { return ScopeRelation }
func (r relationRule) Needs() []string                { return append([]string(nil), r.needs...) }
func (r relationRule) MinTier() pgtype.PermTier       { return pgtype.TierReadOnly }
func (r relationRule) Evaluate(s *Snapshot) []Finding { return r.eval(s) }

// relationFinding names its relation within its database: the same schema
// and relation can exist in several databases of one instance, and their
// findings used to share one identity and overwrite each other.
func relationFinding(id string, sev Severity, datname, name, title, detail, remediation string, ev map[string]any) Finding {
	return Finding{RuleID: id, Severity: sev, State: StateOpen, Scope: ScopeRelation, Datname: datname, ObjectName: name, Title: title, Detail: detail, Remediation: remediation, Evidence: ev}
}
func degradedRelation(id string, sev Severity, datname, name, reason string) Finding {
	return Finding{RuleID: id, Severity: sev, State: StateDegraded, Scope: ScopeRelation, Datname: datname, ObjectName: name, Title: "Advisor input unavailable", Detail: reason, DegradedReason: reason}
}

// indexMethod is the access method of an index definition as
// pg_get_indexdef prints it ("... USING btree (...)"), or "" if unknown.
// The definition hash covers only the parenthesised part, so a btree and a
// GIN index on the same column share it.
func indexMethod(def string) string {
	i := strings.Index(strings.ToLower(def), " using ")
	if i < 0 {
		return ""
	}
	fields := strings.Fields(def[i+len(" using "):])
	if len(fields) == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(fields[0], "("))
}

// indexSuffix is what follows the key column list of an index definition
// (INCLUDE, NULLS NOT DISTINCT, WITH, WHERE), lower-cased with its whitespace
// collapsed. The definition hash stops at the last closing parenthesis, so it
// misses a predicate pg_get_indexdef prints without one ("WHERE is_default").
func indexSuffix(def string) string {
	i := strings.Index(strings.ToLower(def), " using ")
	if i < 0 {
		return ""
	}
	start := strings.Index(def[i:], "(")
	if start < 0 {
		return ""
	}
	start += i
	depth, quote := 0, byte(0)
	for j := start; j < len(def); j++ {
		c := def[j]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return strings.Join(strings.Fields(strings.ToLower(def[j+1:])), " ")
			}
		}
	}
	return ""
}

// indexPredicate is the WHERE clause of a partial index definition.
func indexPredicate(def string) string {
	if i := strings.LastIndex(strings.ToLower(def), " where "); i >= 0 {
		return strings.TrimSpace(def[i+len(" where "):])
	}
	return ""
}
func indexColumns(def string) ([]string, bool) {
	start := strings.Index(def, "(")
	if start < 0 {
		return nil, false
	}
	depth := 0
	end := -1
	for i := start; i < len(def); i++ {
		switch def[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end <= start+1 {
		return nil, false
	}
	var out []string
	begin := start + 1
	depth = 0
	for i := start + 1; i < end; i++ {
		switch def[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(def[begin:i]))
				begin = i + 1
			}
		}
	}
	out = append(out, strings.TrimSpace(def[begin:end]))
	return out, len(out) > 0
}
func isPrefix(a, b []string) bool {
	if len(a) >= len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// unusedWindow is how long an index must go unscanned to be a candidate: in
// the instance's own history, or since the statistics reset. It is the default
// of Windows.UnusedIndex, which the console can change.
const unusedWindow = 7 * 24 * time.Hour

// neverScannedSinceReset reports whether the index has no scan since the
// statistics reset and that reset is at least a window old, or is unknown. Such
// an index is a candidate at once, without the instance's own history. It is
// never true before PostgreSQL 16, where the scan is untracked.
func neverScannedSinceReset(now time.Time, i IndexStat, window time.Duration) bool {
	if !i.ScanTracked || i.LastScan != nil {
		return false
	}
	return i.StatsReset == nil || now.Sub(*i.StatsReset) >= window
}

// scannedWithin reports whether PostgreSQL (16 and later) recorded a scan of
// the index within the window. Such an index is in use, however short the
// instance's own history is.
func scannedWithin(now time.Time, i IndexStat, window time.Duration) bool {
	return i.ScanTracked && i.LastScan != nil && now.Sub(*i.LastScan) < window
}

// shortHistoryReason is the reason of an index.unused finding degraded for
// want of history. When the store keeps less index history than the window,
// pglens's own history never covers it, and the reason says so instead of
// promising a verdict that waiting will not bring.
func shortHistoryReason(window, kept time.Duration) string {
	if kept > 0 && window > kept {
		return "the unused-index window (" + windowText(window) + ") is longer than the kept index metrics history (" + windowText(kept) + ")"
	}
	return "index usage history is shorter than " + windowText(window)
}

// lastScannedBefore reports whether PostgreSQL (16 and later) recorded the last
// scan of the index before the window. With no scan pglens saw inside the
// window either, the index is a candidate at once, however short the
// instance's own history is (D22b).
func lastScannedBefore(now time.Time, i IndexStat, window time.Duration) bool {
	return i.ScanTracked && i.LastScan != nil && now.Sub(*i.LastScan) >= window
}

// indexObservation is the effective observation window of an index (D22b):
// the instance's own history of it, or the age of PostgreSQL's statistics when
// that is longer. Before PostgreSQL 16 the scans made before pglens started
// cannot be told apart (the counters are stored as rates and last_idx_scan
// does not exist), so the instance's own history alone counts. When
// PostgreSQL recorded a scan since the reset, its statistics prove non-use
// only since that last scan, so the observation runs from it. An index born
// under observation (bornObserved) has pglens's history of it only.
func indexObservation(now time.Time, i IndexStat, born bool) Observation {
	firstSeen := now.Add(-time.Duration(i.HistoryDays * float64(24*time.Hour)))
	var since *time.Time
	if i.ScanTracked && !born {
		since = i.StatsReset
		if i.LastScan != nil {
			since = i.LastScan
		}
	}
	return EffectiveObservation(firstSeen, since, now)
}

// newIndexSlack is how long after monitoring began, or after the edge of the
// kept index history, pglens may first sample an index that already existed.
const newIndexSlack = time.Hour

// bornObserved reports whether the index was created while pglens observed the
// instance: pglens first sampled it well after monitoring began and not at the
// edge of the kept index history. PostgreSQL's statistics since their reset
// then cover only the index's own short life, so they prove nothing about the
// window, and pglens's history of the index is the whole observation. Without
// a known monitoring start it reports false.
func bornObserved(s *Snapshot, i IndexStat) bool {
	if s.FirstSeen.IsZero() {
		return false
	}
	first := s.Now.Add(-time.Duration(i.HistoryDays * float64(24*time.Hour)))
	if first.Sub(s.FirstSeen) < newIndexSlack {
		return false
	}
	return s.IndexHistoryKept <= 0 || first.Sub(s.Now.Add(-s.IndexHistoryKept)) >= newIndexSlack
}

// standbyScans reports whether a sibling scanned the index, and whether any
// sibling reported it at all. Without a report from a sibling the standby scans
// are unknown, not zero.
func standbyScans(s *Snapshot, key string) (scanned, reported bool) {
	for _, sib := range s.Siblings {
		if _, ok := sib.IndexHashes[key]; ok {
			reported = true
		}
		if sib.IndexScanned[key] {
			scanned, reported = true, true
		}
	}
	return scanned, reported
}

// knownStandalone reports whether the instance is a primary that no standby
// streams from and that has no sibling in its cluster: its own scans are then
// every scan there is.
func knownStandalone(s *Snapshot) bool {
	return len(s.Siblings) == 0 && s.Role == pgtype.RolePrimary &&
		s.Replication != nil && s.Replication.Standbys == 0 && s.Replication.ActivePhysicalSlots == 0
}

// coversIncluded reports whether the extended index holds every INCLUDE column
// of the short one: without them the short index alone serves the index-only
// scans it was made for. A definition that does not parse covers nothing.
func coversIncluded(short, extended string) bool {
	a, err := indexadvice.ParseIndexDef(short)
	if err != nil {
		return !strings.Contains(strings.ToLower(indexSuffix(short)), "include")
	}
	if len(a.Include) == 0 {
		return true
	}
	b, err := indexadvice.ParseIndexDef(extended)
	if err != nil {
		return false
	}
	held := map[string]bool{}
	for _, c := range b.Columns {
		held[c.Name] = !c.Expr
	}
	for _, name := range b.Include {
		held[name] = true
	}
	for _, name := range a.Include {
		if !held[name] {
			return false
		}
	}
	return true
}

func init() {
	Register(relationRule{id: "index.unused", severity: SeverityWarning, needs: []string{"Indexes"}, eval: func(s *Snapshot) []Finding {
		// A standby counts only the scans it serves itself, so an index the
		// primary uses looks idle there. Only the primary can say that an index
		// is unused.
		if s.Role == pgtype.RoleStandby {
			return nil
		}
		var out []Finding
		window := s.windows().UnusedIndex
		for _, i := range s.Indexes {
			if scannedWithin(s.Now, i, window) {
				continue
			}
			// Small, primary and unique indexes are never candidates, so
			// they get no degraded finding either.
			if i.SizeBytes <= unusedIndexBytes || i.IsPrimary || i.IsUnique {
				continue
			}
			born := bornObserved(s, i)
			sinceReset := !born && neverScannedSinceReset(s.Now, i, window)
			lastScanBefore := lastScannedBefore(s.Now, i, window)
			if !sinceReset {
				// IdxScan is the peak scan rate within the window; the
				// latest rate alone called any index idle for five minutes
				// unused, and the peak over the whole history kept an
				// index scanned before the window in use for good. A scan
				// pglens saw within the window means the index is in use,
				// however short its history.
				if i.IdxScan != 0 {
					continue
				}
				// PostgreSQL 16 and later recorded the last scan before
				// the window, and pglens saw none since: the statistics
				// prove the window without pglens's own history (D22b).
				// Otherwise pglens's history must cover the window.
				if !lastScanBefore && i.HistoryDays < window.Hours()/24 {
					out = append(out, degradedRelation("index.unused", SeverityWarning, i.Datname, i.Name, shortHistoryReason(window, s.IndexHistoryKept)))
					continue
				}
			}
			unit, n := windowParts(window)
			args := i18n.Args{"basis": "other", "windowUnit": unit, "windowCount": n, "date": ""}
			observed := indexObservation(s.Now, i, born)
			evidence := map[string]any{
				"peak_scan_rate": i.IdxScan, "history_days": i.HistoryDays, "size_bytes": i.SizeBytes,
				"observed_source": observed.Source, "observed_for_seconds": int64(observed.Duration / time.Second),
				"window_seconds": int64(window / time.Second),
			}
			if lastScanBefore {
				args["basis"] = "last_scan"
				args["date"] = i.LastScan.UTC().Format("2006-01-02")
				evidence["last_scan"] = i.LastScan.UTC().Format(time.RFC3339)
			}
			if sinceReset {
				args["basis"] = "reset_unknown"
				evidence["window"] = "since statistics reset"
				if i.StatsReset != nil {
					args["basis"] = "reset_on"
					args["date"] = i.StatsReset.UTC().Format("2006-01-02")
					evidence["stats_reset"] = i.StatsReset.UTC().Format(time.RFC3339)
				}
			}
			f := relationFinding("index.unused", SeverityWarning, i.Datname, i.Name, "", "", "", evidence).say("index.unused", args)
			scanned, reported := standbyScans(s, databaseFactKey(i.Datname, i.Name))
			switch {
			case scanned:
				continue
			case !reported && !knownStandalone(s):
				f.State = StateDegraded
				f.DegradedReason = "standby scans unknown: no sibling snapshot"
			}
			out = append(out, f)
		}
		return out
	}})
	Register(relationRule{id: "index.duplicate", severity: SeverityWarning, needs: []string{"Indexes"}, eval: func(s *Snapshot) []Finding {
		// Grouped within one database and one access method: tables of the
		// same name in two databases, or a btree and a GIN index on the
		// same column, are not duplicates. Nor are a partial index and a
		// full one, or two with different INCLUDE columns: the suffix after
		// the key columns is part of the group.
		groups := map[string][]IndexStat{}
		var keys []string
		for _, i := range s.Indexes {
			// An invalid index is no duplicate to drop in favour of: it serves no
			// query, and index.invalid reports it.
			if i.DefHash == "" || !i.IsValid {
				continue
			}
			key := i.Datname + "\x00" + i.TableName + "\x00" + indexMethod(i.IndexDef) + "\x00" + i.DefHash + "\x00" + indexSuffix(i.IndexDef)
			if _, seen := groups[key]; !seen {
				keys = append(keys, key)
			}
			groups[key] = append(groups[key], i)
		}
		sort.Strings(keys)
		var out []Finding
		for _, key := range keys {
			g := groups[key]
			if len(g) < 2 {
				continue
			}
			names := make([]string, len(g))
			for j := range g {
				names[j] = g[j].Name
			}
			sort.Strings(names)
			out = append(out, relationFinding("index.duplicate", SeverityWarning, g[0].Datname, g[0].TableName, "", "", "", map[string]any{"indexes": names}).say("index.duplicate", i18n.Args{"names": strings.Join(names, ", ")}))
		}
		return out
	}})
	Register(relationRule{id: "index.redundant_prefix", severity: SeverityInfo, needs: []string{"Indexes"}, eval: func(s *Snapshot) []Finding {
		var out []Finding
		for a := range s.Indexes {
			ac, ok := indexColumns(s.Indexes[a].IndexDef)
			if !ok || !s.Indexes[a].IsValid {
				continue
			}
			for b := range s.Indexes {
				if a == b || s.Indexes[a].Datname != s.Indexes[b].Datname || s.Indexes[a].TableName != s.Indexes[b].TableName || s.Indexes[a].IsUnique || !s.Indexes[b].IsValid {
					continue
				}
				// Only a btree serves the queries on a prefix of its
				// columns, and a partial index serves only the rows its
				// predicate selects.
				if method := indexMethod(s.Indexes[b].IndexDef); indexMethod(s.Indexes[a].IndexDef) != method || (method != "" && method != "btree") {
					continue
				}
				if indexPredicate(s.Indexes[a].IndexDef) != indexPredicate(s.Indexes[b].IndexDef) {
					continue
				}
				bc, ok := indexColumns(s.Indexes[b].IndexDef)
				if ok && isPrefix(ac, bc) && coversIncluded(s.Indexes[a].IndexDef, s.Indexes[b].IndexDef) {
					out = append(out, relationFinding("index.redundant_prefix", SeverityInfo, s.Indexes[a].Datname, s.Indexes[a].Name, "", "", "", map[string]any{"prefix": s.Indexes[a].Name, "extended": s.Indexes[b].Name}).say("index.redundant_prefix", i18n.Args{"prefix": s.Indexes[a].Name, "extended": s.Indexes[b].Name}))
					break
				}
			}
		}
		return out
	}})
	Register(relationRule{id: "index.invalid", severity: SeverityCritical, needs: []string{"Indexes"}, eval: func(s *Snapshot) []Finding {
		var out []Finding
		for _, i := range s.Indexes {
			if !i.IsValid {
				out = append(out, relationFinding("index.invalid", SeverityCritical, i.Datname, i.Name, "", "", "", map[string]any{"is_valid": false}).say("index.invalid", i18n.Args{}))
			}
		}
		return out
	}})
	Register(relationRule{id: "index.bloat_high", severity: SeverityWarning, needs: []string{"Bloat"}, eval: func(s *Snapshot) []Finding {
		return relationBloat(s, "index.bloat_high", SeverityWarning, "index", .4, indexBloatBytes)
	}})
	Register(relationRule{id: "index.divergence", severity: SeverityWarning, needs: []string{"Siblings"}, eval: func(s *Snapshot) []Finding {
		// This instance's index definitions against each sibling's. The
		// rule used to compare the siblings among themselves (never this
		// instance, and nothing at all with a single standby), starting
		// from whichever sibling a map walk returned first.
		own := map[string]string{}
		for key, f := range s.Facts["index_def"] {
			own[key] = f.Labels["def_hash"]
		}
		keys := make([]string, 0, len(own))
		for key := range own {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var out []Finding
		for _, sib := range s.Siblings {
			// A sibling that reported no index definition at all has not
			// been scraped, which is not a divergence.
			if len(sib.IndexHashes) == 0 {
				continue
			}
			for _, key := range keys {
				datname, name, _ := strings.Cut(key, "\x00")
				other, ok := sib.IndexHashes[key]
				switch {
				case !ok && !sib.reportsAllIndexes(datname):
					// The sibling does not monitor the database, or its last scrape
					// held only part of its indexes: absent there is not absent.
				case !ok:
					out = append(out, relationFinding("index.divergence", SeverityWarning, datname, name+"@"+sib.InstanceID.String(), "", "", "", map[string]any{"missing_on": sib.InstanceID.String()}).say("index.divergence", i18n.Args{"absent": true, "name": name, "sibling": sib.InstanceID.String()}))
				case other != own[key]:
					out = append(out, relationFinding("index.divergence", SeverityWarning, datname, name+"@"+sib.InstanceID.String(), "", "", "", map[string]any{"differs_on": sib.InstanceID.String()}).say("index.divergence", i18n.Args{"absent": false, "name": name, "sibling": sib.InstanceID.String()}))
				}
			}
		}
		return out
	}})
	Register(relationRule{id: "table.dead_tuples_high", severity: SeverityWarning, needs: []string{"Tables"}, eval: func(s *Snapshot) []Finding {
		var out []Finding
		for _, t := range s.Tables {
			// A table whose rows are all dead has no ratio to its live ones: it
			// counts as one row dead for each live one.
			r := 1.0
			if t.NLiveTup > 0 {
				r = t.NDeadTup / t.NLiveTup
			}
			if r > deadTupleRatio && t.NDeadTup >= deadTupleLimit {
				out = append(out, relationFinding("table.dead_tuples_high", SeverityWarning, t.Datname, t.Name, "", "", "", map[string]any{"ratio": r, "dead_tuples": t.NDeadTup}).say("table.dead_tuples_high", i18n.Args{"ratio": strconv.FormatFloat(r*100, 'f', 1, 64)}))
			}
		}
		return out
	}})
	Register(relationRule{id: "table.never_autovacuumed", severity: SeverityWarning, needs: []string{"Tables"}, eval: func(s *Snapshot) []Finding {
		// A standby never vacuums: its statistics carry no vacuum
		// timestamp for any table.
		if s.Role == pgtype.RoleStandby {
			return nil
		}
		var out []Finding
		for _, t := range s.Tables {
			if t.NLiveTup > largeTableRows && t.LastAutovacuum == nil && t.LastVacuum == nil {
				out = append(out, relationFinding("table.never_autovacuumed", SeverityWarning, t.Datname, t.Name, "", "", "", nil).say("table.never_autovacuumed", i18n.Args{}))
			}
		}
		return out
	}})
	Register(relationRule{id: "table.autoanalyze_stale", severity: SeverityInfo, needs: []string{"Tables"}, eval: func(s *Snapshot) []Finding {
		// Autovacuum analyzes a table once its changes exceed
		// autovacuum_analyze_threshold + autovacuum_analyze_scale_factor × rows
		// (50 + 10% by default): below that a small table is not stale, only not
		// yet due (seen on Odoo: 4 changes on 2 rows, 72 changes on 269 rows due
		// at 77). Per-table storage parameters are not read.
		threshold, ok := settingFloat(s, "autovacuum_analyze_threshold")
		if !ok {
			threshold = defaultAnalyzeThreshold
		}
		scale, ok := settingFloat(s, "autovacuum_analyze_scale_factor")
		if !ok {
			scale = defaultAnalyzeScaleFactor
		}
		var out []Finding
		for _, t := range s.Tables {
			if t.NLiveTup > 0 && t.NModSinceAnalyze > threshold+scale*t.NLiveTup && t.NModSinceAnalyze/t.NLiveTup > autoAnalyzeRatio {
				out = append(out, relationFinding("table.autoanalyze_stale", SeverityInfo, t.Datname, t.Name, "", "", "", map[string]any{"ratio": t.NModSinceAnalyze / t.NLiveTup}).say("table.autoanalyze_stale", i18n.Args{}))
			}
		}
		return out
	}})
	Register(relationRule{id: "table.wraparound_risk", severity: SeverityCritical, needs: []string{"Tables"}, eval: func(s *Snapshot) []Finding {
		var out []Finding
		for _, t := range s.Tables {
			if t.RelfrozenXIDAge > wraparoundRelationAge {
				out = append(out, relationFinding("table.wraparound_risk", SeverityCritical, t.Datname, t.Name, "", "", "", map[string]any{"age": t.RelfrozenXIDAge}).say("table.wraparound_risk", i18n.Args{"age": strconv.FormatFloat(t.RelfrozenXIDAge, 'f', 0, 64)}))
			}
		}
		return out
	}})
	Register(relationRule{id: "table.bloat_high", severity: SeverityWarning, needs: []string{"Bloat"}, eval: func(s *Snapshot) []Finding {
		return relationBloat(s, "table.bloat_high", SeverityWarning, "table", .3, tableBloatBytes)
	}})
	Register(relationRule{id: "table.seq_scan_heavy", severity: SeverityInfo, needs: []string{"Tables"}, eval: func(s *Snapshot) []Finding {
		var out []Finding
		for _, t := range s.Tables {
			if t.NLiveTup > largeTableRows && t.SeqScanRate > 0 && t.IdxScanRate <= t.SeqScanRate*.1 {
				out = append(out, relationFinding("table.seq_scan_heavy", SeverityInfo, t.Datname, t.Name, "", "", "", map[string]any{"seq_scan_rate": t.SeqScanRate, "idx_scan_rate": t.IdxScanRate}).say("table.seq_scan_heavy", i18n.Args{}))
			}
		}
		return out
	}})
	Register(relationRule{id: "vacuum.starvation", severity: SeverityCritical, needs: []string{"Tables", "pg_vacuum_jobs_running", "settings"}, eval: func(s *Snapshot) []Finding {
		busy, _ := metricValue(s, "pg_vacuum_jobs_running")
		workers, _ := strconv.ParseFloat(s.Settings["autovacuum_max_workers"], 64)
		// Autovacuum takes a table once its dead rows exceed
		// autovacuum_vacuum_threshold + autovacuum_vacuum_scale_factor × rows
		// (50 + 20% by default). A small table below that waits for no worker,
		// whatever its ratio.
		threshold, ok := settingFloat(s, "autovacuum_vacuum_threshold")
		if !ok {
			threshold = defaultVacuumThreshold
		}
		scale, ok := settingFloat(s, "autovacuum_vacuum_scale_factor")
		if !ok {
			scale = defaultVacuumScaleFactor
		}
		count := 0
		for _, t := range s.Tables {
			if t.NDeadTup > threshold+scale*t.NLiveTup && t.NDeadTup > deadTupleRatio*t.NLiveTup {
				count++
			}
		}
		if count > 10 && workers > 0 && busy >= workers {
			evidence := map[string]any{"tables": count, "jobs": busy, "workers": workers}
			args := i18n.Args{"count": count, "holder": false, "holderKind": "", "identity": "", "ageXids": ""}
			// A held xmin horizon is what stops the workers from removing the
			// dead rows, so the finding names the holder when one is known.
			if holder := xminHolderEvidence(s); holder != nil {
				args = xminHolderArgs(holder)
				args["count"], args["holder"] = count, true
				evidence["xmin_holder"] = holder
			}
			return []Finding{relationFinding("vacuum.starvation", SeverityCritical, "", "vacuum", "", "", "", evidence).say("vacuum.starvation", args)}
		}
		return nil
	}})
	Register(relationRule{id: "vacuum.disabled", severity: SeverityCritical, needs: []string{"settings"}, eval: func(s *Snapshot) []Finding {
		if strings.EqualFold(s.Settings["autovacuum"], "off") {
			return []Finding{relationFinding("vacuum.disabled", SeverityCritical, "", "cluster", "", "", "", nil).say("vacuum.disabled", i18n.Args{})}
		}
		return nil
	}})
}

// windowParts is windowText as its unit and count, for the catalog message,
// which pluralises the unit.
func windowParts(d time.Duration) (string, int64) {
	switch {
	case d > 0 && d%(24*time.Hour) == 0:
		return "day", int64(d / (24 * time.Hour))
	case d > 0 && d%time.Hour == 0:
		return "hour", int64(d / time.Hour)
	case d > 0 && d%time.Minute == 0:
		return "minute", int64(d / time.Minute)
	default:
		return "second", int64(d / time.Second)
	}
}

// relationBloat evaluates the bloat of one kind of relation. Both bloat
// rules used to walk every row, tables and indexes alike, so a bloated
// index was also reported as a bloated table and the other way round.
func relationBloat(s *Snapshot, id string, sev Severity, kind string, ratio, size float64) []Finding {
	var out []Finding
	for _, b := range s.Bloat {
		if b.Kind == kind && b.Ratio > ratio && b.SizeBytes > size {
			out = append(out, relationFinding(id, sev, b.Datname, b.Name, "", "", "", map[string]any{"bloat_ratio": b.Ratio, "size_bytes": b.SizeBytes, "method": b.Method}).say(id, i18n.Args{"ratio": strconv.FormatFloat(b.Ratio*100, 'f', 1, 64)}))
		}
	}
	return out
}
