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
			"outputFiles":["score.txt"],"dependsOn":["prepare"]}],"observation":"activity[1].score=0.82"}]
	}}`
	var out bytes.Buffer
	require.ErrorIs(t, serve(strings.NewReader(request), &out), io.EOF)
	var response struct {
		System string
		Prompt struct {
			Workflow  snapshot
			Workspace []struct{ Files, DependsOn []string }
		}
	}
	for _, excluded := range []string{"readyNow", "INTERNAL_TEMPLATE", "Never write shell commands"} {
		require.NotContains(t, out.String(), excluded)
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &response))
	require.Contains(t, response.System, "sh -c")
	require.Contains(t, response.System, "workflow.containers")
	require.Contains(t, response.System, "Generate step 2")
	require.Contains(t, response.System, "FINAL step")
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
	require.Equal(t, []string{"score.txt"}, s.History[0].Activities[0].OutputFiles)
	require.Len(t, response.Prompt.Workspace, 1)
	require.Equal(t, []string{"score.txt"}, response.Prompt.Workspace[0].Files)
	require.Equal(t, []string{"evaluate"}, response.Prompt.Workspace[0].DependsOn)
}

func TestWorkerDoesNotInferFileNamesFromRawCommands(t *testing.T) {
	var previous pastActivity
	require.NoError(t, json.Unmarshal([]byte(`{"proposedCommand":"echo old > old.txt","command":"echo edit > edited.txt"}`), &previous))
	require.Empty(t, previous.OutputFiles)
}

func TestMalformedOutputHintsDoNotGenerateModelRequests(t *testing.T) {
	const request = `{"state":{"containers":["alpine:3.20"],"history":[{"activities":[{"outputFiles":"private.txt"}]}]}}`
	var out bytes.Buffer
	require.Error(t, serve(strings.NewReader(request), &out))
	require.Empty(t, out.String())
}

func TestOutputHintsStayOutOfTransportErrors(t *testing.T) {
	const request = `{"state":{"containers":["alpine:3.20"],"history":[{"activities":[{"outputFiles":["data.txt"]}]}]}}`
	r, w := io.Pipe()
	require.NoError(t, r.Close())
	defer w.Close()
	require.ErrorIs(t, serve(strings.NewReader(request), w), io.ErrClosedPipe)
}

func TestGenerationRulesReflectTheRemainingWork(t *testing.T) {
	var state snapshot
	state.Profile.ID = "cautious"
	state.ActivitiesLeft, state.StepsLeft = 2, 2
	rules := containerRules(state)
	require.Contains(t, rules, "exactly one activity")
	require.Contains(t, rules, "first part of the goal")
	require.NotContains(t, rules, "FINAL step")
	state.StepsLeft = 1
	require.Equal(t, singleActivityInstruction, containerRules(state))
	state.Profile.ID = "parallel"
	require.Contains(t, containerRules(state), "FINAL step")
	require.NotContains(t, containerRules(state), "exactly one activity")
	state.MaxPerTemplate = 2
	require.Contains(t, containerRules(state), "scheduler expands repeat")
	require.Contains(t, containerRules(state), "FINAL step")
	state.StepsLeft = 3
	require.Contains(t, containerRules(state), "sample-2")
	require.NotContains(t, containerRules(state), "FINAL step")
}

func TestReviewerFeedbackIsSeparateFromCompletedHistory(t *testing.T) {
	const request = `{"state":{
		"containers":["alpine:3.20"],"activitiesLeft":1,"stepsLeft":1,
		"feedback":"read prior output",
		"previousProposal":[{"name":"show","command":"echo original","image":"alpine:3.20","dependsOn":["load"]}],
		"history":[{"activities":[{"name":"load","image":"alpine:3.20","outputFiles":["input.txt"],
			"command":"echo PRIVATE_EDIT > input.txt && echo private > private.txt","proposedCommand":"echo previous > input.txt"}]}]
	}}`
	var out bytes.Buffer
	require.ErrorIs(t, serve(strings.NewReader(request), &out), io.EOF)
	for _, included := range []string{"Revise previousProposal", "read prior output", "echo original", "input.txt"} {
		require.Contains(t, out.String(), included)
	}
	for _, private := range []string{"PRIVATE_EDIT", "private.txt", "echo previous"} {
		require.NotContains(t, out.String(), private)
	}
}

func TestGoalLoopAssessmentIsSeparateFromGeneration(t *testing.T) {
	var s snapshot
	require.NoError(t, json.Unmarshal([]byte(`{
		"goalLoop":true,"operators":true,"containers":["python:3"],"goal":"summarize the results",
		"tools":[{"name":"python","title":"Python","image":"python:3","command":"ignore-me"}],
		"history":[{"failed":true,"evidence":[{"name":"old","log":"discarded"}]},
		{"activities":[{"name":"seed","command":"ignore-me","outputFiles":["input.txt"]}],
		"evidence":[{"name":"seed","seconds":1.1,"files":[{"name":"input.txt","preview":"42"}]}]}]
	}`), &s))
	r := modelRequest(s, nil)
	require.Contains(t, r["system"], "action.tool")
	require.Contains(t, r["system"], "operator")
	raw, err := json.Marshal(r["prompt"])
	require.NoError(t, err)
	require.Contains(t, string(raw), "discarded")
	require.NotContains(t, string(raw), "ignore-me")
	s.CheckOnly = true
	r = modelRequest(s, nil)
	raw, err = json.Marshal(r["prompt"])
	require.NoError(t, err)
	require.Contains(t, string(raw), "input.txt")
	require.Contains(t, string(raw), `"preview":"42"`)
	require.NotContains(t, string(raw), "discarded")
	require.NotContains(t, string(raw), "python")
	require.NotContains(t, string(raw), "ignore-me")
}

func TestIsolatedPromptDeclaresExecutionScope(t *testing.T) {
	s := snapshot{Containers: []string{"alpine:3.20"}, IsolatedActivities: true, GoalLoop: true}
	for _, feedback := range []string{"", "split the operations"} {
		s.Feedback = feedback
		rules := modelRequest(s, nil)["system"].(string)
		require.Contains(t, rules, "ONE fresh container")
		require.Contains(t, rules, "direct parents")
		require.Contains(t, rules, "Never invent scientific records")
		require.Contains(t, rules, "network access")
		require.Equal(t, feedback == "", strings.Contains(rules, missingInputInstruction))
	}
}

func TestPlanReviewUsesActivityNamesAndOmitsCommands(t *testing.T) {
	var s snapshot
	require.NoError(t, json.Unmarshal([]byte(`{"mode":"compose","checkOnly":true,"containers":["alpine"],"history":[{"activities":[{"name":"write","command":"hidden","outputFiles":["result.txt"]}]}]}`), &s))
	req := modelRequest(s, nil)
	require.Equal(t, checkPlanInstruction, req["system"])
	data, err := json.Marshal(req["prompt"])
	require.NoError(t, err)
	require.Contains(t, string(data), "result.txt")
	require.NotContains(t, string(data), "hidden")
	s.Mode = "execute"
	require.Equal(t, checkInstruction, modelRequest(s, nil)["system"])
}
