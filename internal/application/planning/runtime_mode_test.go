package planning

import (
	"context"
	"errors"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

type modeInventory struct {
	ports.ResourceInventory
	items []domain.Resource
	err   error
}

func (s modeInventory) List(context.Context) ([]domain.Resource, error) { return s.items, s.err }

type modeCatalog struct {
	ports.EnvironmentCatalog
	items []domain.EnvironmentDefinition
	err   error
}

func (s modeCatalog) List(context.Context) ([]domain.EnvironmentDefinition, error) {
	return s.items, s.err
}

func TestSessionResourcesRestrictOnlyModeBoundSessions(t *testing.T) {
	ctx := t.Context()
	scope := domain.ExecutionScope{EnvironmentVersionIDs: []string{"a"}}
	var all []domain.Resource
	for _, id := range []string{"real", "sim", "dual", "disabled", "unavailable", "other"} {
		all = append(all, domain.Resource{ID: id, EnvironmentVersionID: "a", Schedulable: id != "unavailable"})
	}
	all = append(all, domain.Resource{ID: "real", EnvironmentVersionID: "b", Schedulable: true})
	coordinator := Coordinator{Resources: modeInventory{items: all}}
	resources, err := coordinator.sessionResources(ctx, domain.PlanningSession{}, scope, nil)
	require.NoError(t, err)
	require.Equal(t, all, resources, "unconstrained planning has no additional environment lookup or filter")

	definitions := []domain.EnvironmentDefinition{
		{Version: domain.EnvironmentVersion{ID: "a"}, Runtimes: []domain.EnvironmentRuntime{
			{ID: "real", Mode: domain.RuntimeModeExecution}, {ID: "sim", Mode: domain.RuntimeModeSimulation},
		}, RuntimeBindings: []domain.ResourceRuntimeBinding{
			{ResourceID: "real", RuntimeID: "real", Enabled: true}, {ResourceID: "sim", RuntimeID: "sim", Enabled: true},
			{ResourceID: "dual", RuntimeID: "sim", Enabled: true}, {ResourceID: "dual", RuntimeID: "real", Enabled: true},
			{ResourceID: "disabled", RuntimeID: "real", Enabled: false}, {ResourceID: "disabled", RuntimeID: "retired", Enabled: true},
			{ResourceID: "unavailable", RuntimeID: "real", Enabled: true},
		}},
		{Version: domain.EnvironmentVersion{ID: "b"}, Runtimes: []domain.EnvironmentRuntime{{ID: "other", Mode: domain.RuntimeModeExecution}}, RuntimeBindings: []domain.ResourceRuntimeBinding{
			{ResourceID: "real", RuntimeID: "other", Enabled: true}, {ResourceID: "other", RuntimeID: "other", Enabled: true},
		}},
	}
	config := map[string]any{HarnessRuntimeMode: "execution"}
	session := domain.PlanningSession{Configuration: config}
	coordinator.Environments = modeCatalog{items: definitions}
	resources, err = coordinator.sessionResources(ctx, session, scope, nil)
	require.NoError(t, err)
	require.Equal(t, []domain.Resource{all[0], all[2]}, resources)
	config[HarnessIsolated] = true
	definitions[0].Runtimes[0].Driver = domain.RuntimeDriverSlurm
	_, err = coordinator.sessionResources(ctx, session, scope, definitions)
	require.ErrorContains(t, err, "no schedulable resources")
	definitions[0].Runtimes[0].Driver = domain.RuntimeDriverLocal
	resources, err = coordinator.sessionResources(ctx, session, scope, definitions)
	require.NoError(t, err)
	require.Equal(t, []domain.Resource{all[0], all[2]}, resources)
	delete(config, HarnessIsolated)
	config[HarnessRuntimeMode] = "simulation"
	coordinator.Environments = nil
	resources, err = coordinator.sessionResources(ctx, session, scope, definitions)
	require.NoError(t, err)
	require.Equal(t, []domain.Resource{all[1], all[2]}, resources)
	_, err = coordinator.sessionResources(ctx, session, domain.ExecutionScope{EnvironmentVersionIDs: []string{"b"}}, definitions)
	require.ErrorContains(t, err, "no schedulable resources")
	config[HarnessRuntimeMode] = true
	_, err = coordinator.sessionResources(ctx, session, scope, definitions)
	require.ErrorContains(t, err, "invalid harness runtime mode")
	config[HarnessRuntimeMode] = "execution"
	failure := errors.New("catalog offline")
	coordinator.Environments = modeCatalog{err: failure}
	_, err = coordinator.sessionResources(ctx, session, scope, nil)
	require.ErrorIs(t, err, failure)
	coordinator.Resources = modeInventory{err: failure}
	_, err = coordinator.sessionResources(ctx, session, scope, nil)
	require.ErrorIs(t, err, failure)
}
