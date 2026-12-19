package harness

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type reviewJournal struct {
	journal
	proposed chan Run
	fail     func(Run) error
}

func newReviewJournal() reviewJournal {
	return reviewJournal{journal: journal{terminal: make(chan Run, 4)}, proposed: make(chan Run, 4)}
}

func (j reviewJournal) Save(ctx context.Context, r Run) error {
	if j.fail != nil {
		if err := j.fail(r); err != nil {
			return err
		}
	}
	if r.Proposal != nil {
		r.Steps = slices.Clone(r.Steps)
		j.proposed <- r
	}
	return j.journal.Save(ctx, r)
}

func (j reviewJournal) next(t *testing.T) Run {
	t.Helper()
	select {
	case r := <-j.proposed:
		require.Equal(t, "running", r.Status)
		require.Equal(t, "pending", r.Proposal.Status)
		require.Equal(t, len(r.Steps)+1, r.Proposal.Index)
		require.Nil(t, r.Proposal.ApprovedAt)
		require.Empty(t, r.Proposal.VersionID)
		require.Empty(t, r.Proposal.ExecutionID)
		return r
	case r := <-j.terminal:
		t.Fatalf("finished before proposing a step: %+v", r)
	case <-time.After(3 * time.Second):
		t.Fatal("no proposal")
	}
	return Run{}
}

func reviewTask(applied *atomic.Int32) Task {
	task := sampleTask(&scripted{output: func(s State) (Decision, error) {
		switch len(s.History) {
		case 0:
			return Decision{Reason: "load", Actions: []Action{{Template: "load"}}}, nil
		case 1:
			return Decision{Reason: s.History[0].Observation, Actions: []Action{{Template: "train", Repeat: 2}}}, nil
		default:
			return Decision{Done: true, Reason: "target met"}, nil
		}
	}})
	apply := task.Apply
	task.Apply = func(ctx context.Context, r *Run, save func() error) error {
		applied.Add(1)
		return apply(ctx, r, save)
	}
	return task
}

func reviewRequest() Request {
	r := exampleRequest()
	r.ReviewSteps, r.MaxPerTemplate = true, 2
	return r
}

func TestReviewGatesEachBatchOnce(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	var applied atomic.Int32
	initial, err := c.Start(t.Context(), reviewRequest(), reviewTask(&applied))
	require.NoError(t, err)
	first := j.next(t)
	require.Equal(t, initial.ID, first.ID)
	require.Empty(t, first.Steps)
	require.Empty(t, first.WorkflowID)
	require.Equal(t, "load", first.Proposal.Activities[0].Name)
	require.Equal(t, float64(2), first.Proposal.Capacity[0].CPU)
	require.ErrorIs(t, c.Approve(t.Context(), first.ID, 2), ErrNoProposal)
	require.ErrorIs(t, c.Approve(t.Context(), "other", 1), ErrNoProposal)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, c.Approve(cancelled, first.ID, 1), context.Canceled)
	require.Zero(t, applied.Load())
	results := make(chan error, 8)
	for range cap(results) {
		go func() { results <- c.Approve(t.Context(), first.ID, 1) }()
	}
	successes := 0
	for range cap(results) {
		if err = <-results; err == nil {
			successes++
		} else {
			require.ErrorIs(t, err, ErrNoProposal)
		}
	}
	require.Equal(t, 1, successes)
	second := j.next(t)
	require.Len(t, second.Steps, 1)
	require.NotNil(t, second.Steps[0].ApprovedAt)
	require.Equal(t, first.Proposal.Activities, second.Steps[0].Activities)
	require.Equal(t, "score=0.9", second.Proposal.Reason)
	require.Len(t, second.Proposal.Activities, 2)
	require.Equal(t, "train-2", second.Proposal.Activities[1].Name)
	require.Equal(t, []string{"load"}, second.Proposal.Activities[1].DependsOn)
	require.ErrorIs(t, c.Approve(t.Context(), first.ID, 1), ErrNoProposal)
	require.Equal(t, int32(1), applied.Load())
	require.NoError(t, c.Approve(t.Context(), first.ID, 2))
	final := await(t, j.journal)
	require.Equal(t, "completed", final.Status, final.Error)
	require.Equal(t, "target met", final.Summary)
	require.Nil(t, final.Proposal)
	require.Len(t, final.Steps, 2)
	require.NotNil(t, final.Steps[1].ApprovedAt)
	require.Equal(t, second.Proposal.Activities, final.Steps[1].Activities)
	require.Equal(t, int32(2), applied.Load())
	require.ErrorIs(t, c.Approve(t.Context(), first.ID, 2), ErrNoProposal)
}

