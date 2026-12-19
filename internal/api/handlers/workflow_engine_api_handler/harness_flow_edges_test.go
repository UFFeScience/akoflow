package workflow_engine_api_handler

import (
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestHarnessFlowRestoresPhysicalDataEdges(t *testing.T) {
	wf := requests.Workflow{Name: "science", Spec: requests.WorkflowSpec{
		Namespace: "test", Image: "owner:secret@registry.example.org/worker:2",
		Activities: []requests.WorkflowActivity{
			{Name: "script", Run: "echo hello"},
			{Name: "pre", Run: "true"},
			{Name: "post", Run: "true", DependsOn: []string{"group"}},
		},
		Flow: &requests.Flow{Name: "group", DependsOn: []string{"pre"}, Steps: []requests.Step{{Activity: "script"}, {Activity: "script"}}},
		DataDependencies: []requests.WorkflowDataDependency{
			{ProducerActivity: "pre", ConsumerActivity: "script-001", LogicalName: "incoming", SizeBytes: 2},
			{ProducerActivity: "script-001", ConsumerActivity: "script-002", LogicalName: "internal", SizeBytes: 3},
			{ProducerActivity: "script-002", ConsumerActivity: "post", LogicalName: "outgoing", SizeBytes: 4},
			{ProducerActivity: "pre", ConsumerActivity: "post", LogicalName: "external", SizeBytes: 5},
		},
	}}
	c := harnessCatalogForFlow(t, wf)
	require.NotContains(t, c.flow.review, "secret")
	require.Len(t, c.source.DataDependencies, 1)
	var state harness.State
	for _, a := range c.Activities {
		state.Catalog = append(state.Catalog, a.Template)
	}
	state.ActivitiesLeft = 6
	state.MaxPerTemplate = 2
	nodes, err := state.Expand(harness.Decision{Reason: "trial", Actions: []harness.Action{{Template: "pre", Repeat: 2}, {Template: "group"}, {Template: "post", Repeat: 2}}})
	require.NoError(t, err)
	run := harness.Run{ID: "123456789012", Steps: []harness.Step{{Activities: nodes}}}
	generated := c.workflow(&run)
	require.Equal(t, []string{"pre", "pre-2"}, generated.Spec.Flow.DependsOn)
	want := map[string][]string{}
	for _, edge := range generated.Spec.DataDependencies {
		want[edge.LogicalName] = append(want[edge.LogicalName], edge.ProducerActivity+"->"+edge.ConsumerActivity)
	}
	require.ElementsMatch(t, []string{"pre->script-001", "pre-2->script-001"}, want["incoming"])
	require.Equal(t, []string{"script-001->script-002"}, want["internal"])
	require.ElementsMatch(t, []string{"script-002->post", "script-002->post-2"}, want["outgoing"])
	require.Len(t, want["external"], 4)
	def, err := generated.Domain()
	require.NoError(t, err)
	require.Len(t, def.Version.DataDependencies, 9)

	wf.Spec.Activities[2].DependsOn = nil
	c = harnessCatalog{source: wf.Spec}
	require.ErrorContains(t, c.prepareFlow(), "depend on the whole Flow")
	wf.Spec.Flow.DependsOn = nil
	c = harnessCatalog{source: wf.Spec}
	require.ErrorContains(t, c.prepareFlow(), "flow.dependsOn")
}

func TestHarnessFlowSkippedWorkspacesRequireRecordedGuard(t *testing.T) {
	h, _ := harnessBatchFixture()
	exe := h.executions.(*harnessExecutionStub)
	exe.tasks = []domain.TaskExecution{
		{ExecutionRunID: "old", ActivityID: "tail", Status: domain.TaskSkipped},
		{ExecutionRunID: "old", ActivityID: "branch", Status: domain.TaskSkipped},
		{ExecutionRunID: "other", ActivityID: "left", Status: domain.TaskSkipped},
	}
	guard := map[string]any{"flowGuards": "check=1"}
	wf := domain.WorkflowVersion{
		Activities: []domain.Activity{{ID: "tail", Name: "D", Metadata: guard}, {ID: "branch", Name: "C", Metadata: guard}, {ID: "left", Name: "A"}, {ID: "right", Name: "B"}},
		Dependencies: []domain.ActivityDependency{
			{ActivityID: "tail", DependsOnActivityID: "branch"},
			{ActivityID: "tail", DependsOnActivityID: "left"},
			{ActivityID: "branch", DependsOnActivityID: "left"},
			{ActivityID: "branch", DependsOnActivityID: "right"},
		},
	}
	names := map[string]string{"tail": "D", "branch": "C", "left": "A", "right": "B"}
	a, b := domain.ActivityWorkspace{RunID: "old", ActivityID: "left"}, domain.ActivityWorkspace{RunID: "old", ActivityID: "right"}
	valid := map[string][]domain.ActivityWorkspace{"A": {a}, "B": {b}}
	require.NoError(t, h.restoreSkippedFlowInputs(t.Context(), "old", wf, names, valid))
	require.ElementsMatch(t, []domain.ActivityWorkspace{a, b}, valid["D"])
	delete(valid, "B")
	require.NoError(t, h.restoreSkippedFlowInputs(t.Context(), "old", wf, names, valid))
	require.Empty(t, valid["D"])
	valid["B"] = []domain.ActivityWorkspace{b}
	exe.tasks[1].ExecutionRunID = "other"
	require.NoError(t, h.restoreSkippedFlowInputs(t.Context(), "old", wf, names, valid))
	require.Empty(t, valid["D"])
}
