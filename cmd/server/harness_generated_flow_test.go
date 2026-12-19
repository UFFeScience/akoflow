package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestHarnessAPIGeneratedRepeatDocker(t *testing.T) {
	const image = "bash:5.2"
	if os.Getenv("AKOFLOW_TEST_HARNESS_TRIALS_IMAGE") != image {
		t.Skip("set AKOFLOW_TEST_HARNESS_TRIALS_IMAGE=bash:5.2 to execute a generated repeat in Docker")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	const flow = `{"name":"trials","dependsOn":["seed"],"steps":[{"operator":"repeat","maxIterations":2,"steps":[{"activity":"trial"}]}]}`
	const proposed = "exit 77"
	// Restore ownership of directories created by root so a non-root test process can clean its workspace.
	const reviewed = `if [ "$(id -u)" = 0 ] && [ "$(stat -c %u "$AKOFLOW_ROOT")" != 0 ]; then
  chown "$(stat -c %u:%g "$AKOFLOW_ROOT")" "$AKOFLOW_ROOT/flow-files" "$PWD"
fi
read -r seed < "$AKOFLOW_ROOT/seed"
echo AKOFLOW_METRIC value=$((seed + AKOFLOW_ITERATION))`
	decisions := []harness.Decision{
		{Reason: "Write the initial value", Actions: []harness.Action{{Name: "seed", Image: image, Command: "echo 40 > seed"}}},
		{Reason: "Repeat the calculation twice", Actions: []harness.Action{{Name: "trial", Image: image, Command: proposed}},
			Flow: json.RawMessage(flow), Done: true},
	}
	var calls atomic.Int32
	api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
		index := int(calls.Add(1)) - 1
		if index >= len(decisions) {
			http.Error(w, "unexpected model call", http.StatusInternalServerError)
			return
		}
		raw, err := json.Marshal(decisions[index])
		if err != nil {
			t.Error(err)
			http.Error(w, "invalid fixture", http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, raw)
	})

	request := containerGoal()
	request.ProfileID = "balanced"
	request.Goal = "Write a seed, then repeat the calculation twice."
	request.Containers = []string{image}
	request.MaxSteps, request.MaxActivities, request.MaxPerTemplate = 2, 3, 2
	path := api.start(t, request)
	first := waitHarnessProposal(t, api, path, 1)
	require.Nil(t, first.Proposal.Flow)
	api.call(t, "POST", path+"approve/", harness.Approval{Index: 1}, 200, nil)
	second := waitHarnessProposal(t, api, path, 2)
	proposal := second.Proposal
	require.True(t, proposal.Editable)
	require.Len(t, proposal.Activities, 1)
	require.Equal(t, proposed, proposal.Activities[0].Command)
	require.NotNil(t, proposal.Flow)
	require.JSONEq(t, flow, string(proposal.Flow.Definition))
	require.Len(t, proposal.Flow.Nodes, 2)
	for i, node := range proposal.Flow.Nodes {
		require.Equal(t, "trial", node.Script)
		require.Equal(t, image, node.Image)
		require.Equal(t, "repeat", node.Operator)
		require.Equal(t, i+1, node.Iteration)
		parents := []string{"seed"}
		if i > 0 {
			parents = append(parents, proposal.Flow.Nodes[i-1].Name)
		}
		require.ElementsMatch(t, parents, node.DependsOn)
	}
	approval := harness.Approval{Index: 2, Edits: []harness.CommandEdit{{Name: "trial", Command: reviewed}}}
	api.call(t, "POST", path+"approve/", approval, 200, nil)
	run := api.await(t, path, "completed")
	require.Equal(t, int32(2), calls.Load())
	require.Len(t, run.Steps, 2)
	step := run.Steps[1]
	require.Equal(t, proposal.Flow, step.Flow)
	require.Len(t, step.Activities, 1)
	require.Equal(t, proposed, step.Activities[0].ProposedCommand)
	require.Equal(t, reviewed, step.Activities[0].Command)
	checkHarnessMonitor(t, api.app, run.Steps[0].ExecutionID, 1)
	checkHarnessMonitor(t, api.app, step.ExecutionID, 2)
	require.Contains(t, step.Observation, "activity[1].value=41")
	require.Contains(t, step.Observation, "activity[2].value=42")

	var saved domain.WorkflowDefinition
	api.call(t, "GET", "workflow-definitions/"+run.WorkflowID+"/", nil, 200, &saved)
	require.Equal(t, step.VersionID, saved.Version.ID)
	require.Len(t, saved.Version.Activities, 3)
	require.Len(t, saved.Version.Dependencies, 3)
	for _, a := range saved.Version.Activities {
		require.True(t, a.Isolated())
	}
	portable := requests.PortableWorkflow(saved)
	definition, err := json.Marshal(portable.Spec.Flow)
	require.NoError(t, err)
	require.JSONEq(t, flow, string(definition))
	require.Len(t, portable.Spec.Activities, 2)
	require.Equal(t, "trial", portable.Spec.Activities[1].Name)
	require.Equal(t, reviewed, portable.Spec.Activities[1].Run)
}
