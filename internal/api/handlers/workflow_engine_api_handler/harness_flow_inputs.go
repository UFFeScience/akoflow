package workflow_engine_api_handler

import (
	"context"

	"github.com/UFFeScience/akoflow/internal/domain"
)

// Native execution bypasses skipped branches in memory. The published DAG
// still points to the original terminal nodes. Reconstruct the same inputs
// using only recorded skip decisions and sealed workspaces from that run.
func (h *Handler) restoreSkippedFlowInputs(ctx context.Context, runID string, workflow domain.WorkflowVersion, names map[string]string, valid map[string][]domain.ActivityWorkspace) error {
	guards := map[string]bool{}
	for _, activity := range workflow.Activities {
		if guard, _ := activity.Metadata["flowGuards"].(string); guard != "" {
			guards[activity.ID] = true
		}
	}
	if len(guards) == 0 {
		return nil
	}
	tasks, err := h.executions.ListTasks(ctx, runID)
	if err != nil {
		return err
	}
	skipped := map[string]bool{}
	for _, task := range tasks {
		if task.ExecutionRunID == runID && task.Status == domain.TaskSkipped && guards[task.ActivityID] {
			skipped[task.ActivityID] = true
			delete(valid, names[task.ActivityID])
		}
	}
	// Database row order is independent of dependency order. Resolve the
	// predecessor chain first and stop if an executed workspace is missing.
	var resolve func(string) []domain.ActivityWorkspace
	resolve = func(id string) []domain.ActivityWorkspace {
		name := names[id]
		if !skipped[id] {
			return valid[name]
		}
		delete(skipped, id)
		var resolved []domain.ActivityWorkspace
		seen := map[string]bool{}
		for _, input := range recoveryProducerIDs(workflow, id) {
			parents := resolve(input)
			if len(parents) == 0 {
				return nil
			}
			for _, parent := range parents {
				if !seen[parent.ActivityID] {
					seen[parent.ActivityID] = true
					resolved = append(resolved, parent)
				}
			}
		}
		valid[name] = resolved
		return resolved
	}
	for id := range skipped {
		resolve(id)
	}
	return nil
}
