package execution

import (
	"fmt"
	"regexp"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
)

var isolatedWorkspaceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func validIsolatedWorkspace(runID, activityID string) bool {
	return isolatedWorkspaceID.MatchString(runID) && isolatedWorkspaceID.MatchString(activityID)
}

func validateIsolatedAssignments(r ports.ExecutionRequest) error {
	if r.Run.Mode == domain.ExecutionModeSimulation {
		return nil
	}
	for _, activity := range r.Workflow.Activities {
		if !activity.Isolated() {
			continue
		}
		// Validate before materialization can construct or populate a path.
		if !validIsolatedWorkspace(r.Run.ID, activity.ID) {
			return fmt.Errorf("invalid isolated workspace identity")
		}
		ref := activity.Command.Executable
		if ref == nil || ref.Source.Type != domain.ExecutableSourceOCI || ref.Source.Reference == "" {
			return fmt.Errorf("isolated activity %q needs an OCI image", activity.Name)
		}
		if !runtimeDriver(r, activity.ID).SupportsIsolatedActivities() {
			return fmt.Errorf("activity %q needs a Docker runtime with isolated workspaces and networking", activity.Name)
		}
	}
	return nil
}
