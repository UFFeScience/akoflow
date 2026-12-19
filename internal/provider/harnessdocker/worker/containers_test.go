package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuiltinContainerChecks(t *testing.T) {
	var state snapshot
	require.NoError(t, json.Unmarshal([]byte(`{
		"containers":["registry.local:5000/team/runtime_cpu:1","runtime_cpu:2","bash:5.2","tool:v1"],
		"profile":{"id":"cautious"},"stepsLeft":3,"activitiesLeft":4
	}`), &state))
	first := baseline(state)
	require.False(t, first.Done)
	require.Contains(t, first.Reason, "Select a model")
	require.Len(t, first.Actions, 1)
	check := first.Actions[0]
	require.Equal(t, state.Containers[0], check.Image)
	require.Equal(t, "check-1-runtime-cpu", check.Name)
	require.Empty(t, check.Template)
	require.Contains(t, check.Command, "check-1-runtime-cpu.txt")
	require.Contains(t, check.Command, "AKOFLOW_METRIC count=1")
	require.NotContains(t, check.Command, "registry.local")
	state.Profile.ID = "balanced"
	require.Len(t, baseline(state).Actions, 3)
	state.StepsLeft = 1
	require.Len(t, baseline(state).Actions, 4)
	state.Profile.ID = "parallel"
	require.Len(t, baseline(state).Actions, 4)
	require.NoError(t, json.Unmarshal([]byte(`{
		"history":[{"activities":[{"name":"check-1-runtime-cpu","image":"registry.local:5000/team/runtime_cpu:1"}]}],
		"activitiesLeft":2
	}`), &state))
	next := baseline(state)
	require.False(t, next.Done)
	require.Len(t, next.Actions, 2)
	require.Equal(t, "check-2-runtime-cpu", next.Actions[0].Name)
	require.Equal(t, "runtime_cpu:2", next.Actions[0].Image)
	state.ActivitiesLeft = 3
	last := baseline(state)
	require.True(t, last.Done)
	require.Len(t, last.Actions, 3)
	require.Equal(t, "tool:v1", last.Actions[2].Image)
}

func TestCheckNamesAreSafeAndDistinct(t *testing.T) {
	for i, image := range []string{"registry.local:5000/x.y:3.9", "tool@sha256:" + strings.Repeat("a", 64), strings.Repeat("a", 500), "A B;$(bad)", "tool:1", "tool:2"} {
		name := checkName(image, i+1)
		require.Regexp(t, "^[a-z0-9-]{1,62}[a-z0-9]$", name)
		require.LessOrEqual(t, len(name), 63)
	}
	require.NotEqual(t, checkName("tool:1", 1), checkName("tool:2", 2))
	require.Equal(t, "check-100-tool", checkName("team/tool@sha256:"+strings.Repeat("a", 64), 100))
}

func TestContainerPromptKeepsFeedbackAndOmitsCommands(t *testing.T) {
	const request = `{"state":{
		"containers":["alpine:3.20"],"goal":"report","context":"Report the sample count",
		"mode":"execute","profile":{"id":"cautious"},"stepsLeft":1,"activitiesLeft":1,"maxPerTemplate":1,"secondsLeft":60,
		"capacity":[{"count":1,"cpu":4}],"estimatedCostLeft":0,"correction":"choose a new name",
		"history":[{"activities":[{"name":"evaluate","template":"INTERNAL_TEMPLATE","image":"alpine:3.20",
			"command":"echo PRIVATE_COMMAND","dependsOn":["prepare"]}],"observation":"activity[1].score=0.82"}]
	}}`
	var out bytes.Buffer
	require.ErrorIs(t, serve(strings.NewReader(request), &out), io.EOF)
	var response struct {
		System string
		Prompt struct{ Workflow snapshot }
	}
	for _, excluded := range []string{"readyNow", "INTERNAL_TEMPLATE", "PRIVATE_COMMAND", "Never write shell commands"} {
		require.NotContains(t, out.String(), excluded)
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &response))
	require.Contains(t, response.System, "sh -c")
	require.Contains(t, response.System, "workflow.containers")
	require.Contains(t, response.System, "dependsOn")
	s := response.Prompt.Workflow
	require.Equal(t, "report", s.Goal)
	require.Equal(t, "Report the sample count", s.Context)
	require.Equal(t, []string{"alpine:3.20"}, s.Containers)
	require.Equal(t, "choose a new name", s.Correction)
	require.Equal(t, "execute", s.Mode)
	require.Equal(t, "cautious", s.Profile.ID)
	require.Equal(t, 60, s.SecondsLeft)
	require.NotNil(t, s.EstimatedCostLeft)
	require.Zero(t, *s.EstimatedCostLeft)
	require.JSONEq(t, `[{"count":1,"cpu":4}]`, string(s.Capacity))
	require.Len(t, s.History, 1)
	require.Equal(t, "activity[1].score=0.82", s.History[0].Observation)
	require.Equal(t, "evaluate", s.History[0].Activities[0].Name)
	require.Equal(t, []string{"prepare"}, s.History[0].Activities[0].DependsOn)
}
