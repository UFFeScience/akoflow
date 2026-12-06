package environment

import (
	"context"
	"database/sql"
)

const unusedInitialScopes = `WITH initial_scopes AS (
 SELECT s.id FROM execution_scopes s
 JOIN execution_scope_environments se ON se.execution_scope_id=s.id
 JOIN environment_versions ev ON ev.id=se.environment_version_id
 WHERE ev.environment_id=? AND json_extract(s.metadata, '$.createdWithEnvironment')=1
 AND NOT EXISTS (SELECT 1 FROM execution_scope_environments other
  WHERE other.execution_scope_id=s.id AND other.environment_version_id<>ev.id)
 AND NOT EXISTS (SELECT 1 FROM schedule_plans p WHERE p.execution_scope_id=s.id)
 AND NOT EXISTS (SELECT 1 FROM planning_sessions p WHERE p.execution_scope_id=s.id)
 AND NOT EXISTS (SELECT 1 FROM network_topologies t WHERE t.execution_scope_id=s.id AND (
  COALESCE(json_extract(t.metadata, '$.createdWithEnvironment'),0)<>1
  OR EXISTS (SELECT 1 FROM execution_scopes other WHERE other.id<>s.id AND other.network_topology_id=t.id)
  OR EXISTS (SELECT 1 FROM schedule_plans p WHERE p.network_topology_id=t.id)
  OR EXISTS (SELECT 1 FROM planning_sessions p WHERE p.network_topology_id=t.id)))
)`

func deleteInitialPlanningDefinitions(ctx context.Context, tx *sql.Tx, environmentID string) error {
	if _, err := tx.ExecContext(ctx, unusedInitialScopes+`
 DELETE FROM network_topologies WHERE execution_scope_id IN (SELECT id FROM initial_scopes)`, environmentID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, unusedInitialScopes+`
 DELETE FROM execution_scopes WHERE id IN (SELECT id FROM initial_scopes)`, environmentID)
	return err
}
