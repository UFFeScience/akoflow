package execution

import (
	"context"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestExecutionSubsetKeepsInternalEdgesOnly(t *testing.T) {
	original := requestFixture(domain.ExecutionModeSimulation)
	original.Workflow.DataDependencies = []domain.ActivityDataDependency{{ProducerActivityID: "a", ConsumerActivityID: "b", LogicalName: "a.csv", SizeBytes: 2}}
	subset, err := ProjectExecutionSubset(original, "new", domain.ExecutionModeSimulation, []string{"b"})
	require.NoError(t, err)
	require.Equal(t, domain.ExecutionModeSimulation, subset.Run.Mode)
	require.Empty(t, subset.Workflow.Dependencies)
	require.Empty(t, subset.Workflow.DataDependencies)
	require.Len(t, subset.Plan.Assignments, 1)
	require.Len(t, original.Plan.Assignments, 2)
	full, err := ProjectExecutionSubset(original, "new", domain.ExecutionModeSimulation, []string{"a", "b"})
	require.NoError(t, err)
	require.Equal(t, original.Workflow, full.Workflow)
	for _, ids := range [][]string{nil, {"missing"}} {
		_, err := ProjectExecutionSubset(original, "new", domain.ExecutionModeSimulation, ids)
		require.Error(t, err)
	}
	_, err = ProjectExecutionSubset(original, "new", domain.ExecutionModeReal, []string{"a"})
	require.ErrorContains(t, err, "no enabled runtime")
}

type harnessDataCatalog struct{ ports.DataCatalog }

func TestHarnessSourceIsLoadedFromPriorRunWithExpectedDigests(t *testing.T) {
	now := time.Now()
	store := &retentionWorkspaceStore{workspace: domain.ActivityWorkspace{
		RunID: "earlier", ActivityID: "prepare", State: domain.WorkspaceSealed, SealedAt: &now,
		URI: "file:///data/earlier/prepare", ExecutionPath: "/data/earlier/prepare",
		ResourceID: "producer", EnvironmentID: "prior-environment",
	}}
	request := requestFixture(domain.ExecutionModeReal)
	entries := []domain.WorkspaceEntry{{Path: "input.csv", SizeBytes: 3, Digest: "sha256:abc"}}
	request.HarnessInputs = map[string][]ports.RecordedWorkspaceInput{"b": {{RunID: "earlier", ProducerActivityID: "prepare", Entries: entries}}}
	s := &Supervisor{executions: store}
	prepare := func() error {
		return s.addWorkspacePreparation(context.Background(), &request, "b", request.Resources[0], nil)
	}
	require.ErrorContains(t, prepare(), "transfer support")
	s.config.Data = harnessDataCatalog{}
	require.NoError(t, prepare())
	transfers := request.PreparationRequirementsByActivity["b"].WorkspaceTransfers
	require.Len(t, transfers, 1)
	require.Equal(t, "file:///data/earlier/prepare", transfers[0].Source.URI)
	require.Equal(t, "producer", transfers[0].Source.ResourceID)
	require.Equal(t, "prior-environment", transfers[0].Source.EnvironmentID)
	require.Equal(t, entries, transfers[0].ExpectedWorkspaceEntries)
	store.workspace.RunID = "unrelated"
	require.ErrorContains(t, prepare(), "unavailable")
	store.workspace.RunID = "earlier"
	store.workspace.ExecutionPath = "/data/unrelated"
	require.ErrorContains(t, prepare(), "invalid path")
	store.workspace.URI = ""
	require.ErrorContains(t, prepare(), "no usable location")
	store.workspace.URI = "kubernetes://k8s/workspace"
	store.workspace.ConnectionID = "k8s"
	require.NoError(t, prepare())
	require.Equal(t, "kubernetes://k8s/workspace?connectionId=k8s", request.PreparationRequirementsByActivity["b"].WorkspaceTransfers[0].Source.URI)
}
