package harness

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type journal struct {
	Journal
	terminal chan Run
	failure  error
}

func (j journal) Save(_ context.Context, r Run) error {
	if r.Status != "running" {
		j.terminal <- r
	}
	return j.failure
}

type scripted struct {
	calls  int
	output func(State) (Decision, error)
}

func (a *scripted) Decide(s State) (Decision, error) {
	a.calls++
	return a.output(s)
}
func (a *scripted) Close() {}
func sampleTask(a *scripted) Task {
	return Task{
		Catalog:   exampleCatalog(),
		Inventory: func(context.Context) ([]Capacity, error) { return []Capacity{{CPU: 2, MemoryBytes: 8192}}, nil },
		Open:      func(context.Context, string) (Agent, error) { return a, nil },
		Apply: func(ctx context.Context, r *Run, save func() error) error {
			step := &r.Steps[len(r.Steps)-1]
			step.WorkflowID = "graph"
			step.Observation = "score=0.9"
			return save()
		},
	}
}

func await(t *testing.T, j journal) Run {
	t.Helper()
	select {
	case r := <-j.terminal:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("no terminal event")
		return Run{}
	}
}

func TestFeedbackCorrectionAndStop(t *testing.T) {
	j := journal{terminal: make(chan Run, 1)}
	c := New(t.Context(), j)
	a := &scripted{}
	a.output = func(s State) (Decision, error) {
		switch a.calls {
		case 1:
			return Decision{}, ErrFormat
		case 2:
			if s.Correction == "" {
				return Decision{}, errors.New("expected correction")
			}
			return Decision{Reason: "load", Actions: []Action{{Template: "load"}}}, nil
		default:
			b, _ := json.Marshal(s)
			if len(s.History) != 1 || s.History[0].Observation != "score=0.9" || s.StepsLeft != 3 || s.ActivitiesLeft != 5 || s.SecondsLeft == 0 || s.Capacity[0].CPU != 2 {
				return Decision{}, errors.New(string(b))
			}
			return Decision{Reason: "target met", Done: true}, nil
		}
	}
	initial, err := c.Start(t.Context(), exampleRequest(), sampleTask(a))
	require.NoError(t, err)
	require.Equal(t, "running", initial.Status)
	final := await(t, j)
	require.Equal(t, initial.ID, final.ID)
	require.Equal(t, "completed", final.Status, final.Error)
	require.Equal(t, "target met", final.Summary)
	require.Equal(t, "graph", final.WorkflowID)
	require.Len(t, final.Steps, 1)
	require.Equal(t, 3, a.calls)
}

func TestCoordinatorBoundedRetriesAndBudgets(t *testing.T) {
	for _, test := range []struct {
		required, template, status string
		calls                      int
	}{
		{"compare", "load", "failed", 3},
		{"", "load", "completed", 1},
		{"", "bogus", "failed", 3},
	} {
		j := journal{terminal: make(chan Run, 1)}
		c := New(t.Context(), j)
		r := exampleRequest()
		r.RequiredActivity = test.required
		r.MaxSteps = 1
		a := &scripted{output: func(s State) (Decision, error) {
			return Decision{Reason: "try", Actions: []Action{{Template: test.template}}}, nil
		}}
		_, err := c.Start(t.Context(), r, sampleTask(a))
		require.NoError(t, err)
		final := await(t, j)
		require.Equal(t, test.status, final.Status)
		require.Equal(t, test.calls, a.calls)
	}
}

