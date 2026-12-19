package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/mcpbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestHarnessExportReviseDuplicateAndReplay(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") != "alpine:3.20" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE=alpine:3.20 for Docker replay")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	run := api.await(t, api.start(t, harnessDemo()), "completed")
	last := run.Steps[len(run.Steps)-1]
	// Shut down the coordinator for the rest of this test. All subsequent
	// operations use the regular workflow and execution APIs.
	api.app.api.CloseHarnesses()
	standaloneReplay(t, api, last, 4)
	file := api.call(t, "GET", "workflow-definitions/"+last.WorkflowID+"/export/", nil, 200, nil)
	var source map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(file), &source))
	source["name"] = "independent import"
	var imported domain.WorkflowDefinition
	api.call(t, "POST", "workflow-definitions/import/", source, 201, &imported)
	require.Len(t, imported.Version.Activities, 4)
	require.Len(t, imported.Version.Dependencies, 4)
	require.NotEqual(t, last.WorkflowID, imported.ID)
	var cloned domain.WorkflowDefinition
	api.call(t, "POST", "workflow-definition-actions/duplicate/"+last.WorkflowID+"/", map[string]string{"name": "harness copy"}, 201, &cloned)
	require.Equal(t, 1, cloned.Version.Version)
	require.Len(t, cloned.Version.Dependencies, 4)
	require.Len(t, cloned.Version.Activities, 4)
	revise := "workflow-definition-actions/revise/" + cloned.ID + "/" + cloned.Version.ID + "/"
	source["name"] = cloned.Name
	acts := source["spec"].(map[string]any)["activities"].([]any)
	acts[0].(map[string]any)["command"].(map[string]any)["arguments"] = []string{"-c", "echo 200 > sample"}
	var edited domain.WorkflowDefinition
	api.call(t, "POST", revise, source, 201, &edited)
	require.Equal(t, 2, edited.Version.Version)
	require.Equal(t, "echo 200 > sample", edited.Version.Activities[0].Command.Arguments[1])
	api.call(t, "POST", revise, source, 409, nil)
	var original domain.WorkflowVersion
	api.call(t, "GET", "workflow-versions/"+last.VersionID+"/", nil, 200, &original)
	require.Contains(t, original.Activities[0].Command.Arguments[1], "100")
}

func standaloneReplay(t *testing.T, api harnessTestAPI, step harness.Step, count int) {
	t.Helper()
	var job ports.ExecutionRequest
	var env domain.EnvironmentDefinition
	api.call(t, "GET", "environments/env/", nil, 200, &env)
	job.Resources, job.Runtimes, job.RuntimeBindings = env.Resources, env.Runtimes, env.RuntimeBindings
	api.call(t, "GET", "workflow-versions/"+step.VersionID+"/", nil, 200, &job.Workflow)
	api.call(t, "GET", "schedule-plans/"+step.PlanID+"/", nil, 200, &job.Plan)
	api.call(t, "GET", "execution-scopes/"+job.Plan.ExecutionScopeID+"/", nil, 200, &job.ExecutionScope)
	api.call(t, "GET", "network-topologies/"+job.Plan.NetworkTopologyID+"/", nil, 200, &job.NetworkTopology)
	job.Run = domain.ExecutionRun{ID: "replay", Mode: domain.ExecutionModeReal, SchedulePlanID: job.Plan.ID}
	require.Len(t, job.Plan.Assignments, count)
	api.call(t, "POST", "execution-runs/", job, 202, nil)
	var view struct {
		Run          domain.ExecutionRun
		Activities   []domain.TaskExecution
		HarnessBatch any
	}
	for limit := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		api.call(t, "GET", "execution-runs/replay/?view=monitor", nil, 200, &view)
		require.NotEmpty(t, view.Run.ID)
		require.NotEqual(t, domain.ExecutionRunFailed, view.Run.Status, view.Run.FailureReason)
		if view.Run.Status == domain.ExecutionRunCompleted {
			break
		}
		require.True(t, time.Now().Before(limit), "replay timed out")
	}
	require.Len(t, view.Activities, count)
	require.Nil(t, view.HarnessBatch)
}

