package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func revisionTask(decide func(State) (Decision, error)) Task {
	task := sampleTask(&scripted{output: decide})
	task.Catalog = nil
	return task
}

func revisionGoal() Request {
	r := imageRequest()
	r.ReviewSteps = true
	r.MaxSteps, r.MaxActivities = 2, 2
	return r
}

func proposalFor(s State) (Decision, error) {
	a := Action{Name: "prepare", Image: s.Containers[0], Command: "echo original > sample"}
	if len(s.History) > 0 {
		a.Name, a.Command, a.DependsOn = "read", "cat sample", []string{"prepare"}
	}
	if s.Feedback != "" {
		a.Command = "echo revised"
	}
	return Decision{Reason: "plan", Actions: []Action{a}, Done: len(s.History) > 0}, nil
}

func TestRevisionDoesNotConsumeStepsOrLeakCommandEdits(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	prompts := make(chan State, 3)
	r, err := c.Start(t.Context(), revisionGoal(), revisionTask(func(s State) (Decision, error) {
		prompts <- s
		return proposalFor(s)
	}))
	require.NoError(t, err)
	first := j.next(t)
	require.Equal(t, 1, first.Proposal.Revision)
	require.Empty(t, first.Proposal.Feedback)
	before := <-prompts
	change := RevisionRequest{Index: 1, Revision: 1, Feedback: "Use a new method"}
	require.NoError(t, c.Revise(t.Context(), r.ID, change))
	after := j.next(t)
	require.Equal(t, 2, after.Proposal.Revision)
	require.Equal(t, change.Feedback, after.Proposal.Feedback)
	require.Empty(t, after.Steps)
	require.Empty(t, after.WorkflowID)
	prompt := <-prompts
	require.Equal(t, before.StepsLeft, prompt.StepsLeft)
	require.Equal(t, before.ActivitiesLeft, prompt.ActivitiesLeft)
	require.Equal(t, change.Feedback, prompt.Feedback)
	require.Len(t, prompt.PreviousProposal, 1)
	require.Equal(t, "echo original > sample", prompt.PreviousProposal[0].Command)
	require.ErrorIs(t, c.Revise(t.Context(), r.ID, change), ErrNoProposal)
	require.ErrorIs(t, c.Approve(t.Context(), r.ID, 1), ErrNoProposal)
	approval := Approval{Index: 1, Revision: 1, Edits: []CommandEdit{{Name: "prepare", Command: "echo private"}}}
	require.ErrorIs(t, c.ApproveStep(t.Context(), r.ID, approval), ErrNoProposal)
	approval.Revision = 2
	require.NoError(t, c.ApproveStep(t.Context(), r.ID, approval))
	next := j.next(t)
	require.Equal(t, 1, next.Proposal.Revision)
	require.Equal(t, 2, next.Proposal.Index)
	require.Equal(t, "echo private", next.Steps[0].Activities[0].Command)
	require.Equal(t, "echo revised", next.Steps[0].Activities[0].ProposedCommand)
	prompt = <-prompts
	require.Empty(t, prompt.Feedback)
	require.Empty(t, prompt.PreviousProposal)
	require.Empty(t, prompt.History[0].Activities[0].Command)
	require.Empty(t, prompt.History[0].Activities[0].ProposedCommand)
	require.Equal(t, 1, prompt.StepsLeft)
	require.Equal(t, 1, prompt.ActivitiesLeft)
	require.NoError(t, c.Approve(t.Context(), r.ID, 2))
	final := await(t, j.journal)
	require.Equal(t, "completed", final.Status, final.Error)
	require.Len(t, final.Steps, 2)
	require.Equal(t, 2, final.Steps[0].Revision)
	require.Equal(t, change.Feedback, final.Steps[0].Feedback)
	require.Empty(t, final.Steps[1].Feedback)
}

