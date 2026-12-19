package workflow_engine_api_handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestCatalogPreservesNativeContractsAndOnlySharesApprovedFields(t *testing.T) {
	wf := requests.Workflow{Name: "demo", Spec: requests.WorkflowSpec{
		Namespace: "science", Image: "alpine:3.20",
		Activities: []requests.WorkflowActivity{
			{Name: "prepare", Run: "echo PRIVATE-SCRIPT > file", ExpectedOutputs: []string{"file"}},
			{Name: "process", Image: "registry.example.org/worker:2", Command: domain.ActivityCommand{Entrypoint: "run", Environment: map[string]string{"PRIVATE": "env-value"}}},
		},
		DataDependencies: []requests.WorkflowDataDependency{{ProducerActivity: "prepare", ConsumerActivity: "process", LogicalName: "file", SizeBytes: 24}},
	}}
	def, err := wf.Domain()
	require.NoError(t, err)
	// Exercise the concrete JSON representation returned by SQLite.
	data, err := json.Marshal(def)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &def))
	h := &Handler{workflows: &workflowRepositoryStub{definition: &def}}
	catalog, err := h.harnessCatalog(t.Context(), "demo")
	require.NoError(t, err)
	require.Equal(t, "demo-v1", catalog.Version)
	require.Contains(t, catalog.Activities[0].Command, "PRIVATE-SCRIPT")
	req := harness.Request{WorkflowID: "demo", CatalogVersion: catalog.Version, Mode: "execute", MaxActivities: 4, MaxPerTemplate: 2, Activities: []string{"prepare", "process"}}
	templates, err := catalog.selectTemplates(req)
	require.NoError(t, err)
	require.Equal(t, []string{"prepare"}, templates[1].DependsOn)
	payload, err := json.Marshal(templates)
	require.NoError(t, err)
	require.NotContains(t, string(payload), "PRIVATE")
	state := harness.State{Catalog: templates, ActivitiesLeft: 4, MaxPerTemplate: 2}
	nodes, err := state.Expand(harness.Decision{Reason: "compare", Actions: []harness.Action{{Template: "prepare"}, {Template: "process", Repeat: 2}}})
	require.NoError(t, err)
	graph := catalog.workflow(&harness.Run{ID: "012345678912345", Request: req, Steps: []harness.Step{{Index: 1, Activities: nodes}}})
	require.Len(t, graph.Spec.DataDependencies, 2)
	require.Equal(t, "process-2", graph.Spec.DataDependencies[1].ConsumerActivity)
	native, err := graph.Domain()
	require.NoError(t, err)
	require.Equal(t, []string{"file"}, native.Version.Activities[0].Metadata["expectedOutputs"])
	for i := 1; i < 3; i++ {
		actual := native.Version.Activities[i]
		require.Equal(t, "registry.example.org/worker:2", actual.Command.Executable.Source.Reference)
		require.Equal(t, "env-value", actual.Command.Environment["PRIVATE"])
		require.Equal(t, i, actual.Metadata["harnessOccurrence"])
	}
	require.Equal(t, "2", native.Version.Activities[2].Command.Environment["AKOFLOW_HARNESS_OCCURRENCE"])
	require.NotContains(t, def.Version.Activities[1].Command.Environment, "AKOFLOW_HARNESS_OCCURRENCE")
}

func TestCatalogWithholdsPrivateImageLocations(t *testing.T) {
	wf := requests.Workflow{Name: "private", Spec: requests.WorkflowSpec{Namespace: "test", Image: "owner:secret@registry.example.org/worker:2", Activities: []requests.WorkflowActivity{{Name: "task", Run: "true"}}}}
	def, err := wf.Domain()
	require.NoError(t, err)
	h := &Handler{workflows: &workflowRepositoryStub{definition: &def}}
	catalog, err := h.harnessCatalog(t.Context(), "private")
	require.NoError(t, err)
	require.Equal(t, "oci", catalog.Activities[0].Image)
}

