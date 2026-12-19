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

func TestHarnessDockerSeparatesActivitiesInBatchesAndStandalone(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") != "alpine:3.20" {
		t.Skip("requires local Docker with alpine:3.20")
	}
	t.Setenv("AKO_PRIVATE_TEST", "daemon-only")
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	var calls atomic.Int32
	api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
		d := isolationDecision(int(calls.Add(1)))
		raw, _ := json.Marshal(d)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, raw)
	})
	request := containerGoal()
	request.Goal = "Produce independent samples, normalize one, analyze the normalized sample and report."
	request.Context = "Private planner information: study-context-431"
	request.ProfileID = "parallel"
	request.MaxActivities, request.MaxSteps = 6, 2
	request.ReviewSteps, request.GoalLoop, request.Autonomous = false, true, true
	run := api.await(t, api.start(t, request), "completed")
	require.True(t, run.IsolatedActivities)
	require.Len(t, run.Steps, 2)
	require.Equal(t, int32(4), calls.Load())
	require.True(t, run.Steps[1].GoalMet)
	require.Contains(t, run.Steps[1].Observation, "count=3")
	var saved domain.WorkflowDefinition
	api.call(t, "GET", "workflow-definitions/"+run.WorkflowID+"/", nil, 200, &saved)
	require.Len(t, saved.Version.Activities, 6)
	require.Len(t, saved.Version.Dependencies, 6)
	portable := requests.PortableWorkflow(saved)
	b, err := json.Marshal(portable)
	require.NoError(t, err)
	require.NotContains(t, string(b), "study-context-431")
	require.NotContains(t, string(b), "daemon-only")
	imported, err := portable.Domain()
	require.NoError(t, err)
	for _, activity := range imported.Version.Activities {
		require.True(t, activity.Isolated(), activity.Name)
	}
	standaloneReplay(t, api, run.Steps[1], 6)
	require.Equal(t, int32(4), calls.Load())
}

func isolationDecision(n int) harness.Decision {
	makeAction := func(name, cmd string, parents ...string) harness.Action {
		prelude := `set -eu
test "$PWD" = /workspace
test -z "${AKO_PRIVATE_TEST:-}"
test ! -e /var/run/docker.sock
test ! -e /sys/class/net/eth0
test ! -e /tmp/only-first
`
		return harness.Action{Name: name, Image: "alpine:3.20", Command: prelude + cmd, DependsOn: parents}
	}
	const restricted = `test ! -e raw.csv && test ! -e independent.csv && test "$(cat clean.csv)" = 21 && `
	switch n {
	case 1:
		return harness.Decision{Reason: "prepare samples", Actions: []harness.Action{
			makeAction("raw", "touch /tmp/only-first && echo 21 > raw.csv"),
			makeAction("other", "test ! -e raw.csv && echo separate > independent.csv"),
			makeAction("normalize", "test ! -e independent.csv && cat raw.csv > clean.csv", "raw"),
			makeAction("same-batch", restricted+"echo same > same.txt", "normalize"),
		}}
	case 2:
		return harness.Decision{Reason: "report is missing"}
	case 3:
		return harness.Decision{Reason: "read only explicit inputs", Done: true, Actions: []harness.Action{
			makeAction("later", restricted+"test ! -e same.txt && echo later > later.txt", "normalize"),
			makeAction("report", "test -f raw.csv && test -f same.txt && test -f later.txt && test ! -e clean.csv && test ! -e independent.csv && echo AKOFLOW_METRIC count=3", "raw", "same-batch", "later"),
		}}
	default:
		return harness.Decision{Reason: "report completed", Done: true}
	}
}

func TestHarnessDockerIsolatedTry(t *testing.T) {
	image := os.Getenv("AKOFLOW_TEST_HARNESS_TRIALS_IMAGE")
	if image != "bash:5.2" {
		t.Skip("requires local Docker with bash:5.2")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
		d := harness.Decision{
			Reason: "recover in a separate activity", Done: true,
			Flow: json.RawMessage(`{"steps":[{"operator":"try","steps":[{"activity":"attempt"}],"catch":[{"activity":"recover"}],"finally":[{"activity":"finish"}]}]}`),
			Actions: []harness.Action{
				{Name: "attempt", Image: image, Command: "touch /tmp/attempt && exit 7"},
				{Name: "recover", Image: image, Command: `test ! -e /tmp/attempt && test "$AKOFLOW_ERROR" = 7 && touch /tmp/recovered && echo AKOFLOW_METRIC value=41`},
				{Name: "finish", Image: image, Command: `test ! -e /tmp/recovered && echo AKOFLOW_METRIC value=42`},
			},
		}
		raw, _ := json.Marshal(d)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, raw)
	})
	request := containerGoal()
	request.Containers = []string{image}
	request.ProfileID = "parallel"
	request.MaxSteps, request.MaxActivities = 1, 3
	request.Goal = "Test recovery and cleanup in isolated activities."
	path := api.start(t, request)
	p := waitHarnessProposal(t, api, path, 1)
	require.NotNil(t, p.Proposal.Flow)
	require.Len(t, p.Proposal.Flow.Nodes, 3)
	api.call(t, "POST", path+"approve/", harness.Approval{Index: 1}, 200, nil)
	run := api.await(t, path, "completed")
	require.Contains(t, run.Steps[0].Observation, "activity[2].value=41")
	require.Contains(t, run.Steps[0].Observation, "activity[3].value=42")
}

func TestHarnessDockerSerialQuorumSeparatesVoters(t *testing.T) {
	const image = "bash:5.2"
	if os.Getenv("AKOFLOW_TEST_HARNESS_TRIALS_IMAGE") != image {
		t.Skip("requires local Docker with bash:5.2")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
		const flow = `{"steps":[{"activity":"prepare"},{"operator":"quorum","minimum":2,"maxParallel":1,"steps":[{"activity":"left"},{"activity":"right"}]}]}`
		d := harness.Decision{
			Reason: "two independent votes", Done: true, Flow: json.RawMessage(flow),
			Actions: []harness.Action{
				{Name: "prepare", Image: image, Command: `echo 42 > "$AKOFLOW_ROOT/shared"`},
				{Name: "left", Image: image, Command: `test -f "$AKOFLOW_ROOT/shared" && touch "$AKOFLOW_ROOT/left-private"`},
				{Name: "right", Image: image, Command: `test -f "$AKOFLOW_ROOT/shared" && test ! -e "$AKOFLOW_ROOT/left-private" && test -z "$(find "$AKOFLOW_ROOT" -name .ako-vote)"`},
			},
		}
		raw, _ := json.Marshal(d)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, raw)
	})
	request := containerGoal()
	request.Containers = []string{image}
	request.Goal = "Compute the quorum of two independent experiments"
	request.ProfileID = "parallel"
	request.MaxSteps, request.MaxActivities = 1, 4
	path := api.start(t, request)
	p := waitHarnessProposal(t, api, path, 1)
	require.NotNil(t, p.Proposal.Flow)
	nodes := p.Proposal.Flow.Nodes
	require.Len(t, nodes, 4)
	require.Equal(t, []string{nodes[0].Name}, nodes[2].DependsOn)
	require.Equal(t, []string{nodes[1].Name}, nodes[2].OrderOnly)
	api.call(t, "POST", path+"approve/", harness.Approval{Index: 1}, 200, nil)
	run := api.await(t, path, "completed")
	standaloneReplay(t, api, run.Steps[0], 4)
}
