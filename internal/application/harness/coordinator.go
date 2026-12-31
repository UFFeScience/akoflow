package harness

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/UFFeScience/akoflow/internal/operationerror"
	"github.com/google/uuid"
)

var ErrFormat = errors.New("return only a JSON decision matching the requested schema")
var errInvalidDecision = errors.New("invalid harness decision after three attempts")
var ErrBusy = errors.New("four harnesses are already active")
var ErrInactive = errors.New("harness is no longer active")
var ErrClosed = errors.New("harness coordinator is shutting down")
var ErrResetActive = errors.New("stop running harnesses before resetting this instance")

type Coordinator struct {
	Journal
	root    context.Context
	mu      sync.Mutex
	active  map[string]context.CancelFunc
	pending map[string]*review
	closed  bool
	workers sync.WaitGroup
}

func New(ctx context.Context, j Journal) *Coordinator {
	return &Coordinator{Journal: j, root: ctx, active: make(map[string]context.CancelFunc), pending: make(map[string]*review)}
}

type Task struct {
	Tools                []Tool
	CompileFlow          CompileFlow
	CatalogVersion       string
	EnvironmentVersionID string
	Open                 func(context.Context, string) (Agent, error)
	Inventory            func(context.Context) ([]Capacity, error)
	Apply                func(ctx context.Context, run *Run, checkpoint func() error) error
	Catalog              []Template
}

func (c *Coordinator) Start(ctx context.Context, r Request, t Task) (Run, error) {
	if r.CatalogVersion == "" {
		r.CatalogVersion = t.CatalogVersion
	}
	if r.MaxPerTemplate == 0 {
		r.MaxPerTemplate = 1
	}
	profile, err := r.Validate()
	if err != nil {
		return Run{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.root.Err() != nil {
		return Run{}, ErrClosed
	}
	if len(c.active) >= 4 {
		return Run{}, ErrBusy
	}
	now := time.Now().UTC()
	run := Run{ID: uuid.NewString(), CreatedAt: now, UpdatedAt: now, Status: "running", Request: r, Steps: []Step{}}
	run.IsolatedActivities = len(r.Containers) != 0
	run.EnvironmentVersionID = t.EnvironmentVersionID
	if err = c.Save(ctx, run); err != nil {
		return Run{}, err
	}
	work, cancel := context.WithTimeout(c.root, time.Duration(r.TimeoutMinutes)*time.Minute)
	c.active[run.ID] = cancel
	c.workers.Add(1)
	go c.process(work, run, profile, t)
	return run, nil
}

// Stop new submissions and flush final native job IDs before closing SQLite.
func (c *Coordinator) Close() {
	c.mu.Lock()
	c.closed = true
	for _, cancel := range c.active {
		cancel()
	}
	c.mu.Unlock()
	c.workers.Wait()
}

// ResetIfIdle prevents a new worker from starting between the idle check
// and the daemon scheduling its factory reset.
func (c *Coordinator) ResetIfIdle(ctx context.Context, reset func(context.Context) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.active) != 0 || c.closed {
		return ErrResetActive
	}
	if err := reset(ctx); err != nil {
		return err
	}
	c.closed = true
	return nil
}

func (c *Coordinator) Cancel(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cancel := c.active[id]; cancel != nil {
		cancel()
		return nil
	}
	return ErrInactive
}

func (c *Coordinator) process(ctx context.Context, run Run, p Profile, t Task) {
	defer c.workers.Done()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.active[run.ID]()
		delete(c.active, run.ID)
	}()
	save := func() error {
		run.UpdatedAt = time.Now().UTC()
		return c.Save(context.WithoutCancel(ctx), run)
	}
	err := c.execute(ctx, &run, p, t, save)
	switch {
	case ctx.Err() != nil && err != nil && !errors.Is(err, ctx.Err()) && len(run.Steps) > 0 && run.Steps[len(run.Steps)-1].ExecutionID != "":
		run.Status = "failed"
		run.Error = operationerror.Sanitize(err.Error())
	case errors.Is(ctx.Err(), context.Canceled):
		run.Status = "cancelled"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		run.Status = "failed"
		run.Error = "Harness time limit reached."
	case errors.Is(err, errGoalUnconfirmed):
		run.Status = "stopped"
	case err != nil:
		run.Status = "failed"
		run.Error = operationerror.Sanitize(err.Error())
	default:
		run.Status = "completed"
	}
	if n := len(run.Steps); n > 0 && run.Steps[n-1].Status == "running" {
		run.Steps[n-1].Status = run.Status
	}
	if err := save(); err != nil {
		log.Printf("persist harness %s status: %v", run.ID, err)
	}
}