func TestReviewCancellationAndShutdown(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	var applied atomic.Int32
	for range 2 {
		_, err := c.Start(t.Context(), reviewRequest(), reviewTask(&applied))
		require.NoError(t, err)
	}
	first, second := j.next(t), j.next(t)
	require.NoError(t, c.Cancel(first.ID))
	require.ErrorIs(t, c.Approve(t.Context(), first.ID, 1), ErrNoProposal)
	stopped := await(t, j.journal)
	require.Equal(t, first.ID, stopped.ID)
	require.Equal(t, "cancelled", stopped.Status)
	require.Nil(t, stopped.Proposal)
	require.Empty(t, stopped.Steps)
	require.NoError(t, c.Approve(t.Context(), second.ID, 1))
	next := j.next(t)
	require.Equal(t, second.ID, next.ID)
	c.Close()
	require.Empty(t, c.pending)
	require.ErrorIs(t, c.Approve(t.Context(), second.ID, 2), ErrNoProposal)
	stopped = await(t, j.journal)
	require.Equal(t, "cancelled", stopped.Status)
	require.Nil(t, stopped.Proposal)
	require.Len(t, stopped.Steps, 1)
	require.Equal(t, "completed", stopped.Steps[0].Status)
	require.Equal(t, int32(1), applied.Load())
}

func TestReviewTimeCountsAgainstBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j := newReviewJournal()
		c := New(t.Context(), j)
		defer c.Close()
		var applied atomic.Int32
		run, err := c.Start(t.Context(), reviewRequest(), reviewTask(&applied))
		require.NoError(t, err)
		j.next(t)
		time.Sleep(2 * time.Minute)
		require.ErrorIs(t, c.Approve(t.Context(), run.ID, 1), ErrNoProposal)
		r := await(t, j.journal)
		require.Equal(t, "failed", r.Status)
		require.Contains(t, r.Error, "time limit")
		require.Nil(t, r.Proposal)
		require.Empty(t, r.Steps)
		require.Zero(t, applied.Load())
	})
}

func TestReviewCheckpointErrorsPreventExecution(t *testing.T) {
	for _, phase := range []string{"proposal", "approval", "inventory"} {
		t.Run(phase, func(t *testing.T) {
			failure := errors.New("failed " + phase)
			j := newReviewJournal()
			j.fail = func(r Run) error {
				if r.Status == "running" && (phase == "proposal" && r.Proposal != nil || phase == "approval" && len(r.Steps) > 0) {
					return failure
				}
				return nil
			}
			c := New(t.Context(), j)
			defer c.Close()
			var applied atomic.Int32
			task := reviewTask(&applied)
			if phase == "inventory" {
				calls := 0
				task.Inventory = func(context.Context) ([]Capacity, error) {
					calls++
					if calls > 1 {
						return nil, failure
					}
					return nil, nil
				}
			}
			run, err := c.Start(t.Context(), reviewRequest(), task)
			require.NoError(t, err)
			if phase != "proposal" {
				j.next(t)
				err = c.Approve(t.Context(), run.ID, 1)
				if phase == "approval" {
					require.ErrorIs(t, err, failure)
				} else {
					require.NoError(t, err)
				}
			}
			final := await(t, j.journal)
			require.Equal(t, "failed", final.Status)
			require.Contains(t, final.Error, failure.Error())
			require.Nil(t, final.Proposal)
			require.Empty(t, final.WorkflowID)
			require.ErrorIs(t, c.Approve(t.Context(), run.ID, 1), ErrNoProposal)
			require.Zero(t, applied.Load())
		})
	}
}

func TestAutomaticRunNeverNeedsApproval(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	var applied atomic.Int32
	r := reviewRequest()
	r.ReviewSteps = false
	run, err := c.Start(t.Context(), r, reviewTask(&applied))
	require.NoError(t, err)
	final := await(t, j.journal)
	require.Equal(t, "completed", final.Status, final.Error)
	require.Empty(t, j.proposed)
	require.Equal(t, int32(2), applied.Load())
	for _, step := range final.Steps {
		require.Nil(t, step.ApprovedAt)
	}
	require.ErrorIs(t, c.Approve(t.Context(), run.ID, 1), ErrNoProposal)
}
