package main

import (
	"context"
	"os"
	"testing"
	"time"

	api "github.com/UFFeScience/akoflow/internal/api/handlers/workflow_engine_api_handler"
	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestHarnessMixedRuntimePlanning(t *testing.T) {
	for _, mode := range []string{"simulate", "execute"} {
		t.Run(mode, func(t *testing.T) {
			image := os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE")
			if image == "" && mode == "execute" {
				t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE to a local OCI image providing sh")
			}
			if image == "" {
				image = "busybox:1.36"
			}
			test := newHarnessTestAPI(t, t.TempDir(), "simulate")
			test.call(t, "POST", "environments/", mixedHarnessEnvironment(mode), 201, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			batch := api.HarnessBatch{
				EnvironmentID: "mixed", Mode: mode, Step: 1,
				Workflow: requests.Workflow{Name: "trial", Spec: requests.WorkflowSpec{
					Namespace: "test", Image: image,
					Activities: []requests.WorkflowActivity{{Name: "compute", Run: "echo AKOFLOW_METRIC count=1", CPULimit: "1", MemoryLimit: "64Mi",
						Simulation: &domain.ActivitySimulation{DurationSeconds: 4}}},
				}},
			}
			result, err := test.app.api.ExecuteHarnessBatch(ctx, batch, nil)
			require.NoError(t, err)
			require.Len(t, result.Tasks, 1)
			require.Equal(t, "dual", result.Tasks[0].AllocatedResourceID)
			require.Equal(t, 1.0, result.Estimate.Cost)
			require.Equal(t, 2.0, result.Estimate.MakespanSeconds)
			if mode == "execute" {
				require.Equal(t, "z-local", result.Tasks[0].RuntimeID)
				require.Contains(t, result.Observation, "activity[1].count=1")
			}
			var plan domain.SchedulePlan
			test.call(t, "GET", "schedule-plans/"+result.PlanID+"/", nil, 200, &plan)
			require.Len(t, plan.Assignments, 1)
			require.Equal(t, "dual", plan.Assignments[0].ResourceID)
			assertUnconstrainedHarnessPlan(t, test, plan)

			limit := 0.5
			batch.CostLeft = &limit
			batch.Workflow.Name = "too expensive"
			rejected, err := test.app.api.ExecuteHarnessBatch(ctx, batch, nil)
			require.ErrorContains(t, err, "cost units")
			require.Empty(t, rejected.RunID)
			require.Equal(t, 1.0, rejected.Estimate.Cost)
		})
	}
}

// The first binding on the shared resource is deliberately incompatible.
// The fastest resource supports only the other mode. Two other fast
// resources lack the required CPU or RAM for this activity.
func mixedHarnessEnvironment(mode string) domain.EnvironmentDefinition {
	local, sim := "z-local", "a-sim"
	if mode == "simulate" {
		local, sim = "a-local", "z-sim"
	}
	supported, wrong := local, sim
	if mode == "simulate" {
		supported, wrong = sim, local
	}
	item := func(id string, speed float64, memory int64) domain.Resource {
		return domain.Resource{ID: id, Name: id, ProviderID: id, Type: domain.ResourceLocalMachine, ExecutionTarget: domain.ExecutionTargetDirect,
			CPUCapacity: 2, CPUCores: 2, MemoryBytes: memory, ComputeSpeedup: speed, PricePerSecond: 0.5, Schedulable: true}
	}
	limited := item("limited", 30, 1<<30)
	limited.CPUCapacity = 0.5
	return domain.EnvironmentDefinition{
		Environment: domain.Environment{ID: "mixed", Name: "Mixed"},
		Version:     domain.EnvironmentVersion{ID: "mixed-v1", Version: 1, Status: domain.EnvironmentVersionPublished, NetworkModel: "local", InterferenceModel: "none", CostModel: "custom", ConfigurationHash: "mixed"},
		Runtimes: []domain.EnvironmentRuntime{
			{ID: local, Name: "Docker", Driver: domain.RuntimeDriverLocal, Mode: domain.RuntimeModeExecution},
			{ID: sim, Name: "Simulated", Driver: domain.RuntimeDriverSimGrid, Mode: domain.RuntimeModeSimulation},
		},
		Resources: []domain.Resource{item("opposite", 100, 1<<30), limited, item("small", 20, 16<<20), item("dual", 2, 1<<30), item("slow", 1, 1<<30)},
		RuntimeBindings: []domain.ResourceRuntimeBinding{
			{ResourceID: "opposite", RuntimeID: wrong, Enabled: true}, {ResourceID: "opposite", RuntimeID: supported, Enabled: false},
			{ResourceID: "small", RuntimeID: supported, Enabled: true}, {ResourceID: "small", RuntimeID: wrong, Enabled: true},
			{ResourceID: "limited", RuntimeID: supported, Enabled: true},
			{ResourceID: "dual", RuntimeID: supported, Enabled: true}, {ResourceID: "dual", RuntimeID: wrong, Enabled: true},
			{ResourceID: "slow", RuntimeID: supported, Enabled: true},
		},
	}
}

func assertUnconstrainedHarnessPlan(t *testing.T, test harnessTestAPI, selected domain.SchedulePlan) {
	t.Helper()
	session := domain.PlanningSession{ID: "ordinary", WorkflowVersionID: selected.WorkflowVersionID, ExecutionScopeID: selected.ExecutionScopeID,
		NetworkTopologyID: selected.NetworkTopologyID, Algorithms: []domain.AlgorithmSelection{{ID: "heft"}}}
	test.call(t, "POST", "planning-sessions/", session, 202, nil)
	const path = "planning-sessions/ordinary/"
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		var state struct{ Session domain.PlanningSession }
		test.call(t, "GET", path, nil, 200, &state)
		if state.Session.Status == domain.PlanningStatusCompleted {
			break
		}
		require.NotEqual(t, domain.PlanningStatusFailed, state.Session.Status, state.Session.FailureReason)
		require.True(t, time.Now().Before(deadline), "ordinary planning timed out")
	}
	var candidates []domain.PlanCandidate
	test.call(t, "GET", path+"candidates/", nil, 200, &candidates)
	require.Len(t, candidates, 1)
	var ordinary domain.SchedulePlan
	test.call(t, "POST", path+"candidates/"+candidates[0].ID+"/select/", nil, 201, &ordinary)
	require.Len(t, ordinary.Assignments, 1)
	require.Equal(t, "opposite", ordinary.Assignments[0].ResourceID)
}
