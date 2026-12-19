package planning

import (
	"context"
	"fmt"
	"slices"

	"github.com/UFFeScience/akoflow/internal/domain"
)

// HarnessRuntimeMode is an opt-in constraint on a planning session. Normal
// sessions stay mode-independent and can be used to compare placements.
const HarnessRuntimeMode = "harnessRuntimeMode"
const HarnessIsolated = "harnessIsolated"

// Both initial estimates and the queued scheduler read the same constraint.
// Environment versions are scoped separately so a binding on another version
// can never make a resource eligible.
func (s *Coordinator) sessionResources(ctx context.Context, session domain.PlanningSession, scope domain.ExecutionScope, definitions []domain.EnvironmentDefinition) ([]domain.Resource, error) {
	resources, err := s.Resources.List(ctx)
	raw, configured := session.Configuration[HarnessRuntimeMode]
	if err != nil || !configured {
		return resources, err
	}
	mode, _ := raw.(string)
	if mode != string(domain.RuntimeModeExecution) && mode != string(domain.RuntimeModeSimulation) {
		return nil, fmt.Errorf("invalid harness runtime mode")
	}
	if definitions == nil {
		definitions, err = s.Environments.List(ctx)
		if err != nil {
			return nil, err
		}
	}
	type binding struct{ versionID, resourceID string }
	allowed := map[binding]bool{}
	isolated, _ := session.Configuration[HarnessIsolated].(bool)
	for _, env := range definitions {
		if !slices.Contains(scope.EnvironmentVersionIDs, env.Version.ID) {
			continue
		}
		compatible := map[string]bool{}
		for _, runtime := range env.Runtimes {
			if isolated && !runtime.Driver.SupportsIsolatedActivities() {
				continue
			}
			if string(runtime.Mode) == mode && runtime.ID != "" {
				compatible[runtime.ID] = true
			}
		}
		for _, b := range env.RuntimeBindings {
			if b.Enabled && compatible[b.RuntimeID] {
				allowed[binding{env.Version.ID, b.ResourceID}] = true
			}
		}
	}
	var eligible []domain.Resource
	for _, resource := range resources {
		if resource.Schedulable && allowed[binding{resource.EnvironmentVersionID, resource.ID}] {
			eligible = append(eligible, resource)
		}
	}
	if len(eligible) == 0 {
		return nil, fmt.Errorf("no schedulable resources with an enabled %s runtime in this scope", mode)
	}
	return eligible, nil
}
