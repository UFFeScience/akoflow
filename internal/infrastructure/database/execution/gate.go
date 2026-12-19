package execution

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

func (r *Repository) GateState(ctx context.Context, run, id, kind string, deadline time.Time, fields ...string) (time.Time, bool, error) {
	schema := "{}"
	if len(fields) > 0 {
		schema = fields[0]
	}
	const query = "SELECT kind,deadline_ns,released_ns,fields_json FROM execution_gates WHERE execution_run_id=? AND activity_id=?"
	var stored, storedFields string
	var ns int64
	var released sql.NullInt64
	read := func() error {
		return r.db.QueryRowContext(ctx, query, run, id).Scan(&stored, &ns, &released, &storedFields)
	}
	err := read()
	if errors.Is(err, sql.ErrNoRows) {
		_, err = r.db.ExecContext(ctx, `INSERT INTO execution_gates(execution_run_id,activity_id,kind,deadline_ns,fields_json)
 VALUES(?,?,?,?,?) ON CONFLICT(execution_run_id,activity_id) DO NOTHING`, run, id, kind, deadline.UnixNano(), schema)
		if err == nil {
			err = read()
		}
	}
	if err != nil {
		return time.Time{}, false, err
	}
	if stored != kind || storedFields != schema {
		return time.Time{}, false, fmt.Errorf("gate kind changed for %s", id)
	}
	return time.Unix(0, ns), released.Valid, nil
}

func (r *Repository) ReleaseGate(ctx context.Context, run, id string, now time.Time, body ...string) error {
	schema := "{}"
	var payload any
	if len(body) == 2 {
		schema = body[0]
		payload = body[1]
	}
	result, err := r.db.ExecContext(ctx, `UPDATE execution_gates SET released_ns=?,payload_json=?
 WHERE fields_json=? AND execution_run_id=? AND activity_id=? AND kind!='wait' AND released_ns IS NULL AND deadline_ns>?
 AND EXISTS(SELECT 1 FROM execution_runs WHERE id=? AND status='running')`, now.UnixNano(), payload, schema, run, id, now.UnixNano(), run)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("activity is not waiting for a release")
	}
	return nil
}

func (r *Repository) ListGates(ctx context.Context, run string) (map[string]map[string]any, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT activity_id,kind,deadline_ns,released_ns FROM execution_gates WHERE execution_run_id=?", run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	gates := map[string]map[string]any{}
	for rows.Next() {
		var id, kind string
		var deadline int64
		var released sql.NullInt64
		if err := rows.Scan(&id, &kind, &deadline, &released); err != nil {
			return nil, err
		}
		gate := map[string]any{"kind": kind, "deadline": time.Unix(0, deadline).UTC()}
		if released.Valid {
			gate["releasedAt"] = time.Unix(0, released.Int64).UTC()
		}
		gates[id] = gate
	}
	return gates, rows.Err()
}

func (r *Repository) GateFields(ctx context.Context, run, id string) (string, error) {
	var schema string
	err := r.db.QueryRowContext(ctx, "SELECT fields_json FROM execution_gates WHERE execution_run_id=? AND activity_id=?", run, id).Scan(&schema)
	return schema, err
}
func (r *Repository) WebhookPayload(ctx context.Context, run, id string) (string, error) {
	var payload string
	err := r.db.QueryRowContext(ctx, `SELECT payload_json FROM execution_gates
 WHERE execution_run_id=? AND activity_id=? AND kind='webhook' AND released_ns IS NOT NULL`, run, id).Scan(&payload)
	return payload, err
}
