package execution

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"slices"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
)

func recordedInputs(request *ports.ExecutionRequest, id string) []ports.RecordedWorkspaceInput {
	if request.ActivityTest == nil {
		return request.HarnessInputs[id]
	}
	inputs := slices.Clone(request.ActivityTest.Inputs[id])
	for i := range inputs {
		inputs[i].RunID = request.ActivityTest.RunID
	}
	return inputs
}

func needsInitialWorkspace(driver domain.RuntimeDriver) bool {
	return driver == domain.RuntimeDriverKubernetes || driver == domain.RuntimeDriverCloud || driver == domain.RuntimeDriverLocal
}

func (s *Supervisor) prepareProducerSource(ctx context.Context, runID, producerID string, isolated bool, source *domain.TransferLocation) ([]domain.WorkspaceEntry, error) {
	store := s.workspaceStore()
	if store == nil {
		if isolated {
			return nil, fmt.Errorf("isolated activities require sealed producer workspaces")
		}
		return nil, nil
	}
	workspace, err := store.FindWorkspace(ctx, "workspace-"+runID+"-"+producerID)
	if err != nil {
		return nil, fmt.Errorf("read producer snapshot identity: %w", err)
	}
	if isolated {
		return workspace.DependencyOutputs(runID, producerID)
	}
	source.WorkspaceSnapshotID, source.WorkspaceSnapshotEntries = sealedWorkspaceSnapshot(workspace, source.CloudInstanceID)
	return nil, nil
}

func isolatedSSHWorkspace(request ports.ExecutionRequest, id string, resource domain.Resource, connection string) (domain.TransferLocation, error) {
	activity := indexActivities(request.Workflow.Activities)[id]
	if !activity.Isolated() {
		return domain.TransferLocation{}, fmt.Errorf("runtime for activity %q does not support workspace transfer", id)
	}
	if activity.Command.WorkingDirectory != "" || !validIsolatedWorkspace(request.Run.ID, id) {
		return domain.TransferLocation{}, fmt.Errorf("isolated SSH activity %q requires a dedicated workspace", id)
	}
	u := &url.URL{Scheme: "file", Path: path.Join("/akoflow/workspace/runs", request.Run.ID, id)}
	query := u.Query()
	query.Set("connectionId", connection)
	u.RawQuery = query.Encode()
	return transferLocation(u.String(), resource, request.RuntimeAllocations[id]), nil
}