func TestConcurrentRunsCancelIndependently(t *testing.T) {
	j := journal{terminal: make(chan Run, 4)}
	c := New(t.Context(), j)
	task := sampleTask(nil)
	task.Open = func(ctx context.Context, id string) (Agent, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ids := map[string]bool{}
	for range 4 {
		run, err := c.Start(t.Context(), exampleRequest(), task)
		require.NoError(t, err)
		ids[run.ID] = true
	}
	_, err := c.Start(t.Context(), exampleRequest(), task)
	require.ErrorIs(t, err, ErrBusy)
	require.ErrorIs(t, c.Cancel("bad"), ErrInactive)
	for id := range ids {
		require.NoError(t, c.Cancel(id))
		stopped := await(t, j)
		require.Equal(t, id, stopped.ID)
		require.Equal(t, "cancelled", stopped.Status)
	}
}

func TestNoExecutionWithoutCheckpoint(t *testing.T) {
	j := journal{failure: errors.New("unavailable")}
	c := New(t.Context(), j)
	_, err := c.Start(t.Context(), Request{}, Task{})
	require.ErrorContains(t, err, "profile")
	_, err = c.Start(t.Context(), exampleRequest(), Task{})
	require.ErrorIs(t, err, j.failure)
}

func TestCloseDrainsActiveWorkersAndPreventsFurtherSubmissions(t *testing.T) {
	j := journal{terminal: make(chan Run, 4)}
	c := New(t.Context(), j)
	task := sampleTask(nil)
	task.Open = func(ctx context.Context, id string) (Agent, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	for range 4 {
		_, err := c.Start(t.Context(), exampleRequest(), task)
		require.NoError(t, err)
	}
	c.Close()
	c.Close()
	require.Empty(t, c.active)
	require.Len(t, j.terminal, 4)
	for range 4 {
		require.Equal(t, "cancelled", await(t, j).Status)
	}
	_, err := c.Start(t.Context(), exampleRequest(), task)
	require.ErrorIs(t, err, ErrClosed)
}

func TestFeedbackChangesNextBatchAndAccountsForPreviousCost(t *testing.T) {
	for _, test := range []struct {
		score, next string
	}{{"0.4", "train"}, {"0.9", "publish"}} {
		t.Run(test.score, func(t *testing.T) {
			j := journal{terminal: make(chan Run, 1)}
			c := New(t.Context(), j)
			defer c.Close()
			a := &scripted{output: func(s State) (Decision, error) {
				if len(s.History) == 0 {
					return Decision{Reason: "establish baseline", Actions: []Action{{Template: "load"}}}, nil
				}
				if s.EstimatedCostLeft == nil || *s.EstimatedCostLeft != 1.25 {
					return Decision{}, errors.New("unexpected remaining allowance")
				}
				if s.History[0].Observation == "score=0.9" {
					return Decision{Reason: "publish passing score", Done: true, Actions: []Action{{Template: "publish"}}}, nil
				}
				return Decision{Reason: "retry with training", Done: true, Actions: []Action{{Template: "train"}}}, nil
			}}
			task := sampleTask(a)
			task.Catalog = append(task.Catalog, Template{Name: "publish", DependsOn: []string{"load"}})
			task.Apply = func(ctx context.Context, r *Run, save func() error) error {
				step := &r.Steps[len(r.Steps)-1]
				step.EstimatedCost = 0.75
				step.Observation = "score=" + test.score
				return save()
			}
			r := exampleRequest()
			limit := 2.0
			r.Activities = append(r.Activities, "publish")
			r.Mode, r.EnvironmentID, r.MaxEstimatedCost = "execute", "local", &limit
			_, err := c.Start(t.Context(), r, task)
			require.NoError(t, err)
			got := await(t, j)
			require.Equal(t, "completed", got.Status, got.Error)
			require.Len(t, got.Steps, 2)
			require.Equal(t, test.next, got.Steps[1].Activities[0].Name)
			require.Equal(t, 2.0, *got.Request.MaxEstimatedCost)
		})
	}
}

func TestHarnessStopsBeforeUnaffordableAtomicStep(t *testing.T) {
	catalog := []Template{
		{Name: "load"},
		{Name: "train", Atomic: true, ActivityCount: 4, DependsOn: []string{"load"}},
		{Name: "compare", DependsOn: []string{"train"}},
	}
	request := exampleRequest()
	request.MaxActivities = 3
	j := journal{terminal: make(chan Run, 1)}
	c := New(t.Context(), j)
	defer c.Close()
	a := &scripted{output: func(s State) (Decision, error) {
		return Decision{Reason: "get data", Actions: []Action{{Template: "load"}}}, nil
	}}
	task := sampleTask(a)
	task.Catalog = catalog
	_, err := c.Start(t.Context(), request, task)
	require.NoError(t, err)
	run := await(t, j)
	require.Len(t, run.Steps, 1)
	require.Equal(t, 1, a.calls)
	require.Equal(t, "completed", run.Status)
	require.Contains(t, run.Summary, "budget")
	request.Activities = []string{"train"}
	catalog[1].DependsOn = nil
	_, err = request.Select(catalog)
	require.ErrorContains(t, err, "starting activity")
}
