package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func goalRequest() Request {
	r := imageRequest()
	r.Mode, r.EnvironmentID = "execute", "local"
	r.GoalLoop, r.Autonomous = true, true
	r.Containers = []string{"bash:5.2"}
	return r
}

func goalAction(name string, parents ...string) Decision {
	return Decision{
		Reason: "run " + name, Done: true,
		Actions: []Action{{Name: name, Image: "bash:5.2", Command: "echo 42 > predicted.txt", DependsOn: parents}},
	}
}

// Preserve each prompt as it appeared before a subsequent assessment or evidence eviction.
func goalTask(prompts *[]State, decisions ...Decision) Task {
	return revisionTask(func(s State) (Decision, error) {
		s.History = slices.Clone(s.History)
		*prompts = append(*prompts, s)
		if len(decisions) == 0 {
			return Decision{}, errors.New("unexpected model call")
		}
		next := decisions[0]
		decisions = decisions[1:]
		return next, nil
	})
}

func runGoal(t *testing.T, request Request, task Task) Run {
	t.Helper()
	j := journal{terminal: make(chan Run, 1)}
	c := New(t.Context(), j)
	defer c.Close()
	_, err := c.Start(t.Context(), request, task)
	require.NoError(t, err)
	return await(t, j)
}

func TestGoalLoopRequiresExplicitConsentForEachRun(t *testing.T) {
	r := goalRequest()
	_, err := r.Validate()
	require.NoError(t, err)
	for name, edit := range map[string]func(*Request){
		"missing consent":     func(r *Request) { r.Autonomous = false },
		"conflicting consent": func(r *Request) { r.ReviewSteps = true },
		"unmonitored":         func(r *Request) { r.GoalLoop = false },
		"simulation":          func(r *Request) { r.Mode = "simulate" },
		"compose":             func(r *Request) { r.Mode = "compose" },
		"no model":            func(r *Request) { r.Provider = "builtin" },
		"catalog only": func(r *Request) {
			r.Containers, r.WorkflowID, r.Activities = nil, "demo", []string{"load"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			invalid := r
			edit(&invalid)
			_, err := invalid.Validate()
			require.Error(t, err)
		})
	}
	preset := PresetInput{Name: "Compute later", Request: r}
	require.NoError(t, preset.Validate(false))
	require.False(t, preset.Request.Autonomous)
	require.False(t, preset.Request.GoalLoop)
	require.True(t, preset.Request.ReviewSteps)
}

func TestGoalLoopChecksEvidenceSeparatelyAndRepairsFailedBatch(t *testing.T) {
	r := goalRequest()
	r.MaxSteps, r.MaxActivities = 3, 3
	budget := 0.3
	r.MaxEstimatedCost = &budget
	var prompts []State
	task := goalTask(&prompts,
		goalAction("load"),
		goalAction("unexpected"), // Verification cannot execute another command.
		Decision{Reason: "Need the sum"},
		Decision{Reason: "Premature finish", Done: true},
		goalAction("sum", "load"),
		goalAction("repair", "sum"), // Failed attempts expose no usable outputs.
		goalAction("repair", "load"),
		Decision{Reason: "The output contains the expected sum", Done: true},
	)
	task.Apply = func(_ context.Context, run *Run, save func() error) error {
		step := &run.Steps[len(run.Steps)-1]
		name := step.Activities[0].Name
		step.WorkflowID, step.EstimatedCost = "graph", 0.1
		step.Evidence = []Evidence{{
			Name: name, Status: "completed", Seconds: 1.5, Log: "computed",
			Files: []EvidenceFile{{Name: "actual.txt", Bytes: 2, Preview: "42"}},
		}}
		if name == "sum" {
			step.Evidence[0].Status, step.Evidence[0].Log = "failed", "missing dependency"
			return ErrBatchFailed
		}
		return save()
	}

	run := runGoal(t, r, task)
	require.Equal(t, "completed", run.Status, run.Error)
	require.Len(t, run.Steps, 3)
	require.Len(t, prompts, 8)
	require.True(t, prompts[0].GoalLoop)
	require.False(t, prompts[0].CheckOnly)
	first := run.Steps[0]
	require.Nil(t, first.ApprovedAt)
	require.Equal(t, "Need the sum", first.Assessment)
	require.False(t, first.GoalMet)
	require.True(t, prompts[1].CheckOnly)
	require.Equal(t, first.Evidence, prompts[1].History[0].Evidence)
	require.Empty(t, prompts[1].History[0].Activities[0].Command)
	require.Equal(t, []string{"actual.txt"}, prompts[1].History[0].Activities[0].OutputFiles)
	require.Contains(t, prompts[2].Correction, "Omit actions")
	require.False(t, prompts[3].CheckOnly)
	require.Equal(t, first.Assessment, prompts[3].History[0].Assessment)
	require.NotEmpty(t, prompts[4].Correction)
	require.Equal(t, "failed", run.Steps[1].Status)
	require.Empty(t, run.Steps[1].Assessment)
	repair := prompts[5]
	require.False(t, repair.CheckOnly)
	require.True(t, repair.History[1].Failed)
	require.Empty(t, repair.History[1].Activities[0].OutputFiles)
	require.Equal(t, "missing dependency", repair.History[1].Evidence[0].Log)
	require.Equal(t, 1, repair.StepsLeft)
	require.Equal(t, 1, repair.ActivitiesLeft)
	require.Equal(t, 0.1, *repair.EstimatedCostLeft)
	require.Contains(t, prompts[6].Correction, "dependsOn")
	require.Equal(t, []string{"load"}, run.Steps[2].Activities[0].DependsOn)
	last := prompts[7]
	require.True(t, last.CheckOnly)
	require.Zero(t, last.StepsLeft)
	require.Zero(t, last.ActivitiesLeft)
	require.Empty(t, last.History[0].Evidence)
	require.NotEmpty(t, first.Evidence)
	require.Equal(t, run.Steps[2].Evidence, last.History[2].Evidence)
	require.True(t, run.Steps[2].GoalMet)
	require.Equal(t, "The output contains the expected sum", run.Summary)
	require.Equal(t, run.Summary, run.Steps[2].Assessment)
}

