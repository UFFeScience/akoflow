package execution

import (
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func sealedParent(run string) *retentionWorkspaceStore {
	now := time.Now()
	in := domain.WorkspaceEntry{Path: "inherited", Digest: "sha256:1", SizeBytes: 1}
	out := domain.WorkspaceEntry{Path: "result", Digest: "sha256:2", SizeBytes: 1}
	root := "/runs/" + run + "/a"
	return &retentionWorkspaceStore{workspace: domain.ActivityWorkspace{
		RunID: run, ActivityID: "a", State: domain.WorkspaceSealed, SealedAt: &now,
		URI: "file://" + root, ExecutionPath: root, FileCount: 2,
		Manifest: domain.WorkspaceManifest{
			Final: []domain.WorkspaceEntry{in, out}, Inputs: []domain.WorkspaceEntry{in}, Outputs: []domain.WorkspaceEntry{out},
		},
	}}
}

func TestIsolatedWorkspaceSelectsDirectOutputsInOneRun(t *testing.T) {
	store := sealedParent("run")
	request := requestFixture(domain.ExecutionModeReal)
	s := &Supervisor{executions: store}
	s.config.Data = harnessDataCatalog{}
	prepare := func() ([]domain.DataTransferPlan, error) {
		err := s.addWorkspacePreparation(t.Context(), &request, "b", request.Resources[0], []string{"a"})
		return request.PreparationRequirementsByActivity["b"].WorkspaceTransfers, err
	}
	plans, err := prepare()
	require.NoError(t, err)
	require.Len(t, plans, 1)
	require.False(t, plans[0].OutputsOnly)
	require.Empty(t, plans[0].ExpectedWorkspaceEntries)
	request.Workflow.Activities[1].Metadata = map[string]any{"isolatedActivity": true}
	s.config.Data = nil
	_, err = prepare()
	require.ErrorContains(t, err, "transfer support")
	s.config.Data = harnessDataCatalog{}
	plans, err = prepare()
	require.NoError(t, err)
	require.Len(t, plans, 1)
	require.True(t, plans[0].OutputsOnly)
	require.Equal(t, store.workspace.Manifest.Outputs, plans[0].ExpectedWorkspaceEntries)
	store.workspace.Manifest.Outputs = nil
	plans, err = prepare()
	require.NoError(t, err)
	require.Empty(t, plans)
	store.workspace.Manifest.Outputs = []domain.WorkspaceEntry{{Path: "not-in-final"}}
	_, err = prepare()
	require.ErrorContains(t, err, "absent")
	store.workspace.SealedAt = nil
	_, err = prepare()
	require.ErrorContains(t, err, "unavailable")
	s.executions = nil
	_, err = prepare()
	require.ErrorContains(t, err, "sealed")
}

func TestIsolatedWorkspaceGuardsBeforeMaterialization(t *testing.T) {
	request := requestFixture(domain.ExecutionModeReal)
	request.Workflow.Activities[0].Metadata = map[string]any{"isolatedActivity": true}
	require.True(t, validIsolatedWorkspace("replay-27.a", "step_1"))
	for _, id := range []string{"", ".", "..", "/data", "part/child", "../sibling", "-bad", "run,source", "name\n"} {
		request.Run.ID, request.Workflow.Activities[0].ID = id, "a"
		require.ErrorContains(t, ValidateRequest(request), "isolated workspace identity")
		request.Run.ID, request.Workflow.Activities[0].ID = "run", id
		require.ErrorContains(t, ValidateRequest(request), "isolated workspace identity")
		source := ports.RecordedWorkspaceInput{RunID: "recorded", ProducerActivityID: id}
		_, err := (&Supervisor{}).recordedWorkspaceSource(t.Context(), &source, true)
		require.ErrorContains(t, err, "recorded workspace identity")
	}
}

func TestIsolatedRecordedInputsCheckSealedOutputSet(t *testing.T) {
	store := sealedParent("earlier")
	request := requestFixture(domain.ExecutionModeReal)
	request.Workflow.Activities[1].Metadata = map[string]any{"isolatedActivity": true}
	s := &Supervisor{executions: store}
	s.config.Data = harnessDataCatalog{}
	prepare := func() ([]domain.DataTransferPlan, error) {
		err := s.addWorkspacePreparation(t.Context(), &request, "b", request.Resources[0], nil)
		return request.PreparationRequirementsByActivity["b"].WorkspaceTransfers, err
	}
	input := ports.RecordedWorkspaceInput{
		ProducerActivityID: "a", RunID: "earlier", OutputsOnly: true, Entries: store.workspace.Manifest.Outputs,
	}
	request.HarnessInputs = map[string][]ports.RecordedWorkspaceInput{"b": {input}}
	plans, err := prepare()
	require.NoError(t, err)
	require.Len(t, plans, 1)
	require.True(t, plans[0].OutputsOnly)
	require.Equal(t, store.workspace.Manifest.Outputs, plans[0].ExpectedWorkspaceEntries)
	request.HarnessInputs["b"][0].Entries = store.workspace.Manifest.Final
	_, err = prepare()
	require.ErrorContains(t, err, "inventory changed")
	request.ActivityTest = &ports.ActivityTestSource{
		RunID: "earlier", Inputs: map[string][]ports.RecordedWorkspaceInput{"b": {{ProducerActivityID: "a", Entries: store.workspace.Manifest.Final}}},
	}
	plans, err = prepare()
	require.NoError(t, err)
	require.Len(t, plans, 1)
	require.True(t, plans[0].OutputsOnly)
	require.Equal(t, store.workspace.Manifest.Outputs, plans[0].ExpectedWorkspaceEntries)
	require.Empty(t, request.ActivityTest.Inputs["b"][0].RunID)
	store.workspace.Manifest.Outputs = nil
	plans, err = prepare()
	require.NoError(t, err)
	require.Empty(t, plans)
}

func TestIsolatedSSHWorkspaceUsesDedicatedDockerDirectory(t *testing.T) {
	request := requestFixture(domain.ExecutionModeReal)
	request.Runtimes[0].Driver = domain.RuntimeDriverSSH
	request.Runtimes[0].Configuration = map[string]any{"connectionId": "lab"}
	_, err := workspaceSourceForActivity(request, "a")
	require.ErrorContains(t, err, "does not support workspace transfer")
	for i := range request.Workflow.Activities {
		request.Workflow.Activities[i].Metadata = map[string]any{"isolatedActivity": true}
	}
	source, err := workspaceSourceForActivity(request, "a")
	require.NoError(t, err)
	require.Equal(t, "file:///akoflow/workspace/runs/run/a?connectionId=lab", source.URI)
	dest, err := workspaceDestination(request, "b", request.Resources[0], 0)
	require.NoError(t, err)
	require.Equal(t, "file:///akoflow/workspace/runs/run/b?connectionId=lab", dest.URI)
	request.Workflow.Activities[1].Command.WorkingDirectory = "/tmp"
	_, err = workspaceDestination(request, "b", request.Resources[0], 0)
	require.ErrorContains(t, err, "dedicated workspace")
	request.Run.ID = "../other"
	_, err = workspaceSourceForActivity(request, "a")
	require.ErrorContains(t, err, "dedicated workspace")
}
