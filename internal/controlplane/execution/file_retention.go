package execution

import (
	"context"
	"fmt"
	"strings"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	domainexecution "github.com/UFFeScience/akoflow/internal/domain/execution"
)

func workspaceFileRetention(request ports.ExecutionRequest, activity domain.Activity) *domainexecution.FileRetention {
	if policy, ok := request.ActivityFileRetention[activity.ID]; ok {
		return &policy
	}
	if request.FileRetention != nil {
		return request.FileRetention
	}
	for _, key := range []string{"fileRetention", "workflowFileRetention"} {
		if policy, err := domainexecution.ParseFileRetention(activity.Metadata[key]); err == nil {
			return policy
		}
	}
	return nil
}

func (s *Supervisor) pruneCustomWorkspace(ctx context.Context, store ports.WorkspaceStore, workspace *domain.ActivityWorkspace) error {
	const reason = "custom file retention applied"
	if workspace.ReleaseReason == reason || s.config.Workspaces == nil {
		return nil
	}
	policy := workspace.Manifest.FileRetention
	if policy.Validate() != nil {
		return nil
	}
	candidate := *workspace
	candidate.Manifest.Inputs = nil
	for _, entry := range workspace.Manifest.Final {
		if strings.HasPrefix(entry.Digest, "sha256:") && policy.Removes(entry.Path) {
			candidate.Manifest.Inputs = append(candidate.Manifest.Inputs, entry)
		}
	}
	return s.pruneWorkspaceEntries(ctx, store, workspace, candidate, reason)
}

func validateFileRetention(request ports.ExecutionRequest) error {
	if request.FileRetention != nil {
		if err := request.FileRetention.Validate(); err != nil {
			return err
		}
	}
	activities := indexActivities(request.Workflow.Activities)
	for _, activity := range request.Workflow.Activities {
		if err := domainexecution.ValidateFileRetentionMetadata(activity.Metadata); err != nil {
			return fmt.Errorf("file retention for %s: %w", activity.Name, err)
		}
	}
	for id, policy := range request.ActivityFileRetention {
		if _, ok := activities[id]; !ok {
			return fmt.Errorf("file retention references unknown activity %q", id)
		}
		if err := policy.Validate(); err != nil {
			return fmt.Errorf("file retention for %s: %w", id, err)
		}
	}
	return nil
}