func TestGoalLoopStopsWithoutConfirmationAtLimit(t *testing.T) {
	for _, tc := range []struct {
		name              string
		steps, activities int
	}{
		{"step limit", 1, 2},
		{"activity limit", 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := goalRequest()
			r.MaxSteps, r.MaxActivities = tc.steps, tc.activities
			var prompts []State
			task := goalTask(&prompts, goalAction("load"), Decision{Reason: "Need more data", Done: false})
			run := runGoal(t, r, task)
			require.Equal(t, "stopped", run.Status, run.Error)
			require.Empty(t, run.Error)
			require.Len(t, prompts, 2)
			require.True(t, prompts[1].CheckOnly)
			require.Len(t, run.Steps, 1)
			require.Equal(t, "completed", run.Steps[0].Status)
			require.False(t, run.Steps[0].GoalMet)
			require.Equal(t, "Need more data", run.Steps[0].Assessment)
			require.Contains(t, run.Summary, run.Steps[0].Assessment)
		})
	}
}

func TestGoalLoopOnlyRecoversExecutionFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status string
	}{
		{"no budget to repair", ErrBatchFailed, "stopped"},
		{"cannot observe execution", errors.New("monitor unavailable"), "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := goalRequest()
			r.MaxSteps = 1
			var prompts []State
			task := goalTask(&prompts, goalAction("load"))
			task.Apply = func(context.Context, *Run, func() error) error { return tc.err }
			run := runGoal(t, r, task)
			require.Equal(t, tc.status, run.Status, run.Error)
			require.Len(t, prompts, 1)
			require.Equal(t, "failed", run.Steps[0].Status)
			require.False(t, run.Steps[0].GoalMet)
		})
	}
}

func TestGoalLoopReviewerCanStopButCannotConfirmGoal(t *testing.T) {
	r := goalRequest()
	r.Autonomous, r.ReviewSteps = false, true
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	var prompts []State
	task := goalTask(&prompts, goalAction("load"), Decision{Reason: "Need more data"}, goalAction("sum", "load"))
	run, err := c.Start(t.Context(), r, task)
	require.NoError(t, err)
	first := j.next(t)
	require.Empty(t, first.Steps)
	require.NoError(t, c.Approve(t.Context(), run.ID, first.Proposal.Index))
	second := j.next(t)
	require.Len(t, second.Steps, 1)
	require.NotNil(t, second.Steps[0].ApprovedAt)
	require.Equal(t, "Need more data", second.Steps[0].Assessment)
	finish := RevisionRequest{Index: second.Proposal.Index, Revision: second.Proposal.Revision, Finish: true}
	require.NoError(t, c.Revise(t.Context(), run.ID, finish))
	final := await(t, j.journal)
	require.Equal(t, "stopped", final.Status, final.Error)
	require.Len(t, final.Steps, 1)
	require.False(t, final.Steps[0].GoalMet)
	require.Nil(t, final.Proposal)
	require.Len(t, prompts, 3)
}

func TestGoalLoopChargesExpandedNodesBeforeAssessment(t *testing.T) {
	r := goalRequest()
	r.Goal = "Repeat the computation twice"
	r.MaxActivities = 2
	flow := goalAction("compute")
	flow.Flow = json.RawMessage(`{"steps":[{"operator":"repeat","maxIterations":2,"steps":[{"activity":"compute"}]}]}`)
	var prompts []State
	task := goalTask(&prompts, flow, Decision{Reason: "Not enough samples"})
	task.CompileFlow = func(_ *Run, _ []Activity, raw json.RawMessage) (*FlowPlan, error) {
		return &FlowPlan{Name: "experiment", Definition: raw, Nodes: []FlowNode{
			{Name: "compute-001", Script: "compute"},
			{Name: "compute-002", Script: "compute"},
		}}, nil
	}
	run := runGoal(t, r, task)
	require.Equal(t, "stopped", run.Status, run.Error)
	require.Len(t, prompts, 2)
	require.True(t, prompts[0].Operators)
	check := prompts[1]
	require.True(t, check.CheckOnly)
	require.Zero(t, check.ActivitiesLeft)
	require.Positive(t, check.StepsLeft)
	require.False(t, check.Operators)
	require.Len(t, check.History[0].Activities, 1)
	require.Equal(t, "experiment", check.History[0].Activities[0].Name)
	require.Len(t, run.Steps[0].Flow.Nodes, 2)
}

