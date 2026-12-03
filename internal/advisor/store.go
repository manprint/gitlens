package advisor

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type findingDB interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Store is the durable boundary used by the advisor engine.
type Store interface {
	ActiveInstances(context.Context, time.Time) ([]uuid.UUID, error)
	UpsertFinding(context.Context, Finding, time.Time) error
	ResolveAbsent(context.Context, uuid.UUID, []string, []string, time.Time) error
	ResolveUnseen(context.Context, time.Time, time.Time) error
	PurgeResolved(context.Context, time.Time) error
	MarkEvaluated(context.Context, uuid.UUID, time.Time) error
}

type PgStore struct{ db findingDB }

func NewPgStore(pool *pgxpool.Pool) Store { return &PgStore{db: pool} }

func (s *PgStore) ActiveInstances(ctx context.Context, since time.Time) ([]uuid.UUID, error) {
	rows, err := s.db.Query(ctx, `SELECT instance_id FROM instances WHERE tenant_id='default' AND last_seen >= $1 ORDER BY instance_id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *PgStore) UpsertFinding(ctx context.Context, f Finding, now time.Time) error {
	evidence, err := json.Marshal(f.Evidence)
	if err != nil {
		return err
	}
	var message []byte
	if f.Message != nil {
		if message, err = json.Marshal(f.Message); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(ctx, `INSERT INTO findings (finding_id,rule_id,severity,state,scope,cluster_id,instance_id,datname,object_name,title,detail,remediation,evidence,degraded_reason,first_seen,last_seen,resolved_at,message) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15,NULL,$16) ON CONFLICT (tenant_id,finding_id) DO UPDATE SET rule_id=EXCLUDED.rule_id,severity=EXCLUDED.severity,scope=EXCLUDED.scope,cluster_id=EXCLUDED.cluster_id,instance_id=EXCLUDED.instance_id,datname=EXCLUDED.datname,object_name=EXCLUDED.object_name,title=EXCLUDED.title,detail=EXCLUDED.detail,remediation=EXCLUDED.remediation,evidence=EXCLUDED.evidence,message=EXCLUDED.message,degraded_reason=EXCLUDED.degraded_reason,last_seen=EXCLUDED.last_seen,resolved_at=NULL,state=CASE WHEN findings.muted_until IS NOT NULL AND findings.muted_until > EXCLUDED.last_seen THEN 'muted' ELSE EXCLUDED.state END`, f.ID(), f.RuleID, f.Severity, f.State, f.Scope, f.ClusterID, f.InstanceID, f.Datname, f.ObjectName, f.Title, f.Detail, f.Remediation, evidence, nullIfEmpty(f.DegradedReason), now, message)
	return err
}

func nullIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func (s *PgStore) ResolveAbsent(ctx context.Context, instanceID uuid.UUID, ranRules, seen []string, now time.Time) error {
	if len(ranRules) == 0 {
		return nil
	}
	// A muted finding whose condition has cleared is resolved as well: the
	// mute only silences it while the condition holds, and nothing else would
	// ever close the row.
	_, err := s.db.Exec(ctx, `UPDATE findings SET state='resolved',resolved_at=$1 WHERE tenant_id='default' AND instance_id=$2 AND state IN ('open','degraded','muted') AND rule_id = ANY($3) AND NOT (finding_id = ANY($4))`, now, instanceID, ranRules, seen)
	return err
}

// MarkEvaluated records when the advisor last evaluated the instance, so the
// console tells an instance not evaluated yet from one with nothing found.
func (s *PgStore) MarkEvaluated(ctx context.Context, instanceID uuid.UUID, now time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE instances SET advisor_ran_at=$1 WHERE tenant_id='default' AND instance_id=$2`, now, instanceID)
	return err
}

// ResolveUnseen resolves the findings of instances not seen since before. The
// engine evaluates only the instances seen within the hour, so the findings
// of an instance that went quiet would otherwise stay open for ever, and so
// would its muted ones, which ResolveAbsent never reaches. Their state is no
// longer known, so they close; a muted finding of such an instance is closed
// too, and an unmute then leaves it resolved.
func (s *PgStore) ResolveUnseen(ctx context.Context, before, now time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE findings SET state='resolved',resolved_at=$1 WHERE tenant_id='default' AND state IN ('open','degraded','muted') AND instance_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM instances i WHERE i.tenant_id='default' AND i.instance_id=findings.instance_id AND i.last_seen >= $2)`, now, before)
	return err
}

// resolveDisabledSQL closes the findings of disabled rules and marks why in
// their evidence (no new column, R-11.0 A1). A muted finding is closed too: its
// rule no longer runs, so nothing else would. UpsertFinding replaces the
// evidence when the rule, enabled again, finds the condition again, so the
// marker goes with the reopening.
const resolveDisabledSQL = `UPDATE findings SET state='resolved',resolved_at=$1,evidence=(CASE WHEN jsonb_typeof(evidence)='object' THEN evidence ELSE '{}'::jsonb END) || '{"resolved_reason":"rule_disabled"}'::jsonb WHERE tenant_id='default' AND state IN ('open','degraded','muted') AND rule_id = ANY($2)`

// ResolveDisabled resolves the open, degraded and muted findings of the rules.
func (s *PgStore) ResolveDisabled(ctx context.Context, ruleIDs []string, now time.Time) error {
	if len(ruleIDs) == 0 {
		return nil
	}
	_, err := s.db.Exec(ctx, resolveDisabledSQL, now, ruleIDs)
	return err
}

func (s *PgStore) PurgeResolved(ctx context.Context, before time.Time) error {
	_, err := s.db.Exec(ctx, `DELETE FROM findings WHERE tenant_id='default' AND state='resolved' AND resolved_at < $1`, before)
	return err
}

func (s *PgStore) String() string { return fmt.Sprintf("%T", s) }