func (c *Coordinator) execute(ctx context.Context, r *Run, p Profile, t Task, save func() error) error {
	agent, err := t.Open(ctx, r.ID)
	if err != nil {
		return err
	}
	defer agent.Close()
	s := State{
		IsolatedActivities: r.IsolatedActivities,
		GoalLoop:           r.Request.GoalLoop, Tools: t.Tools,
		Operators:        t.CompileFlow != nil && wantsOperators(r.Request),
		Containers:       r.Request.Containers,
		Context:          r.Request.Context,
		RequiredActivity: r.Request.RequiredActivity, Goal: r.Request.Goal, Profile: p, Mode: r.Request.Mode, Catalog: t.Catalog,
		StepsLeft: r.Request.MaxSteps, ActivitiesLeft: r.Request.MaxActivities, MaxPerTemplate: r.Request.MaxPerTemplate, History: []History{},
	}
	s.EstimatedCostLeft = r.Request.MaxEstimatedCost
	for s.CheckOnly || s.StepsLeft > 0 && s.ActivitiesLeft > 0 {
		step, done, err := c.nextStep(ctx, r, s, t, agent, save)
		if err != nil {
			return err
		}
		if s.CheckOnly {
			if end, err := s.recordAssessment(r, step.Reason, done, save); end {
				return err
			}
			continue
		}
		if len(step.Activities) == 0 {
			r.Summary = step.Reason
			if s.GoalLoop {
				return errGoalUnconfirmed
			}
			return nil
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if r.Request.ReviewSteps {
			if _, err = t.Inventory(ctx); err != nil {
				return err
			}
		}
		err = t.Apply(ctx, r, save)
		current := &r.Steps[len(r.Steps)-1]
		switch {
		case err == nil:
			current.Status = "completed"
		case s.GoalLoop && errors.Is(err, ErrBatchFailed) && ctx.Err() == nil:
			current.Status = "failed"
		default:
			return err
		}
		r.WorkflowID = current.WorkflowID
		s.observe(*current)
		s.EstimatedCostLeft = r.Request.RemainingCost(r.Steps)
		if done && !s.GoalLoop {
			r.Summary = step.Reason
			return nil
		}
		if !s.GoalLoop && s.RequiredActivity == "" && !s.hasNextActivity() {
			r.Summary = "No additional activity fits the remaining budget and occurrence limits."
			return nil
		}
		if err = save(); err != nil {
			return err
		}
	}
	if s.GoalLoop {
		r.Summary = "The last batch failed and no more work fits the run limits."
		return errGoalUnconfirmed
	}
	if s.RequiredActivity != "" {
		return fmt.Errorf("budget exhausted before the required activity %s", s.RequiredActivity)
	}
	r.Summary = "Stopped at the configured budget. Review the last workflow before continuing."
	return nil
}

func (s State) choose(agent Agent, run *Run, compile CompileFlow) (Step, bool, error) {
	completed := map[string][]string{}
	for _, previous := range s.History {
		for _, a := range previous.Activities {
			completed[a.Template] = append(completed[a.Template], a.Name)
		}
	}
	path, err := requiredPath(s.Catalog, s.RequiredActivity, completed)
	if err != nil {
		return Step{}, false, err
	}
	s.RequiredPath = path
	reviewDraft := false
	for attempt := range 3 {
		request := s
		request.CheckOnly = s.CheckOnly || reviewDraft
		d, err := agent.Decide(request)
		if err != nil && !errors.Is(err, ErrFormat) {
			return Step{}, false, err
		}
		if reviewDraft {
			reviewDraft = false
			if err != nil || !d.Done || len(d.Actions) > 0 || len(d.Flow) > 0 || d.BlockedReason != "" {
				s.Correction = "Only add the missing part of the plan. Use new names and depend on existing activities."
				continue
			}
		}
		var nodes []Activity
		var flow *FlowPlan
		if err == nil {
			var reason string
			reason, err = s.blockedDecision(d, attempt == 2)
			if err == nil && reason != "" {
				run.BlockedReason = reason
				if s.CheckOnly {
					run.Steps[len(run.Steps)-1].Assessment = reason
				}
				return Step{}, false, errGoalUnconfirmed
			}
		}
		if err == nil {
			err = s.validateAssessment(d)
		}
		if err == nil {
			nodes, err = s.Expand(d)
			if errors.Is(err, errExternalInput) && s.Feedback == "" {
				run.BlockedReason = err.Error()
				return Step{}, false, errGoalUnconfirmed
			}
		}
		if err == nil && len(d.Flow) != 0 && string(d.Flow) != "null" {
			flow, err = s.prepareFlow(run, d, nodes, compile)
		}
		if err == nil && s.Feedback != "" && len(nodes) == 0 {
			err = errors.New("replace the proposed batch with at least one activity")
		}
		if err == nil {
			return Step{
				Index: len(s.History) + 1, Status: "running", Reason: d.Reason, Activities: nodes, Flow: flow,
				Capacity: s.Capacity, SecondsLeft: s.SecondsLeft,
			}, d.Done, nil
		}
		// In compose mode a model may repeat a batch that the reviewer already saved.
		// Spend one retry assessing the plan only. A name collision never proves completion.
		reviewDraft = attempt == 0 && errors.Is(err, errNameCollision) && s.Mode == "compose" && len(s.History) > 0 && s.Feedback == "" && !s.GoalLoop
		s.Correction = err.Error()
	}
	return Step{}, false, fmt.Errorf("%w: %s", errInvalidDecision, s.Correction)
}

func (s State) hasNextActivity() bool {
	if len(s.Containers) > 0 {
		return true
	}
	counts := map[string]int{}
	for _, step := range s.History {
		for _, a := range step.Activities {
			counts[a.Template]++
		}
	}
	return canStart(s.Catalog, counts, s.ActivitiesLeft, s.MaxPerTemplate)
}
