package workflow

import (
	"context"
	"encoding/json"
	"fmt"

	domainexecution "github.com/UFFeScience/akoflow/internal/domain/execution"
)

func (r *Repository) SaveFileRetention(ctx context.Context, version string, settings domainexecution.FileRetentionSettings) error {
	workflowPolicy, err := json.Marshal(settings.Workflow)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	base := `json_remove(CASE WHEN json_type(metadata)='object' THEN metadata ELSE '{}' END,'$.fileRetention','$.workflowFileRetention')`
	if settings.Workflow != nil {
		_, err = tx.ExecContext(ctx, `UPDATE activity_definitions SET metadata=json_set(`+base+`,'$.workflowFileRetention',json(?)) WHERE workflow_version_id=?`, string(workflowPolicy), version)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE activity_definitions SET metadata=`+base+` WHERE workflow_version_id=?`, version)
	}
	if err != nil {
		return err
	}
	for id, policy := range settings.Activities {
		body, err := json.Marshal(policy)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE activity_definitions SET metadata=json_set(metadata,'$.fileRetention',json(?))
			WHERE workflow_version_id=? AND id=?`, string(body), version, id)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("unknown activity %q", id)
		}
	}
	return tx.Commit()
}