func TestCapacityUsesOnlyCompatibleEnabledResources(t *testing.T) {
	h, _ := harnessBatchFixture()
	env := h.environments.(harnessEnvironmentStub).env
	env.Resources = []domain.Resource{
		{ID: "one", CPUCores: 2, Schedulable: true}, {ID: "two", CPUCapacity: 2, Schedulable: true},
		{ID: "unbound", CPUCores: 64, Schedulable: true}, {ID: "disabled", CPUCores: 128, Schedulable: true},
		{ID: "simulation", CPUCapacity: 32, Schedulable: true},
	}
	env.Runtimes = append(env.Runtimes, domain.EnvironmentRuntime{ID: "sim", Mode: domain.RuntimeModeSimulation})
	env.RuntimeBindings = []domain.ResourceRuntimeBinding{
		{ResourceID: "one", RuntimeID: "local", Enabled: true}, {ResourceID: "two", RuntimeID: "local", Enabled: true},
		{ResourceID: "disabled", RuntimeID: "local"}, {ResourceID: "simulation", RuntimeID: "sim", Enabled: true},
	}
	r := harness.Request{EnvironmentID: "env", Mode: "execute"}
	var pin harnessEnvironmentPin
	got, err := h.harnessCapacity(t.Context(), r, &pin)
	require.NoError(t, err)
	require.Equal(t, []harness.Capacity{{CPU: 0, Count: 1}, {CPU: 2, Count: 1}}, got)
	original := env.Version
	env.Version.ConfigurationHash = "replacement"
	_, err = h.harnessCapacity(t.Context(), r, &pin)
	require.ErrorContains(t, err, "environment changed")
	env.Version = original
	r.Mode = "simulate"
	got, err = h.harnessCapacity(t.Context(), r, &pin)
	require.NoError(t, err)
	require.Equal(t, []harness.Capacity{{CPU: 32, Count: 1}}, got)
	env.RuntimeBindings = nil
	_, err = h.harnessCapacity(t.Context(), r, &pin)
	require.ErrorContains(t, err, "schedulable")
}

func TestAdmissionBeforeSubmission(t *testing.T) {
	limit := 2.5
	batch := HarnessBatch{CostLeft: &limit, Mode: "execute"}
	estimate := domain.PredictedMetrics{Cost: 3}
	require.ErrorContains(t, checkHarnessEstimate(t.Context(), batch, estimate), "cost units")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	estimate = domain.PredictedMetrics{Cost: limit, MakespanSeconds: 300}
	require.ErrorContains(t, checkHarnessEstimate(ctx, batch, estimate), "remaining time")
	batch.Mode = "simulate"
	require.NoError(t, checkHarnessEstimate(ctx, batch, estimate))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"harnessInputs":{}}`))
	req.Header.Set("Content-Type", "application/json")
	newTestHandler().CreateExecutionPreflight(rec, req)
	require.Equal(t, 400, rec.Code)
}

func TestHarnessNeverSubmitsToAReplacedEnvironment(t *testing.T) {
	h, batch := harnessBatchFixture()
	h.environments.(harnessEnvironmentStub).env.Version.ConfigurationHash = "reviewed"
	h.environments.(harnessEnvironmentStub).env.Resources[0].Schedulable = true
	task, err := h.prepareHarness(t.Context(), harness.Request{
		Provider: "builtin", ProfileID: "cautious", Mode: "execute", EnvironmentID: "env",
		WorkflowID: "builtin.demo", CatalogVersion: "demo-v1", Goal: "prepare", Activities: []string{"prepare"}, MaxSteps: 1, MaxActivities: 1, TimeoutMinutes: 1,
	})
	require.NoError(t, err)
	require.Equal(t, "env-v1", task.EnvironmentVersionID)
	h.environments.(harnessEnvironmentStub).env.Version.ID = "env-v2"
	_, err = task.Inventory(t.Context())
	require.ErrorContains(t, err, "environment changed")
	batch.target = harnessEnvironmentPin{version: "env-v1", configuration: "reviewed"}
	result, err := h.ExecuteHarnessBatch(t.Context(), batch, nil)
	require.ErrorContains(t, err, "environment changed")
	require.Empty(t, result.WorkflowID)
	require.Empty(t, result.RunID)
}