func TestFinishRemainsAvailableAtTheRevisionLimit(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	calls := 0
	task := revisionTask(func(s State) (Decision, error) {
		calls++
		return proposalFor(s)
	})
	r, err := c.Start(t.Context(), revisionGoal(), task)
	require.NoError(t, err)
	j.next(t)
	finish := RevisionRequest{Index: 1, Revision: 1, Finish: true}
	require.ErrorIs(t, c.Revise(t.Context(), r.ID, finish), ErrCannotFinish)
	require.NoError(t, c.Approve(t.Context(), r.ID, 1))
	second := j.next(t)
	for rev := 1; rev <= 3; rev++ {
		change := RevisionRequest{Index: 2, Revision: rev, Feedback: fmt.Sprintf("revision %d", rev)}
		require.NoError(t, c.Revise(t.Context(), r.ID, change))
		rerun := j.next(t)
		require.Equal(t, rev+1, rerun.Proposal.Revision)
		require.Equal(t, change.Feedback, rerun.Proposal.Feedback)
		require.Equal(t, second.Steps, rerun.Steps)
	}
	limited := RevisionRequest{Index: 2, Revision: 4, Feedback: "extra"}
	require.ErrorIs(t, c.Revise(t.Context(), r.ID, limited), ErrRevisionLimit)
	finish.Index = 2
	require.ErrorIs(t, c.Revise(t.Context(), r.ID, finish), ErrNoProposal)
	finish.Revision = 4
	require.NoError(t, c.Revise(t.Context(), r.ID, finish))
	final := await(t, j.journal)
	require.Equal(t, "completed", final.Status, final.Error)
	require.Contains(t, final.Summary, "Finished by the reviewer")
	require.Nil(t, final.Proposal)
	require.Equal(t, second.Steps, final.Steps)
	require.Equal(t, "graph", final.WorkflowID)
	require.Equal(t, 5, calls)
	require.ErrorIs(t, c.Revise(t.Context(), r.ID, finish), ErrNoProposal)
	require.ErrorIs(t, c.ApproveStep(t.Context(), r.ID, Approval{Index: 2, Revision: 4}), ErrNoProposal)
}

func TestRevisionValidationAndScope(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	r := revisionGoal()
	r.Provider, r.Model = "builtin", ""
	run, err := c.Start(t.Context(), r, revisionTask(proposalFor))
	require.NoError(t, err)
	j.next(t)
	for _, invalid := range []RevisionRequest{
		{Index: 0, Revision: 1, Feedback: "comment"}, {Index: 1, Feedback: "comment"},
		{Index: 1, Revision: 1}, {Index: 1, Revision: 1, Feedback: " \t\n"},
		{Index: 1, Revision: 1, Feedback: "x\u202e"}, {Index: 1, Revision: 1, Feedback: "x", Finish: true},
		{Index: 1, Revision: 1, Feedback: strings.Repeat("á", 751)},
	} {
		require.ErrorIs(t, c.Revise(t.Context(), run.ID, invalid), ErrInvalidRevision)
	}
	change := RevisionRequest{Index: 1, Revision: 1, Feedback: "comment"}
	require.ErrorIs(t, c.Revise(t.Context(), run.ID, change), ErrCannotRevise)
	require.NoError(t, c.Approve(t.Context(), run.ID, 1))
	j.next(t)
	finish := RevisionRequest{Index: 2, Revision: 1, Finish: true}
	require.NoError(t, c.Revise(t.Context(), run.ID, finish))
	require.Equal(t, "completed", await(t, j.journal).Status)
	catalog := sampleTask(&scripted{output: func(s State) (Decision, error) {
		name := "load"
		if len(s.History) > 0 {
			name = "train"
		}
		return Decision{Reason: "plan", Actions: []Action{{Template: name}}}, nil
	}})
	run, err = c.Start(t.Context(), reviewRequest(), catalog)
	require.NoError(t, err)
	require.Zero(t, j.next(t).Proposal.Revision)
	require.ErrorIs(t, c.Revise(t.Context(), run.ID, change), ErrCannotRevise)
	require.NoError(t, c.Approve(t.Context(), run.ID, 1))
	j.next(t)
	require.ErrorIs(t, c.Revise(t.Context(), run.ID, finish), ErrCannotFinish)
	require.NoError(t, c.Cancel(run.ID))
	require.Equal(t, "cancelled", await(t, j.journal).Status)
}

