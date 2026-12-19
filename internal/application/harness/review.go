package harness

import (
	"context"
	"errors"
	"slices"
	"time"
)

var ErrNoProposal = errors.New("this proposal is no longer pending. Refresh the harness before approving a step")
var ErrInvalidEdits = errors.New("edit only generated commands in the current proposal, once per activity, using 1–4096 bytes of plain text")

type CommandEdit struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

type Approval struct {
	// The exact pending proposal.index returned by get_harness for this run.
	Index int `json:"index"`
	// Optional replacements for generated commands. The name must match a pending editable activity.
	Edits []CommandEdit `json:"edits,omitempty"`
}

type review struct {
	work     context.Context
	index    int
	editable []Activity
	accepted []Activity
	approved chan struct{}
	recorded chan error
}

// Approve consumes the (run, index) pair once. The worker is the only writer of
// the run. Wait for its checkpoint so the response cannot show the old proposal.
func (c *Coordinator) Approve(ctx context.Context, id string, index int, edits ...CommandEdit) error {
	c.mu.Lock()
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	p := c.pending[id]
	if p == nil || p.index != index || p.work.Err() != nil || c.closed {
		c.mu.Unlock()
		return ErrNoProposal
	}
	if len(edits) > 0 {
		updated, err := applyEdits(p.editable, edits)
		if err != nil {
			c.mu.Unlock()
			return err
		}
		p.accepted = updated
	}
	delete(c.pending, id)
	close(p.approved)
	c.mu.Unlock()
	select {
	case err := <-p.recorded:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func applyEdits(original []Activity, edits []CommandEdit) ([]Activity, error) {
	if len(edits) > len(original) {
		return nil, ErrInvalidEdits
	}
	updated := slices.Clone(original)
	changed := map[string]bool{}
	for _, edit := range edits {
		if changed[edit.Name] || !validCommand(edit.Command) {
			return nil, ErrInvalidEdits
		}
		pos := slices.IndexFunc(original, func(a Activity) bool { return a.Name == edit.Name })
		if pos < 0 {
			return nil, ErrInvalidEdits
		}
		changed[edit.Name] = true
		if updated[pos].Command != edit.Command {
			updated[pos].ProposedCommand = original[pos].Command
			updated[pos].Command = edit.Command
		}
	}
	return updated, nil
}

func (c *Coordinator) stage(ctx context.Context, run *Run, step Step, save func() error) (err error) {
	if run.Request.ReviewSteps {
		p := &review{work: ctx, index: step.Index, approved: make(chan struct{}), recorded: make(chan error, 1)}
		if err = c.waitForReview(p, run, step, save); err != nil {
			return err
		}
		defer func() { p.recorded <- err }()
		if p.accepted != nil {
			step.Activities = p.accepted
		}
		now := time.Now().UTC()
		step.ApprovedAt = &now
	}
	run.Steps = append(run.Steps, step)
	return save()
}

func (c *Coordinator) waitForReview(p *review, run *Run, proposal Step, save func() error) error {
	proposal.Status = "pending"
	if len(run.Request.Containers) > 0 {
		proposal.Editable = true
		p.editable = proposal.Activities
	}
	run.Proposal = &proposal
	defer func() { run.Proposal = nil }()

	// Make a visible proposal immediately approvable, but never accept an
	// approval for a checkpoint that failed to persist.
	c.mu.Lock()
	err := p.work.Err()
	if err == nil {
		err = save()
	}
	if err != nil {
		c.mu.Unlock()
		return err
	}
	c.pending[run.ID] = p
	c.mu.Unlock()

	select {
	case <-p.approved:
	case <-p.work.Done():
	}
	if err = p.work.Err(); err != nil {
		c.mu.Lock()
		delete(c.pending, run.ID)
		c.mu.Unlock()
		p.recorded <- ErrNoProposal
		return err
	}
	return nil
}
