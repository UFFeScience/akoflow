package harness

import (
	"context"
	"errors"
	"slices"
	"time"
)

var ErrNoProposal = errors.New("this proposal is no longer pending. Refresh the harness before approving a step")
var ErrInvalidEdits = errors.New("edit only generated commands in the current proposal, once per activity, using valid POSIX sh syntax within 1–4096 bytes")

type CommandEdit struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

type Approval struct {
	// The exact pending proposal.index returned by get_harness for this run.
	Index int `json:"index"`
	// Supply the pending revision from get_harness. Required after the first revision.
	Revision int `json:"revision,omitempty"`
	// Optional replacements for generated commands. The name must match a pending editable activity.
	Edits []CommandEdit `json:"edits,omitempty"`
}

type review struct {
	work      context.Context
	index     int
	revision  int
	canRevise bool
	isolated  bool
	canFinish bool
	change    *RevisionRequest
	editable  []Activity
	accepted  []Activity
	answered  chan struct{}
	recorded  chan error
}

func (c *Coordinator) Approve(ctx context.Context, id string, index int, edits ...CommandEdit) error {
	return c.ApproveStep(ctx, id, Approval{Index: index, Edits: edits})
}

func (c *Coordinator) ApproveStep(ctx context.Context, id string, approval Approval) error {
	if approval.Revision == 0 {
		approval.Revision = 1
	}
	return c.answer(ctx, id, approval.Index, approval.Revision, func(p *review) error {
		if len(approval.Edits) == 0 {
			return nil
		}
		for _, edit := range approval.Edits {
			if p.isolated && len(edit.Command) <= 4096 && offlineDownload(edit.Command) {
				return errors.Join(ErrInvalidEdits, errExternalInput)
			}
		}
		updated, err := applyEdits(p.editable, approval.Edits)
		if err == nil {
			p.accepted = updated
		}
		return err
	})
}

// The worker is the sole writer. Consume this exact version of the proposal
// once, then wait for its removal to reach the journal before responding.
func (c *Coordinator) answer(ctx context.Context, id string, index, revision int, respond func(*review) error) error {
	c.mu.Lock()
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	p := c.pending[id]
	if p == nil || p.index != index || p.revision != revision || p.work.Err() != nil || c.closed {
		c.mu.Unlock()
		return ErrNoProposal
	}
	if err := respond(p); err != nil {
		c.mu.Unlock()
		return err
	}
	delete(c.pending, id)
	close(p.answered)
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

func (c *Coordinator) stage(ctx context.Context, run *Run, step Step, save func() error) (change *RevisionRequest, err error) {
	if run.Request.ReviewSteps {
		p := &review{work: ctx, index: step.Index, revision: max(1, step.Revision), answered: make(chan struct{}), recorded: make(chan error, 1)}
		p.isolated = run.IsolatedActivities
		if err = c.waitForReview(p, run, step, save); err != nil {
			return nil, err
		}
		defer func() { p.recorded <- err }()
		if p.change != nil {
			return p.change, save()
		}
		if p.accepted != nil {
			step.Activities = p.accepted
		}
		now := time.Now().UTC()
		step.ApprovedAt = &now
	}
	run.Steps = append(run.Steps, step)
	return nil, save()
}

func (c *Coordinator) waitForReview(p *review, run *Run, proposal Step, save func() error) error {
	proposal.Status = "pending"
	if len(run.Request.Containers) > 0 {
		proposal.Editable = true
		p.editable = proposal.Activities
		p.canRevise = run.Request.Provider != "builtin"
		p.canFinish = len(run.Steps) > 0 && run.Steps[len(run.Steps)-1].Status == "completed"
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
	case <-p.answered:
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