func TestRacingApprovalAndRevisionConsumeOneProposal(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	req := revisionGoal()
	req.MaxSteps = 1
	run, err := c.Start(t.Context(), req, revisionTask(proposalFor))
	require.NoError(t, err)
	j.next(t)
	responses := make(chan error, 2)
	go func() { responses <- c.Approve(t.Context(), run.ID, 1) }()
	go func() {
		responses <- c.Revise(t.Context(), run.ID, RevisionRequest{Index: 1, Revision: 1, Feedback: "redo"})
	}()
	first, second := <-responses, <-responses
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, ErrNoProposal)
	select {
	case proposal := <-j.proposed:
		require.Equal(t, 2, proposal.Proposal.Revision)
		require.NoError(t, c.ApproveStep(t.Context(), run.ID, Approval{Index: 1, Revision: 2}))
		require.Len(t, await(t, j.journal).Steps, 1)
	case final := <-j.terminal:
		require.Len(t, final.Steps, 1)
		require.Equal(t, 1, final.Steps[0].Revision)
	case <-time.After(3 * time.Second):
		t.Fatal("approval and revision both stalled")
	}
}

func TestRevisionDeadlineAndCancellation(t *testing.T) {
	for _, scenario := range []string{"deadline", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				j := newReviewJournal()
				c := New(t.Context(), j)
				defer c.Close()
				var work context.Context
				task := revisionTask(func(s State) (Decision, error) {
					if s.Feedback != "" {
						<-work.Done()
						return Decision{}, work.Err()
					}
					return proposalFor(s)
				})
				open := task.Open
				task.Open = func(ctx context.Context, id string) (Agent, error) { work = ctx; return open(ctx, id) }
				run, err := c.Start(t.Context(), revisionGoal(), task)
				require.NoError(t, err)
				j.next(t)
				time.Sleep(45 * time.Second)
				change := RevisionRequest{Index: 1, Revision: 1, Feedback: "redo"}
				require.NoError(t, c.Revise(t.Context(), run.ID, change))
				require.ErrorIs(t, c.Approve(t.Context(), run.ID, 1), ErrNoProposal)
				require.ErrorIs(t, c.Revise(t.Context(), run.ID, change), ErrNoProposal)
				if scenario == "cancel" {
					require.NoError(t, c.Cancel(run.ID))
				} else {
					time.Sleep(16 * time.Second)
				}
				end := await(t, j.journal)
				require.Nil(t, end.Proposal)
				require.Empty(t, end.Steps)
				if scenario == "cancel" {
					require.Equal(t, "cancelled", end.Status)
				} else {
					require.Contains(t, end.Error, "time limit")
				}
			})
		})
	}
}

func TestRevisionFailurePreservesCompletedSteps(t *testing.T) {
	for _, scenario := range []string{"empty", "provider", "image", "syntax"} {
		t.Run(scenario, func(t *testing.T) {
			j := newReviewJournal()
			c := New(t.Context(), j)
			defer c.Close()
			task := revisionTask(func(s State) (Decision, error) {
				if s.Feedback == "" {
					return proposalFor(s)
				}
				switch scenario {
				case "provider":
					return Decision{}, errors.New("inference unavailable")
				case "syntax":
					return Decision{}, ErrFormat
				case "image":
					return Decision{Reason: "bad", Actions: []Action{{Name: "other", Image: "unknown", Command: "exit 1"}}}, nil
				default:
					return Decision{Reason: "stop", Done: true}, nil
				}
			})
			run, err := c.Start(t.Context(), revisionGoal(), task)
			require.NoError(t, err)
			j.next(t)
			require.NoError(t, c.Approve(t.Context(), run.ID, 1))
			second := j.next(t)
			require.NoError(t, c.Revise(t.Context(), run.ID, RevisionRequest{Index: 2, Revision: 1, Feedback: "adjust"}))
			if scenario != "provider" {
				kept := j.next(t)
				require.Contains(t, kept.Proposal.RevisionError, "previous commands")
				require.Equal(t, 2, kept.Proposal.Revision)
				require.Equal(t, second.Proposal.Activities, kept.Proposal.Activities)
				require.Equal(t, second.Steps, kept.Steps)
				require.ErrorIs(t, c.Approve(t.Context(), run.ID, 2), ErrNoProposal)
				require.NoError(t, c.ApproveStep(t.Context(), run.ID, Approval{Index: 2, Revision: 2}))
				final := await(t, j.journal)
				require.Equal(t, "completed", final.Status)
				require.Len(t, final.Steps, 2)
				require.Equal(t, second.Proposal.Activities, final.Steps[1].Activities)
				return
			}
			final := await(t, j.journal)
			require.Equal(t, "failed", final.Status)
			require.Nil(t, final.Proposal)
			require.Equal(t, second.Steps, final.Steps)
			require.Equal(t, "graph", final.WorkflowID)
			require.Contains(t, final.Error, "inference unavailable")
		})
	}
}