func TestFlowLimitsIncludeSyntheticScriptCalls(t *testing.T) {
	s := State{Containers: goalRequest().Containers, MaxPerTemplate: 2, ActivitiesLeft: 2}
	d := goalAction("compute")
	d.Flow = json.RawMessage(`{"steps":[{"operator":"try","steps":[{"activity":"compute"},{"activity":"compute"}]}]}`)
	actions, err := s.Expand(d)
	require.NoError(t, err)
	synthetic := FlowNode{Script: "op-try-1", Calls: []string{"compute", "compute"}}
	direct := FlowNode{Script: "compute"}
	for _, tc := range []struct {
		name    string
		nodes   []FlowNode
		wantErr string
	}{
		{"exact allowance", []FlowNode{synthetic}, ""},
		{"direct and synthetic", []FlowNode{direct, synthetic}, "maxPerTemplate"},
		{"repeated inside one node", []FlowNode{{Script: "op-try-2", Calls: []string{"compute", "compute", "compute"}}}, "maxPerTemplate"},
		{"physical limit", []FlowNode{direct, direct, direct}, "activity budget"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compile := func(*Run, []Activity, json.RawMessage) (*FlowPlan, error) {
				return &FlowPlan{Nodes: tc.nodes}, nil
			}
			_, err := s.prepareFlow(&Run{}, d, actions, compile)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
		})
	}
}

func TestIsolatedGoalStopsWhenInputIsMissing(t *testing.T) {
	const reason = "Supply the observations as a CSV in the selected image."
	for _, d := range []Decision{{BlockedReason: reason}, {Reason: reason}} {
		var prompts []State
		run := runGoal(t, goalRequest(), goalTask(&prompts, d))
		require.Equal(t, "stopped", run.Status, run.Error)
		require.Equal(t, reason, run.BlockedReason)
		require.True(t, run.IsolatedActivities)
		require.Empty(t, run.Steps)
		require.Nil(t, run.Proposal)
		require.Len(t, prompts, 1)
		require.True(t, prompts[0].IsolatedActivities)
	}
	var prompts []State
	run := runGoal(t, goalRequest(), goalTask(&prompts, goalAction("check"), Decision{BlockedReason: reason}))
	require.Equal(t, "stopped", run.Status, run.Error)
	require.Equal(t, reason, run.BlockedReason)
	require.Len(t, run.Steps, 1)
	require.Equal(t, reason, run.Steps[0].Assessment)
	require.False(t, run.Steps[0].GoalMet)
	invalid := goalAction("ignore")
	invalid.BlockedReason = reason
	_, err := (State{IsolatedActivities: true}).blockedDecision(invalid, true)
	require.Error(t, err)
}

func TestOfflineDownloadStopsBeforeSubmittingAContainer(t *testing.T) {
	for _, command := range []string{
		"curl -L https://example.org/input.csv -o data.csv",
		"set -e; busybox wget 'http://example.org/data'",
		"/usr/bin/wget https://example.org/input.csv | wc -l",
	} {
		d := goalAction("fetch")
		d.Actions[0].Command = command
		var prompts []State
		run := runGoal(t, goalRequest(), goalTask(&prompts, d))
		require.Equal(t, "stopped", run.Status, run.Error)
		require.Equal(t, errExternalInput.Error(), run.BlockedReason)
		require.Empty(t, run.Steps)
		require.Nil(t, run.Proposal)
	}
	require.False(t, offlineDownload("echo 'curl https://example.org' > references.txt"))
	require.False(t, offlineDownload("curl file:///opt/data"))
}

func TestIsolatedFlowSeparatesModelEvidenceFromConsumableFiles(t *testing.T) {
	s := State{IsolatedActivities: true, GoalLoop: true}
	s.observe(Step{Flow: &FlowPlan{Name: "study", Nodes: []FlowNode{
		{Name: "seed"}, {Name: "analyze", DependsOn: []string{"seed"}},
	}}, Activities: []Activity{{Name: "seed"}, {Name: "analyze"}}, Evidence: []Evidence{
		{Name: "seed", Files: []EvidenceFile{{Name: "raw.csv"}}},
		{Name: "analyze", Files: []EvidenceFile{{Name: "report.csv"}}},
	}})
	require.Len(t, s.History[0].Evidence, 2)
	require.Equal(t, []string{"report.csv"}, s.History[0].Activities[0].OutputFiles)
}
