package harness

import (
	"context"
	"errors"
	"time"
)

var ErrNoProposal = errors.New("this proposal is no longer pending. Refresh the harness before approving a step")

type Approval struct {
	// The exact pending proposal.index returned by get_harness for this run.
	Index int `json:"index"`
}

type review struct {
	work     context.Context
	index    int
	approved chan struct{}
	recorded chan error
}

// Approve consumes the (run, index) pair once. The worker is the only writer of
// the run. Wait for its checkpoint so the response cannot show the old proposal.
func (c *Coordinator) Approve(ctx context.Context, id string, index int) error {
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

func (c *Coordinator) stage(ctx context.Context, run *Run, step Step, save func() error) (err error) {
	if run.Request.ReviewSteps {
		p := &review{work: ctx, index: step.Index, approved: make(chan struct{}), recorded: make(chan error, 1)}
		if err = c.waitForReview(p, run, step, save); err != nil {
			return err
		}
		defer func() { p.recorded <- err }()
		now := time.Now().UTC()
		step.ApprovedAt = &now
	}
	run.Steps = append(run.Steps, step)
	return save()
}

func (c *Coordinator) waitForReview(p *review, run *Run, proposal Step, save func() error) error {
	proposal.Status = "pending"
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
