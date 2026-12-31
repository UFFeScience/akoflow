package workflow_engine_api_handler

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	applicationplanning "github.com/UFFeScience/akoflow/internal/application/planning"
	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/planning/algorithms"
	"github.com/google/uuid"
)

func (h *Handler) harnessEnvironment(ctx context.Context, id string, target harnessEnvironmentPin) (ports.ExecutionRequest, error) {
	var result ports.ExecutionRequest
	if id == "" || h.environments == nil || h.scopes == nil || h.topologies == nil {
		return result, fmt.Errorf("a configured environment is required")
	}
	env, err := h.environments.Find(ctx, id)
	if err != nil {
		return result, err
	}
	if env == nil || env.Version.ID == "" {
		return result, fmt.Errorf("the selected environment is unavailable")
	}
	if err = target.check(env.Version); err != nil {
		return result, err
	}
	scope, topology, err := h.harnessScope(ctx, *env)
	if err != nil {
		return result, err
	}
	result.ExecutionScope, result.NetworkTopology = *scope, *topology
	result.Resources, result.Runtimes = env.Resources, env.Runtimes
	result.RuntimeBindings, result.ActivityProfiles = env.RuntimeBindings, env.Profiles
	return result, nil
}

// Reuse the single-environment scope created during onboarding. Environments
// registered by the API may have no scope yet. A competing registration is
// safe only when it selected the exact same environment version and topology.
func (h *Handler) harnessScope(ctx context.Context, env domain.EnvironmentDefinition) (*domain.ExecutionScope, *domain.NetworkTopology, error) {
	id := env.Version.ID + "-scope"
	scope, err := h.scopes.FindScope(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if scope == nil {
		scope = &domain.ExecutionScope{
			ID: id, Name: env.Environment.Name + " scope", NetworkTopologyID: id + "-network",
			EnvironmentVersionIDs: []string{env.Version.ID}, Metadata: map[string]any{"createdWithEnvironment": true},
		}
		if createErr := h.scopes.CreateScope(ctx, *scope); createErr != nil {
			scope, err = h.scopes.FindScope(ctx, id)
			if err != nil || scope == nil {
				return nil, nil, createErr
			}
		}
	}
	if len(scope.EnvironmentVersionIDs) != 1 || scope.EnvironmentVersionIDs[0] != env.Version.ID {
		return nil, nil, fmt.Errorf("the default execution scope does not belong to the selected environment version")
	}
	topologyID := scope.NetworkTopologyID
	if topologyID == "" {
		topologyID = id + "-network"
	}
	topology, err := h.topologies.Find(ctx, topologyID)
	if err != nil {
		return nil, nil, err
	}
	if topology == nil {
		topology = &domain.NetworkTopology{
			ID: topologyID, ExecutionScopeID: id, Version: 1, Name: env.Environment.Name + " network",
			Metadata: map[string]any{"createdWithEnvironment": true},
		}
		if createErr := h.topologies.Create(ctx, *topology); createErr != nil {
			topology, err = h.topologies.Find(ctx, topologyID)
			if err != nil || topology == nil {
				return nil, nil, createErr
			}
		}
	}
	if topology.ExecutionScopeID != id {
		return nil, nil, fmt.Errorf("the network topology belongs to a different execution scope")
	}
	return scope, topology, nil
}

func (h *Handler) planHarnessBatch(ctx context.Context, request ports.ExecutionRequest) (*domain.SchedulePlan, error) {
	runtimeMode := domain.RuntimeModeExecution
	if request.Run.Mode == domain.ExecutionModeSimulation {
		runtimeMode = domain.RuntimeModeSimulation
	}
	settings := map[string]any{applicationplanning.HarnessRuntimeMode: string(runtimeMode)}
	if runtimeMode == domain.RuntimeModeExecution && slices.ContainsFunc(request.Workflow.Activities, domain.Activity.Isolated) {
		settings[applicationplanning.HarnessIsolated] = true
	}
	session, err := h.planning.Create(ctx, domain.PlanningSession{
		ID: "planning-" + uuid.NewString(), WorkflowVersionID: request.Workflow.ID,
		ExecutionScopeID: request.ExecutionScope.ID, NetworkTopologyID: request.NetworkTopology.ID,
		Algorithms:    []domain.AlgorithmSelection{{ID: "heft"}},
		Configuration: settings,
	})
	if err != nil {
		return nil, err
	}
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, err := h.planningStore.FindSession(ctx, session.ID)
		if ctx.Err() != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = h.planning.Cancel(cleanup, session.ID)
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		if state == nil {
			return nil, fmt.Errorf("planning session is unavailable")
		}
		switch state.Status {
		case domain.PlanningStatusCompleted:
			return h.selectHarnessPlan(ctx, session.ID)
		case domain.PlanningStatusCancelled, domain.PlanningStatusFailed:
			return nil, fmt.Errorf("native planning %s, check planning session %s", state.Status, session.ID)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (h *Handler) selectHarnessPlan(ctx context.Context, sessionID string) (*domain.SchedulePlan, error) {
	candidates, err := h.planningStore.ListCandidateSummaries(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for _, candidate := range candidates {
		if candidate.Feasible {
			return h.planning.Select(ctx, sessionID, candidate.ID)
		}
	}
	return nil, fmt.Errorf("no feasible native plan for this batch")
}

// HEFT prices each assignment separately. Keep its placements and relative
// timing, but exclude completed work and rebuild lifecycle costs once for
// the resources still needed. The published cumulative plan stays unchanged.
func projectHarnessEstimates(plan *domain.SchedulePlan, resources []domain.Resource) {
	plan.Metadata = maps.Clone(plan.Metadata)
	maps.DeleteFunc(plan.Metadata, func(key string, _ any) bool { return strings.HasPrefix(key, "cloudCost.") })
	plan.Predicted = domain.PredictedMetrics{}
	offset := math.MaxFloat64
	for _, assignment := range plan.Assignments {
		offset = min(offset, max(0, assignment.PredictedReadyAt-assignment.PredictedTransferSeconds))
	}
	for i := range plan.Assignments {
		assignment := &plan.Assignments[i]
		assignment.PredictedReadyAt -= offset
		assignment.PredictedStartAt -= offset
		assignment.PredictedFinishAt -= offset
		plan.Predicted.Cost += assignment.PredictedCost
		plan.Predicted.MakespanSeconds = max(plan.Predicted.MakespanSeconds, assignment.PredictedFinishAt)
	}
	algorithms.EnrichCloudLifecycle(plan, resources)
}
