package workflow_engine_api_handler

import (
	"context"
	"fmt"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
)

// Activity identifiers include the workflow version. Match the stable activity
// name against its original version rather than guessing the old ID prefix.
func (h *Handler) harnessRecordedInputs(ctx context.Context, full domain.WorkflowVersion, ids []string, prior map[string]string) (map[string][]ports.RecordedWorkspaceInput, error) {
	inputs := map[string][]ports.RecordedWorkspaceInput{}
	sources := map[string]map[string][]domain.ActivityWorkspace{}
	names := map[string]string{}
	isolated := map[string]bool{}
	for _, activity := range full.Activities {
		names[activity.ID] = activity.Name
		isolated[activity.ID] = activity.Isolated()
	}
	for _, consumer := range ids {
		seen := map[[2]string]bool{}
		for _, producer := range recoveryProducerIDs(full, consumer) {
			name := names[producer]
			runID, recorded := prior[name]
			if !recorded {
				continue
			}
			if sources[runID] == nil {
				workspaces, err := h.harnessWorkspaces(ctx, runID, full)
				if err != nil {
					return nil, err
				}
				sources[runID] = workspaces
			}
			predecessors := sources[runID][name]
			if len(predecessors) == 0 {
				return nil, fmt.Errorf("sealed workspace for activity %q in run %s is unavailable", name, runID)
			}
			for _, source := range predecessors {
				if int64(len(source.Manifest.Final)) != source.FileCount {
					return nil, fmt.Errorf("workspace inventory for activity %q in run %s is incomplete", name, runID)
				}
				key := [2]string{runID, source.ActivityID}
				entries := source.Manifest.Final
				if isolated[consumer] {
					outputs, err := source.DependencyOutputs(runID, source.ActivityID)
					if err != nil {
						return nil, err
					}
					entries = outputs
				}
				if len(entries) == 0 || seen[key] {
					continue
				}
				seen[key] = true
				inputs[consumer] = append(inputs[consumer], ports.RecordedWorkspaceInput{
					RunID: runID, ProducerActivityID: source.ActivityID, Entries: entries, OutputsOnly: isolated[consumer],
				})
			}
		}
	}
	return inputs, nil
}

func (h *Handler) harnessWorkspaces(ctx context.Context, runID string, current domain.WorkflowVersion) (map[string][]domain.ActivityWorkspace, error) {
	store, ok := h.executions.(WorkspaceQuery)
	if !ok {
		return nil, fmt.Errorf("native workspace history is unavailable")
	}
	run, err := h.executions.FindRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run == nil || run.ID != runID || run.Status != domain.ExecutionRunCompleted || run.Mode != domain.ExecutionModeReal {
		return nil, fmt.Errorf("native producer run %s must have completed successfully", runID)
	}
	workflow, err := h.workflows.FindVersion(ctx, run.WorkflowVersionID)
	if err != nil {
		return nil, err
	}
	if workflow == nil || workflow.WorkflowID != current.WorkflowID || workflow.Version >= current.Version {
		return nil, fmt.Errorf("native producer must belong to an earlier version of this workflow")
	}
	names := map[string]string{}
	for _, a := range workflow.Activities {
		names[a.ID] = a.Name
	}
	workspaces, err := store.ListWorkspaces(ctx, runID)
	if err != nil {
		return nil, err
	}
	valid := map[string][]domain.ActivityWorkspace{}
	for _, ws := range workspaces {
		if ws.RunID != runID || ws.SealedAt == nil || ws.LastError != "" || ws.State != domain.WorkspaceSealed {
			continue
		}
		if name := names[ws.ActivityID]; name != "" {
			valid[name] = []domain.ActivityWorkspace{ws}
		}
	}
	return valid, h.restoreSkippedFlowInputs(ctx, runID, *workflow, names, valid)
}
