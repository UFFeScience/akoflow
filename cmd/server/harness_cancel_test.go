package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestHarnessCancelNativeActivity(t *testing.T) {
	image := os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE")
	if image == "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE to a local OCI image with sh and sleep")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	source := requests.Workflow{Name: "Interruptible job", Spec: requests.WorkflowSpec{
		Namespace: "harness", Image: image, Activities: []requests.WorkflowActivity{
			{Name: "slow", Run: "exec sleep 30"},
			{Name: "next", Run: "echo 1", DependsOn: []string{"slow"}},
		},
	}}
	var original domain.WorkflowDefinition
	api.call(t, "POST", "workflow-definitions/", source, 201, &original)
	request := harness.Request{
		ProfileID: "cautious", Provider: "builtin", Mode: "execute", EnvironmentID: "env",
		WorkflowID: original.ID, CatalogVersion: original.Version.ID, Goal: "Check interruption",
		Activities: []string{"slow", "next"}, MaxActivities: 2, MaxSteps: 2, TimeoutMinutes: 2,
	}
	path := api.start(t, request)
	jobID := awaitHarnessRunningActivity(t, api, path)
	containers := func() string {
		buf, err := exec.CommandContext(t.Context(), "docker", "ps", "--filter", "label=akoflow.run="+jobID, "--format", "{{.ID}}").Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(buf))
	}
	require.NotEmpty(t, containers())
	api.call(t, "POST", path+"cancel/", nil, 200, nil)
	final := api.await(t, path, "cancelled")
	require.Len(t, final.Steps, 1)
	require.Equal(t, "cancelled", final.Steps[0].Status)
	require.Equal(t, jobID, final.Steps[0].ExecutionID)
	require.NotEmpty(t, final.WorkflowID)
	var status struct{ Run domain.ExecutionRun }
	api.call(t, "GET", "execution-runs/"+jobID+"/?view=monitor", nil, 200, &status)
	require.Equal(t, domain.ExecutionRunCancelled, status.Run.Status)
	for until := time.Now().Add(10 * time.Second); containers() != ""; time.Sleep(200 * time.Millisecond) {
		require.True(t, time.Now().Before(until), "the native activity is still running")
	}
	api.call(t, "POST", path+"cancel/", nil, 409, nil)
}

func awaitHarnessRunningActivity(t *testing.T, api harnessTestAPI, path string) string {
	t.Helper()
	until := time.Now().Add(45 * time.Second)
	for time.Now().Before(until) {
		var run harness.Run
		api.call(t, "GET", path, nil, 200, &run)
		require.Equal(t, "running", run.Status, run.Error)
		if len(run.Steps) != 0 && run.Steps[0].ExecutionID != "" {
			id := run.Steps[0].ExecutionID
			var view struct{ Activities []domain.TaskExecution }
			api.call(t, "GET", "execution-runs/"+id+"/?view=monitor", nil, 200, &view)
			if len(view.Activities) > 0 && view.Activities[0].Status == domain.TaskRunning {
				return id
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("native activity never started")
	return ""
}
