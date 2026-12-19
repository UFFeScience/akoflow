package workflow_engine_api_handler

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/stretchr/testify/require"
)

func TestGeneratedHarnessCanAuthorEveryEditorOperator(t *testing.T) {
	paths, err := filepath.Glob("../../requests/testdata/operators/*.yaml")
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(paths), 12)
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			wf := harnessFlowFixture(t, "operators/"+filepath.Base(path))
			for i := range wf.Spec.Activities {
				wf.Spec.Activities[i].Metadata = map[string]any{"isolatedActivity": true}
			}
			want, err := wf.Domain()
			require.NoError(t, err)
			c := harnessCatalog{source: requests.WorkflowSpec{Namespace: "harness"}}
			run := harness.Run{ID: "0123456789012345", Request: harness.Request{Mode: "compose", Containers: []string{wf.Spec.Image}}}
			var actions []harness.Action
			for _, a := range wf.Spec.Activities {
				actions = append(actions, harness.Action{Name: a.Name, Image: wf.Spec.Image, Command: a.Run})
			}
			flow, err := json.Marshal(wf.Spec.Flow)
			require.NoError(t, err)
			state := harness.State{Containers: run.Request.Containers, ActivitiesLeft: 100, MaxPerTemplate: 100}
			scripts, err := state.Expand(harness.Decision{Reason: "generate", Actions: actions, Flow: flow, Done: true})
			require.NoError(t, err)
			plan, err := c.compileDecision(&run, scripts, flow)
			require.NoError(t, err)
			require.Len(t, plan.Nodes, len(want.Version.Activities))
			run.Steps = []harness.Step{{Index: 1, Activities: scripts, Flow: plan}}
			saved, err := c.decisionWorkflow(&run)
			require.NoError(t, err)
			got, err := saved.Domain()
			require.NoError(t, err)
			require.Len(t, got.Version.Dependencies, len(want.Version.Dependencies))
			for i, a := range got.Version.Activities {
				require.True(t, a.Isolated())
				require.Equal(t, want.Version.Activities[i].Name, a.Name)
				require.Equal(t, a.Name, plan.Nodes[i].Name)
				require.Equal(t, wf.Spec.Image, plan.Nodes[i].Image)
				require.Equal(t, a.Command.Entrypoint, "bash")
			}
		})
	}
}

func TestGeneratedFlowPreservesEarlierActivitiesAndCannotInvokeTheirScripts(t *testing.T) {
	c := harnessCatalog{source: requests.WorkflowSpec{Namespace: "harness"}}
	run := harness.Run{ID: "0123456789012345", Request: harness.Request{Containers: []string{"bash:5.2", "alpine:3.20"}}}
	seed := harness.Activity{Name: "seed", Template: "seed", Image: "alpine:3.20", Command: "echo seed"}
	run.Steps = []harness.Step{{Index: 1, Activities: []harness.Activity{seed}}}
	scripts := []harness.Activity{{Name: "check", Template: "check", Image: "bash:5.2", Command: "echo check"}}
	good := json.RawMessage(`{"dependsOn":["seed"],"steps":[{"operator":"repeat","maxIterations":2,"steps":[{"activity":"check"}]}]}`)
	plan, err := c.compileDecision(&run, scripts, good)
	require.NoError(t, err)
	require.Len(t, plan.Nodes, 2)
	require.Equal(t, []string{"seed"}, plan.Nodes[0].DependsOn)
	require.ElementsMatch(t, []string{"seed", plan.Nodes[0].Name}, plan.Nodes[1].DependsOn)
	for _, bad := range []string{
		`{"steps":[{"activity":"seed"},{"activity":"check"}]}`,
		`{"dependsOn":["missing"],"steps":[{"activity":"check"}]}`,
		`{"dependsOn":["seed","seed"],"steps":[{"activity":"check"}]}`,
		`{"steps":[{"activity":"check","mountPath":"/"}]}`,
		`{"steps":[{"operator":"not-supported"}]}`,
		`{"steps":[{"activity":"check"}],"placement":"shared"}`,
	} {
		_, err = c.compileDecision(&run, scripts, json.RawMessage(bad))
		require.Error(t, err, bad)
	}
	scripts[0].Command = "echo edited"
	run.Steps = append(run.Steps, harness.Step{Index: 2, Activities: scripts, Flow: plan})
	wf, err := c.decisionWorkflow(&run)
	require.NoError(t, err)
	def, err := wf.Domain()
	require.NoError(t, err)
	require.Equal(t, "sh", def.Version.Activities[2].Command.Entrypoint)
	require.Equal(t, "echo edited", def.Version.Activities[0].Metadata["flowScript"])
}

func TestIsolatedOperatorsKeepEachImageAndAllowBoundedCallsOnly(t *testing.T) {
	c := harnessCatalog{source: requests.WorkflowSpec{Namespace: "harness"}}
	run := harness.Run{ID: "0123456789012345", Request: harness.Request{GoalLoop: true, Containers: []string{"bash:5.2", "ubuntu:24.04"}}}
	scripts := []harness.Activity{
		{Name: "attempt", Image: "bash:5.2", Command: "exit 1"},
		{Name: "handle", Image: "ubuntu:24.04", Command: "echo recovered"},
	}
	flow := json.RawMessage(`{"steps":[{"operator":"try","steps":[{"activity":"attempt"}],"catch":[{"activity":"handle"}]}]}`)
	plan, err := c.compileDecision(&run, scripts, flow)
	require.NoError(t, err)
	require.Len(t, plan.Nodes, 2)
	for i, script := range scripts {
		require.Equal(t, script.Name, plan.Nodes[i].Script)
		require.Equal(t, script.Image, plan.Nodes[i].Image)
		require.Empty(t, plan.Nodes[i].Calls)
	}
	_, err = c.compileDecision(&run, scripts, json.RawMessage(`{"steps":[{"operator":"quorum","mode":"race","steps":[{"activity":"attempt"},{"activity":"handle"}]}]}`))
	require.ErrorContains(t, err, "first-result")
	_, err = c.compileDecision(&run, scripts[:1], json.RawMessage(`{"steps":[{"operator":"foreach","mode":"file","file":"list","activity":"attempt"}]}`))
	require.Error(t, err)
	run.Steps = []harness.Step{{Activities: scripts, Flow: plan, Status: "completed", Index: 1}, {
		Activities: []harness.Activity{{Name: "verify", Image: "ubuntu:24.04", Command: "echo ok", DependsOn: []string{plan.Name}}}, Index: 2,
	}}
	wf, err := c.decisionWorkflow(&run)
	require.NoError(t, err)
	def, err := wf.Domain()
	require.NoError(t, err)
	require.Len(t, def.Version.Activities, 3)
	require.Equal(t, plan.Nodes[0].Name, def.Version.Activities[0].Name)
	require.Equal(t, "verify", def.Version.Activities[2].Name)
	require.Len(t, def.Version.Dependencies, 2)
	require.Equal(t, def.Version.Activities[1].ID, def.Version.Dependencies[1].DependsOnActivityID)
	_, err = c.compileDecision(&run, scripts, flow)
	require.ErrorContains(t, err, "already has a flow")
}
