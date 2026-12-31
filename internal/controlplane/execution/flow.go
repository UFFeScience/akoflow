package execution

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
)

func recordDecision(task *domain.TaskExecution, handle domain.ActivityHandle) {
	for _, line := range strings.Split(handle.Log, "\n") {
		value, found := strings.CutPrefix(strings.TrimSpace(line), "AKOFLOW_DECISION=")
		code, err := strconv.ParseUint(value, 10, 8)
		if found && err == nil && strconv.Itoa(int(code)) == value {
			if task.Metadata == nil {
				task.Metadata = map[string]any{}
			}
			task.Metadata["flowResult"] = value
		}
	}
}

func flowSkipReason(activity domain.Activity, completed map[string]domain.TaskExecution, ids map[string]string) (string, error) {
	guards, _ := activity.Metadata["flowGuards"].(string)
	for _, guard := range strings.Fields(guards) {
		name, expected, _ := strings.Cut(guard, "=")
		task, ok := completed[ids[name]]
		if !ok {
			return "", fmt.Errorf("unresolved flow decision %q", name)
		}
		if task.Status == domain.TaskSkipped {
			return name + " was skipped", nil
		}
		actual, ok := task.Metadata["flowResult"].(string)
		if !ok {
			return "", fmt.Errorf("missing Bash decision result for %q", name)
		}
		excluded, invert := strings.CutPrefix(expected, "!")
		if slices.Contains(strings.Split(excluded, ","), actual) == invert {
			return name + " returned " + actual, nil
		}
	}
	return "", nil
}

func (s *Supervisor) skipFlowTask(ctx context.Context, request *ports.ExecutionRequest, assignment domain.PlanAssignment, attempt int, reason string) (domain.TaskExecution, error) {
	id := assignment.ActivityID
	now := unixNow()
	task := domain.TaskExecution{
		ID: taskExecutionID(request.Run.ID, id, attempt), ExecutionRunID: request.Run.ID,
		PlanAssignmentID: assignment.ID, ActivityID: id, Attempt: attempt,
		PlannedResourceID: assignment.ResourceID, Status: domain.TaskSkipped,
		ReadyAt: now, QueuedAt: now, StartedAt: now, FinishedAt: now,
		Metadata: map[string]any{"skipReason": reason},
	}
	if err := s.bypassFlowWorkspace(ctx, request, id); err != nil {
		return task, err
	}
	return task, s.executions.SaveTask(ctx, task)
}

func (s *Supervisor) bypassFlowWorkspace(ctx context.Context, request *ports.ExecutionRequest, id string) error {
	workflow := &request.Workflow
	parents := workspaceProducers(*workflow, id)
	consumers := workspaceConsumers(*workflow, id)
	var edges []domain.ActivityDependency
	for _, edge := range workflow.Dependencies {
		if edge.ActivityID != id && edge.DependsOnActivityID != id {
			edges = append(edges, edge)
		}
	}
	store := s.workspaceStore()
	for _, parent := range parents {
		for _, child := range consumers {
			edges = append(edges, domain.ActivityDependency{ActivityID: child, DependsOnActivityID: parent, Type: "control"})
			if store == nil {
				continue
			}
			lease := domain.WorkspaceLease{
				ID:          fmt.Sprintf("workspace-lease-%s-%s-%s", request.Run.ID, parent, child),
				WorkspaceID: "workspace-" + request.Run.ID + "-" + parent, RunID: request.Run.ID,
				ProducerActivityID: parent, ConsumerActivityID: child,
			}
			if err := store.SaveWorkspaceLease(ctx, lease); err != nil {
				return err
			}
		}
		if len(consumers) == 0 && store != nil {
			workspace, err := store.FindWorkspace(ctx, "workspace-"+request.Run.ID+"-"+parent)
			if err != nil {
				return err
			}
			if workspace != nil {
				workspace.IsFinal = true
				workspace.Retention = domain.WorkspaceFinal
				if err := store.SaveWorkspace(ctx, *workspace); err != nil {
					return err
				}
			}
		}
	}
	workflow.Dependencies = edges
	if store == nil {
		return nil
	}
	workspace, err := store.FindWorkspace(ctx, "workspace-"+request.Run.ID+"-"+id)
	if err != nil {
		return err
	}
	if workspace != nil {
		workspace.State = domain.WorkspaceReleased
		workspace.ReleaseReason = "flow condition skipped this activity"
		if err := store.SaveWorkspace(ctx, *workspace); err != nil {
			return err
		}
	}
	return s.releaseProducerWorkspaceLeases(ctx, request.Run.ID, id)
}

func flowPredecessors(request ports.ExecutionRequest, activities map[string]domain.Activity) (map[string][]string, map[string]string) {
	predecessors := make(map[string][]string)
	flowIDs := map[string]string{}
	for activityID := range activities {
		flowIDs[activities[activityID].Name] = activityID
		predecessors[activityID] = activityPredecessors(request.Workflow, activityID, true)
	}
	return predecessors, flowIDs
}
func (s *Supervisor) readyFlowActivities(ctx context.Context, request *ports.ExecutionRequest,
	activities map[string]domain.Activity, predecessors map[string][]string, completed map[string]domain.TaskExecution,
	running map[string]domain.ActivityHandle, tasks map[string]domain.TaskExecution, flowIDs map[string]string,
	assignments map[string]domain.PlanAssignment, attempts map[string]int) ([]string, bool, error) {
	for {
		ready := readyActivities(activities, predecessors, completed, running, tasks)
		skipped := false
		for _, id := range ready {
			reason, err := flowSkipReason(activities[id], completed, flowIDs)
			if err != nil {
				return nil, false, err
			}
			if reason == "" {
				continue
			}
			task, err := s.skipFlowTask(ctx, request, assignments[id], attempts[id]+1, reason)
			if err != nil {
				return nil, false, err
			}
			tasks[id], completed[id] = task, task
			skipped = true
		}
		if len(completed) == len(activities) {
			return nil, false, nil
		}
		if skipped {
			continue
		}
		store, _ := s.executions.(gateStore)
		return gateReady(ctx, store, request.Run.ID, ready, activities, time.Now())
	}
}
