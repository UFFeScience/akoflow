package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrInvalidRevision = errors.New("provide the pending index and revision, and either feedback of 1–1500 bytes or finish=true")
var ErrRevisionLimit = errors.New("this proposal has already been revised three times")
var ErrCannotRevise = errors.New("revisions require a generated proposal from a connected model")
var ErrCannotFinish = errors.New("finish requires a completed step and a pending proposal from a container list")

type RevisionRequest struct {
	// Exact proposal.index from get_harness.
	Index int `json:"index"`
	// Exact proposal.revision from get_harness, starting at one.
	Revision int `json:"revision"`
	// Comment to send to the connected model. Do not include secrets. Up to 1500 bytes.
	Feedback string `json:"feedback,omitempty"`
	// Finish with the already completed steps, discarding the pending batch. Omit feedback.
	Finish bool `json:"finish,omitempty"`
}

func (c *Coordinator) Revise(ctx context.Context, id string, r RevisionRequest) error {
	if r.Index < 1 || r.Index > 32 || r.Revision < 1 || r.Finish == (r.Feedback != "") {
		return ErrInvalidRevision
	}
	if !r.Finish {
		r.Feedback = strings.TrimSpace(r.Feedback)
		if r.Feedback == "" || len(r.Feedback) > 1500 || !utf8.ValidString(r.Feedback) || strings.IndexFunc(r.Feedback, invalidCommandRune) >= 0 {
			return ErrInvalidRevision
		}
	}
	return c.answer(ctx, id, r.Index, r.Revision, func(p *review) error {
		switch {
		case r.Finish && !p.canFinish:
			return ErrCannotFinish
		case !r.Finish && !p.canRevise:
			return ErrCannotRevise
		case !r.Finish && p.revision >= 4:
			return ErrRevisionLimit
		}
		p.change = &r
		return nil
	})
}

// Revising a pending batch consumes inference time, but no workflow version,
// activity or step. Only the original model proposal and explicit comment are
// shared on the next call. Manual command edits are applied after approval.
func (c *Coordinator) nextStep(ctx context.Context, r *Run, s State, t Task, agent Agent, save func() error) (Step, bool, error) {
	revision := 0
	if r.Request.ReviewSteps && len(s.Containers) > 0 {
		revision = 1
	}
	deadline, _ := ctx.Deadline()
	var previous Step
	var previousDone bool
	for {
		if err := ctx.Err(); err != nil {
			return Step{}, false, err
		}
		capacity, err := t.Inventory(ctx)
		if err != nil {
			return Step{}, false, err
		}
		s.Capacity = capacity
		s.SecondsLeft = int(time.Until(deadline).Seconds())
		s.Operators = s.Operators || (t.CompileFlow != nil && mentionsOperator(s.Feedback))
		step, done, err := s.choose(agent, r, t.CompileFlow)
		if revision > 1 && errors.Is(err, errInvalidDecision) && ctx.Err() == nil {
			step, done, err = previous, previousDone, nil
			step.Capacity, step.SecondsLeft = s.Capacity, s.SecondsLeft
			step.RevisionError = "The model did not return a valid revision. The previous commands are still pending. Review them before approving."
		}
		if err != nil || len(step.Activities) == 0 {
			return step, done, err
		}
		step.Revision, step.Feedback = revision, s.Feedback
		change, err := c.stage(ctx, r, step, save)
		if err != nil || change == nil {
			return step, done, err
		}
		if change.Finish {
			return Step{Reason: fmt.Sprintf("Finished by the reviewer after step %d. The pending proposal was discarded.", len(r.Steps))}, true, nil
		}
		revision++
		previous, previousDone = step, done
		s.Feedback = change.Feedback
		s.PreviousFlow = nil
		if step.Flow != nil {
			s.PreviousFlow = step.Flow.Definition
		}
		s.PreviousProposal = make([]Action, 0, len(step.Activities))
		for _, a := range step.Activities {
			s.PreviousProposal = append(s.PreviousProposal, Action{Name: a.Name, Image: a.Image, Command: a.Command, DependsOn: a.DependsOn, Tool: a.Tool})
		}
	}
}
