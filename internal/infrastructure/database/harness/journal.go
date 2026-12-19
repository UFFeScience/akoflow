package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
)

type Journal struct{ DB *sql.DB }

func (j Journal) Save(ctx context.Context, r harness.Run) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = j.DB.ExecContext(ctx, `INSERT INTO harness_runs(id,status,updated_ns,document) VALUES(?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET status=excluded.status,updated_ns=excluded.updated_ns,document=excluded.document`, r.ID, r.Status, r.UpdatedAt.UnixNano(), string(raw))
	return err
}

func (j Journal) Load(ctx context.Context, id string) (harness.Run, error) {
	var r harness.Run
	var raw string
	if err := j.DB.QueryRowContext(ctx, "SELECT document FROM harness_runs WHERE id=?", id).Scan(&raw); err != nil {
		return r, err
	}
	err := json.Unmarshal([]byte(raw), &r)
	return r, err
}

func (j Journal) List(ctx context.Context, generatedWorkflowID string) ([]harness.Run, error) {
	const runs = "SELECT document FROM harness_runs"
	const recent = " ORDER BY (status = 'running') DESC, updated_ns DESC, id DESC LIMIT 100"
	if generatedWorkflowID == "" {
		return j.query(ctx, runs+recent)
	}
	return j.query(ctx, runs+` WHERE json_extract(document, '$.workflowId')=?`+recent, generatedWorkflowID)
}

func (j Journal) query(ctx context.Context, q string, args ...any) ([]harness.Run, error) {
	rows, err := j.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []harness.Run{}
	for rows.Next() {
		var raw string
		var r harness.Run
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

// Never replay potentially expensive model calls or duplicate submitted jobs.
func (j Journal) Interrupt(ctx context.Context) error {
	runs, err := j.query(ctx, "SELECT document FROM harness_runs WHERE status='running'")
	if err != nil {
		return err
	}
	for _, r := range runs {
		r.Status = "failed"
		r.Proposal = nil
		r.Error = "Daemon restarted. Inspect the last native execution before starting a new harness."
		r.UpdatedAt = time.Now().UTC()
		if n := len(r.Steps); n > 0 && r.Steps[n-1].Status == "running" {
			r.Steps[n-1].Status = "interrupted"
		}
		if err = j.Save(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
