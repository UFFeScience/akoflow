package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHarnessAutomaticRetryGoalAndStandaloneReplay(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") != "alpine:3.20" {
		t.Skip("requires Docker and alpine:3.20")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	var calls atomic.Int32
	api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) || !assert.Len(t, req.Messages, 2) {
			http.Error(w, "missing prompt", 500)
			return
		}
		d := loopDecision(t, int(calls.Add(1)), req.Messages[1].Content)
		raw, _ := json.Marshal(d)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, raw)
	})
	request := containerGoal()
	request.ReviewSteps, request.GoalLoop, request.Autonomous = false, true, true
	request.Goal = "Write input.txt then double the value into report.txt"
	run := api.await(t, api.start(t, request), "completed")
	require.Equal(t, int32(5), calls.Load())
	require.Len(t, run.Steps, 3)
	require.False(t, run.Steps[0].GoalMet)
	require.Equal(t, "report.txt is missing", run.Steps[0].Assessment)
	require.Equal(t, "failed", run.Steps[1].Status)
	require.True(t, run.Steps[2].GoalMet)
	require.Equal(t, "report.txt contains 42", run.Summary)
	var saved domain.WorkflowDefinition
	api.call(t, "GET", "workflow-definitions/"+run.WorkflowID+"/", nil, 200, &saved)
	require.Len(t, saved.Version.Activities, 2)
	require.Equal(t, "seed", saved.Version.Activities[0].Name)
	require.Equal(t, "report", saved.Version.Activities[1].Name)
	require.Len(t, saved.Version.Dependencies, 1)
	standaloneReplay(t, api, run.Steps[2], 2)
	require.Equal(t, int32(5), calls.Load())
}

func loopDecision(t *testing.T, call int, prompt string) harness.Decision {
	t.Helper()
	action := func(name, command string, parents ...string) harness.Decision {
		a := harness.Action{Image: "alpine:3.20", Name: name, Command: command, DependsOn: parents}
		// Deliberately claim success before execution, to test independent assessment.
		return harness.Decision{Reason: "attempt " + name, Actions: []harness.Action{a}, Done: true}
	}
	switch call {
	case 1:
		return action("seed", "echo 21 > input.txt")
	case 2:
		assert.Contains(t, prompt, `"checkOnly":true`)
		assert.Contains(t, prompt, `"preview":"21"`)
		assert.Contains(t, prompt, `"seconds":`)
		return harness.Decision{Reason: "report.txt is missing"}
	case 3:
		assert.Contains(t, prompt, "report.txt is missing")
		return action("broken", "echo incomplete-report && exit 22", "seed")
	case 4:
		assert.Contains(t, prompt, `"failed":true`)
		assert.Contains(t, prompt, "incomplete-report")
		assert.NotContains(t, prompt, "exit 22")
		return action("report", "read n < input.txt && echo $((n*2)) > report.txt", "seed")
	case 5:
		assert.Contains(t, prompt, `"checkOnly":true`)
		assert.Contains(t, prompt, `"preview":"42"`)
		assert.NotContains(t, prompt, "incomplete-report")
		return harness.Decision{Reason: "report.txt contains 42", Done: true}
	default:
		t.Errorf("unexpected inference %d", call)
		return harness.Decision{}
	}
}