func harnessMCPSession(t *testing.T, api harnessTestAPI, permission mcpbridge.Permission) *mcp.ClientSession {
	t.Helper()
	server := httptest.NewServer(api.mux)
	t.Cleanup(server.Close)
	bridge, err := mcpbridge.New(mcpbridge.Options{
		APIURL: server.URL + "/akoflow-api", APIToken: "test-daemon-token", Permissions: permission, StateDirectory: t.TempDir(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { bridge.Close() })
	st, ct := mcp.NewInMemoryTransports()
	s, err := bridge.Server().Connect(t.Context(), st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	c := mcp.NewClient(&mcp.Implementation{Name: "harness-contract-test", Version: "1"}, nil)
	session, err := c.Connect(t.Context(), ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { session.Close() })
	return session
}

func TestHarnessMCPPermissionsAndCatalog(t *testing.T) {
	api := newHarnessTestAPI(t, t.TempDir(), "")
	for _, p := range []mcpbridge.Permission{mcpbridge.Read, mcpbridge.Write} {
		s := harnessMCPSession(t, api, p)
		tools := map[string]*mcp.Tool{}
		for tool, err := range s.Tools(t.Context(), nil) {
			require.NoError(t, err)
			tools[tool.Name] = tool
		}
		for _, name := range []string{"list_harnesses", "get_harness", "get_harness_catalog", "list_harness_providers", "list_harness_models", "get_harness_preset"} {
			require.Contains(t, tools, name)
			require.True(t, tools[name].Annotations.ReadOnlyHint)
		}
		require.Equal(t, p == mcpbridge.Write, tools["start_harness"] != nil)
		require.Equal(t, p == mcpbridge.Write, tools["approve_harness_step"] != nil)
		require.Equal(t, p == mcpbridge.Write, tools["revise_harness_step"] != nil)
		require.Equal(t, p == mcpbridge.Write, tools["cancel_harness"] != nil)
		require.Equal(t, p == mcpbridge.Write, tools["create_harness_preset"] != nil)
		require.Equal(t, p == mcpbridge.Write, tools["update_harness_preset"] != nil)
		require.NotContains(t, tools, "delete_harness_preset", "removing a saved preset requires admin confirmation")
		require.NotContains(t, tools, "connect_harness_provider")
		require.NotContains(t, tools, "disconnect_harness_provider")
		result, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_harness_catalog", Arguments: map[string]any{"path": map[string]string{"workflowId": "builtin.demo"}}})
		require.NoError(t, err)
		require.False(t, result.IsError, "%v", result.Content)
		require.Contains(t, result.Content[0].(*mcp.TextContent).Text, "demo-v1")
	}
}

func TestHarnessTrialsExample(t *testing.T) {
	data, err := os.ReadFile("../../docs/static/downloads/harness-trials.yaml")
	require.NoError(t, err)
	var source map[string]any
	require.NoError(t, yaml.Unmarshal(data, &source))
	for _, mode := range []string{"simulate", "execute"} {
		t.Run(mode, func(t *testing.T) {
			api := newHarnessTestAPI(t, t.TempDir(), mode)
			var original domain.WorkflowDefinition
			api.call(t, "POST", "workflow-definitions/", source, 201, &original)
			catalog := api.catalog(t, original.ID)
			require.Len(t, catalog.Activities, 3)
			r := harness.Request{
				Goal: "Prepare, run all trials and report", ProfileID: "cautious", Provider: "builtin", Mode: mode,
				WorkflowID: original.ID, CatalogVersion: catalog.Version, EnvironmentID: "env", TimeoutMinutes: 2,
				Activities: []string{"prepare", "trials", "report"}, RequiredActivity: "report", MaxSteps: 3, MaxActivities: 4,
			}
			api.call(t, "POST", "harnesses/", r, 422, nil)
			if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" || (mode == "execute" && os.Getenv("AKOFLOW_TEST_HARNESS_TRIALS_IMAGE") != "bash:5.2") {
				return
			}
			r.MaxActivities = 5
			run := api.await(t, api.start(t, r), "completed")
			require.Len(t, run.Steps, 3)
			require.Equal(t, 3, run.Steps[1].Activities[0].ActivityCount)
			if mode == "execute" {
				require.Contains(t, run.Steps[1].Observation, "count=3")
				require.Contains(t, run.Steps[2].Observation, "score=0.86")
			} else {
				require.Contains(t, run.Steps[1].Observation, "mode=simulation")
				require.NotContains(t, run.Steps[2].Observation, "score=")
			}
		})
	}
}

func TestHarnessMCPWriteReplay(t *testing.T) {
	api := newHarnessTestAPI(t, t.TempDir(), "")
	s := harnessMCPSession(t, api, mcpbridge.Write)
	req := harnessDemo()
	req.Mode, req.EnvironmentID = "compose", ""
	req.Context = "Use the same dataset in each branch"
	input := harness.PresetInput{Name: "MCP study", Request: req}
	write := func(tool, key string, body any) string {
		t.Helper()
		result, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"requestId": key, "body": body}})
		require.NoError(t, err)
		require.False(t, result.IsError, "%s", result.Content[0].(*mcp.TextContent).Text)
		raw, err := json.Marshal(result.StructuredContent)
		require.NoError(t, err)
		var record struct{ Data struct{ ID string } }
		require.NoError(t, json.Unmarshal(raw, &record))
		require.NotEmpty(t, record.Data.ID)
		return record.Data.ID
	}
	saved := write("create_harness_preset", "preset-1", input)
	require.Equal(t, saved, write("create_harness_preset", "preset-1", input))
	var preset harness.Preset
	api.call(t, "GET", "harness-presets/"+saved+"/", nil, 200, &preset)
	require.Equal(t, req.Context, preset.Request.Context)
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" {
		return
	}
	id := write("start_harness", "study-1", preset.Request)
	require.Equal(t, id, write("start_harness", "study-1", preset.Request))
	run := api.await(t, "harnesses/"+id+"/", "completed")
	require.Len(t, run.Steps, 3)
	var index struct{ Runs []harness.Run }
	api.call(t, "GET", "harnesses/", nil, 200, &index)
	require.Len(t, index.Runs, 1)
}
