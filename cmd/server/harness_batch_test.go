package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	api "github.com/UFFeScience/akoflow/internal/api/handlers/workflow_engine_api_handler"
	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config/logger"
	"github.com/stretchr/testify/require"
)

func TestHarnessBatchSimulation(t *testing.T) {
	testHarnessBatch(t, "simulate", "busybox:1.37")
}

func TestHarnessBatchDocker(t *testing.T) {
	image := os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE")
	if image == "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE to a local OCI image providing sh")
	}
	testHarnessBatch(t, "execute", image)
}

func testHarnessBatch(t *testing.T, mode, image string) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	t.Setenv("AKOFLOW_DATABASE_PATH", filepath.Join(t.TempDir(), "akoflow.db"))
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME", "")
	app, err := newApplication(ctx, config.Settings{HTTPAddress: ":0", DefaultNamespace: "akoflow", ArtifactStoreRoot: t.TempDir()}, logger.NewStdLogger())
	require.NoError(t, err)
	defer app.Close()
	createHarnessEnvironment(t, app, mode)
	done := make(chan error, 1)
	go func() { done <- app.eventLoop.Run(ctx) }()
	defer func() { cancel(); require.NoError(t, <-done) }()

	batch := api.HarnessBatch{
		EnvironmentID: "env", Mode: mode, PriorRuns: map[string]string{},
		Workflow: requests.Workflow{Spec: requests.WorkflowSpec{Namespace: "research", Image: image}},
	}
	groups := [][]requests.WorkflowActivity{
		{{Name: "prepare", Run: "echo 42 > dataset"}},
		{
			{Name: "baseline", Run: "test $(cat dataset) = 42 && echo 0.8 > baseline", DependsOn: []string{"prepare"}},
			{Name: "candidate", Run: "test $(cat dataset) = 42 && echo 0.9 > candidate", DependsOn: []string{"prepare"}},
		},
		{{Name: "compare", Run: "test $(cat baseline) = 0.8 && test $(cat dataset) = 42 && echo AKOFLOW_METRIC score=$(cat candidate)", DependsOn: []string{"prepare", "baseline", "candidate"}}},
	}
	for i, group := range groups {
		for pos := range group {
			group[pos].Simulation = &domain.ActivitySimulation{DurationSeconds: 2}
		}
		batch.Workflow.Name = "study"
		batch.Step = i + 1
		batch.Workflow.Spec.Activities = append(batch.Workflow.Spec.Activities, group...)
		var submitted string
		result, err := app.api.ExecuteHarnessBatch(ctx, batch, func(id string) { submitted = id })
		if err != nil {
			var failure string
			_ = app.database.QueryRow("SELECT failure_reason FROM execution_runs WHERE id=?", result.RunID).Scan(&failure)
			t.Fatalf("batch %d failed: %v, %s", i+1, err, failure)
		}
		require.NotEmpty(t, submitted)
		require.Equal(t, submitted, result.RunID)
		require.NotEmpty(t, result.PlanID)
		require.Equal(t, batch.Workflow.Name, result.WorkflowID)
		batch.WorkflowID = result.WorkflowID
		var version string
		require.NoError(t, app.database.QueryRow("SELECT workflow_version_id FROM schedule_plans WHERE id=?", result.PlanID).Scan(&version))
		require.Equal(t, fmt.Sprintf("study-v%d", i+1), version)
		checkHarnessMonitor(t, app, result.RunID, len(group))
		require.Len(t, result.Tasks, len(group))
		for _, a := range group {
			batch.PriorRuns[a.Name] = result.RunID
		}
		t.Logf("batch %d: %s", i+1, result.Observation)
		if i == 2 && mode == "execute" {
			require.Contains(t, result.Observation, "score=0.9")
		}
	}
}

func checkHarnessMonitor(t *testing.T, app *application, id string, count int) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/executions/?view=monitor", nil)
	req.SetPathValue("runId", id)
	app.api.GetExecution(rec, req)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var body struct {
		HarnessBatch struct{ ActivityIDs []string }
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.HarnessBatch.ActivityIDs, count)
}

func createHarnessEnvironment(t *testing.T, app *application, mode string) {
	t.Helper()
	runtime := domain.EnvironmentRuntime{ID: "local", Name: "Local", Driver: domain.RuntimeDriverLocal, Mode: domain.RuntimeModeExecution}
	if mode == "simulate" {
		runtime.ID, runtime.Driver, runtime.Mode = "sim", domain.RuntimeDriverSimGrid, domain.RuntimeModeSimulation
	}
	env := domain.EnvironmentDefinition{
		Environment: domain.Environment{ID: "env", Name: "Local"},
		Version:     domain.EnvironmentVersion{ID: "env-v1", Version: 1, Status: domain.EnvironmentVersionPublished, NetworkModel: "local", InterferenceModel: "none", CostModel: "free", ConfigurationHash: "hash"},
		Runtimes:    []domain.EnvironmentRuntime{runtime},
		Resources: []domain.Resource{{
			ID: "local-machine", Type: domain.ResourceLocalMachine, Name: "Machine", ProviderID: "local",
			ExecutionTarget: domain.ExecutionTargetDirect, CPUCores: 2, CPUCapacity: 2, MemoryBytes: 4 << 30, ComputeSpeedup: 1, Schedulable: true,
		}},
		RuntimeBindings: []domain.ResourceRuntimeBinding{{ResourceID: "local-machine", RuntimeID: runtime.ID, Enabled: true}},
	}
	body, err := json.Marshal(env)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/environments", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	app.api.CreateEnvironment(rec, req)
	require.Equal(t, 201, rec.Code, rec.Body.String())
}
