package main

import (
	"os"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestHarnessAPIFlowDocker(t *testing.T) {
	image := os.Getenv("AKOFLOW_TEST_HARNESS_FLOW_IMAGE")
	if image == "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_FLOW_IMAGE to a local OCI image providing bash")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	// A root Docker user can create subdirectories that a non-root Linux
	// test process cannot clean. Give the test workspace owner its paths.
	const ownDirs = `if [[ $EUID == 0 && ! -O "$AKOFLOW_ROOT" ]]; then
  chown "$(stat -c %u:%g "$AKOFLOW_ROOT")" "$AKOFLOW_ROOT/flow-files" "$PWD" || exit 2
fi
`
	source := requests.Workflow{Name: "branching", Spec: requests.WorkflowSpec{
		Namespace: "research", Image: image,
		Activities: []requests.WorkflowActivity{
			{Name: "prepare", Run: "echo 42 > sample"},
			{Name: "read", Run: ownDirs + "cat \"$AKOFLOW_ROOT/sample\" > observed", Outputs: map[string]requests.FlowFile{"out": {Path: "observed"}}},
			{Name: "check", Run: ownDirs + "test \"$(cat value)\" = 42", Inputs: map[string]requests.FlowFile{"in": {Path: "value"}}},
			{Name: "yes", Run: ownDirs + "echo 0.85 > \"$AKOFLOW_ROOT/score\" && echo AKOFLOW_METRIC count=1"},
			{Name: "no", Run: "exit 77"},
			{Name: "collect", Run: "test \"$(cat score)\" = 0.85 && echo AKOFLOW_METRIC score=$(cat score)", DependsOn: []string{"classify"}},
		},
		Flow: &requests.Flow{Name: "classify", DependsOn: []string{"prepare"}, Steps: []requests.Step{
			{ID: "input", Activity: "read"},
			{If: &requests.Step{Activity: "check", Inputs: map[string]string{"in": "steps.input.outputs.out"}}, Then: []requests.Step{{Activity: "yes"}}, Else: []requests.Step{{Activity: "no"}}},
		}},
	}}
	api.call(t, "POST", "workflow-definitions/", source, 201, nil)
	var catalog struct {
		Version    string
		Activities []harness.Template
	}
	api.call(t, "GET", "harness-catalog/branching/", nil, 200, &catalog)
	require.Len(t, catalog.Activities, 3)
	r := harness.Request{
		WorkflowID: source.Name, CatalogVersion: catalog.Version, ProfileID: "cautious", Provider: "builtin",
		Mode: "execute", EnvironmentID: "env", Goal: "Collect the branch score", RequiredActivity: "collect",
		Activities: []string{"prepare", "classify", "collect"}, MaxSteps: 3, MaxActivities: 6, TimeoutMinutes: 2,
	}
	final := api.await(t, api.start(t, r), "completed")
	require.Len(t, final.Steps, 3)
	for i, step := range final.Steps {
		t.Logf("step %d: %s", i+1, step.Observation)
		require.Len(t, step.Activities, 1)
		require.Equal(t, r.Activities[i], step.Activities[0].Name)
		checkHarnessMonitor(t, api.app, step.ExecutionID, []int{1, 4, 1}[i])
	}
	require.Contains(t, final.Steps[1].Observation, "activity[1].count=1")
	require.Contains(t, final.Steps[2].Observation, "activity[1].score=0.85")
	var wf domain.WorkflowDefinition
	api.call(t, "GET", "workflow-definitions/"+final.WorkflowID+"/", nil, 200, &wf)
	require.Len(t, wf.Version.Activities, 6)
	require.Equal(t, source.Spec.Flow, requests.PortableWorkflow(wf).Spec.Flow)
}
