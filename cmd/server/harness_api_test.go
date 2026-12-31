package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/api/httpserver"
	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config/logger"
	dbharness "github.com/UFFeScience/akoflow/internal/infrastructure/database/harness"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type harnessTestAPI struct {
	app *application
	mux http.Handler
}

func newHarnessTestAPI(t *testing.T, root, mode string) harnessTestAPI {
	t.Helper()
	t.Setenv("AKOFLOW_DATABASE_PATH", filepath.Join(root, "akoflow.db"))
	t.Setenv("AKOFLOW_INSTANCE_ARCHIVE_ROOT", filepath.Join(root, "archives"))
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME", "")
	t.Setenv("AKOFLOW_OLLAMA_URL", "")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	settings := config.Settings{HTTPAddress: ":0", DefaultNamespace: "akoflow", ArtifactStoreRoot: t.TempDir()}
	app, err := newApplication(ctx, settings, logger.NewStdLogger())
	require.NoError(t, err)
	t.Cleanup(func() { cancel(); require.NoError(t, app.Close()) })
	if mode != "" {
		createHarnessEnvironment(t, app, mode)
		done := make(chan error, 1)
		go func() { done <- app.eventLoop.Run(ctx) }()
		t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
	}
	mux := httpserver.SecureAPI(httpserver.NewMux(app.api), httpserver.SecurityOptions{BearerToken: "test-daemon-token"})
	return harnessTestAPI{app: app, mux: mux}
}

func (api harnessTestAPI) call(t *testing.T, method, path string, body any, status int, out any) string {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, "/akoflow-api/"+path, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer test-daemon-token")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	api.mux.ServeHTTP(rec, req)
	require.Equal(t, status, rec.Code, "%s %s: %s", method, path, rec.Body.String())
	if out != nil {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out))
	}
	return rec.Body.String()
}

type harnessAPICatalog struct {
	Version    string
	Activities []harness.Template
}

func (api harnessTestAPI) catalog(t *testing.T, workflowID string) harnessAPICatalog {
	t.Helper()
	var result harnessAPICatalog
	api.call(t, "GET", "harness-catalog/"+workflowID+"/", nil, 200, &result)
	return result
}

func harnessDemo() harness.Request {
	return harness.Request{
		WorkflowID: "builtin.demo", CatalogVersion: "demo-v1", ProfileID: "parallel", Provider: "builtin",
		Mode: "execute", EnvironmentID: "env", Goal: "Compare the scores.", RequiredActivity: "compare",
		Activities: []string{"prepare", "baseline", "candidate", "compare"},
		MaxSteps:   4, MaxActivities: 4, TimeoutMinutes: 2,
	}
}

func TestHarnessAPIRoutes(t *testing.T) {
	api := newHarnessTestAPI(t, t.TempDir(), "simulate")
	for _, path := range []string{"harnesses/", "harness-providers/", "harness-catalog/builtin.demo/"} {
		rec := httptest.NewRecorder()
		api.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/akoflow-api/"+path, nil))
		require.Equal(t, 401, rec.Code)
	}
	request := harnessDemo()
	request.Mode = "simulate"
	catalog := api.catalog(t, request.WorkflowID)
	require.Equal(t, request.CatalogVersion, catalog.Version)
	require.Len(t, catalog.Activities, 4)
	require.Equal(t, []string{"baseline", "candidate"}, catalog.Activities[3].DependsOn)
	api.call(t, "GET", "harness-catalog/unknown/", nil, 422, nil)
	api.call(t, "GET", "harnesses/unknown/", nil, 404, nil)
	api.call(t, "POST", "harnesses/unknown/cancel/", nil, 409, nil)
	api.call(t, "POST", "harnesses/unknown/approve/", harness.Approval{Index: 1}, 409, nil)
	api.call(t, "POST", "harnesses/", map[string]any{"apiKey": "not-allowed"}, 400, nil)
	for _, change := range []func(*harness.Request){
		func(r *harness.Request) { r.Goal = " " },
		func(r *harness.Request) { r.WorkflowID = "missing" },
		func(r *harness.Request) { r.CatalogVersion = "stale" },
		func(r *harness.Request) { r.Activities = []string{"compare"} },
		func(r *harness.Request) { r.MaxActivities = 3 },
		func(r *harness.Request) { r.EnvironmentID = "missing" },
		func(r *harness.Request) { r.Provider = "ollama"; r.Model = "sample" },
		func(r *harness.Request) { r.Mode = "execute" }, // only a simulation runtime exists
	} {
		invalid := request
		change(&invalid)
		api.call(t, "POST", "harnesses/", invalid, 422, nil)
	}
	var index struct {
		SupportsReviewSteps bool
		Profiles            []harness.Profile
		Runs                []harness.Run
	}
	api.call(t, "GET", "harnesses/", nil, 200, &index)
	require.Equal(t, harness.Profiles(), index.Profiles)
	require.True(t, index.SupportsReviewSteps)
	require.Empty(t, index.Runs, "rejected requests must not start a worker")
}

func TestHarnessIndexFiltersGeneratedWorkflowBeforeRecentLimit(t *testing.T) {
	api := newHarnessTestAPI(t, t.TempDir(), "")
	journal := dbharness.Journal{DB: api.app.database}
	original := harness.Run{
		ID: "origin", WorkflowID: "generated", Status: "completed", UpdatedAt: time.Now().UTC(),
		Request: harness.Request{WorkflowID: "source"},
		Steps:   []harness.Step{{Index: 1, WorkflowID: "generated", VersionID: "generated-v1"}},
	}
	require.NoError(t, journal.Save(t.Context(), original))
	for i := 1; i <= 101; i++ {
		require.NoError(t, journal.Save(t.Context(), harness.Run{
			ID: fmt.Sprintf("copy-%d", i), WorkflowID: fmt.Sprintf("generated-%d", i),
			Status: "completed", UpdatedAt: original.UpdatedAt.Add(time.Duration(i) * time.Second),
			Request: harness.Request{WorkflowID: original.WorkflowID},
		}))
	}
	list := func(query string) ([]harness.Run, map[string]json.RawMessage) {
		t.Helper()
		var index map[string]json.RawMessage
		api.call(t, "GET", "harnesses/"+query, nil, 200, &index)
		var runs []harness.Run
		require.NoError(t, json.Unmarshal(index["runs"], &runs))
		require.NotNil(t, runs)
		delete(index, "runs")
		return runs, index
	}
	recent, metadata := list("")
	require.Len(t, recent, 100)
	require.NotContains(t, recent, original)
	filtered, other := list("?workflowId=generated")
	require.Equal(t, []harness.Run{original}, filtered)
	require.Equal(t, metadata, other)
	empty, _ := list("?workflowId=source")
	require.Empty(t, empty)
	unfiltered, _ := list("?workflowId=")
	require.Equal(t, recent, unfiltered)
}

func TestHarnessAPIRestart(t *testing.T) {
	root := t.TempDir()
	run := harness.Run{ID: "interrupted", Request: harnessDemo(), Status: "running", Steps: []harness.Step{{Index: 1, Status: "running", ExecutionID: "prior-native-job"}}}
	t.Run("before", func(t *testing.T) {
		api := newHarnessTestAPI(t, root, "")
		journal := dbharness.Journal{DB: api.app.database}
		require.NoError(t, journal.Save(t.Context(), run))
		var saved harness.Run
		api.call(t, "GET", "harnesses/interrupted/", nil, 200, &saved)
		require.Equal(t, run, saved)
	})
	t.Run("after", func(t *testing.T) {
		api := newHarnessTestAPI(t, root, "")
		var saved harness.Run
		api.call(t, "GET", "harnesses/interrupted/", nil, 200, &saved)
		require.Equal(t, "failed", saved.Status)
		require.Contains(t, saved.Error, "restarted")
		require.Equal(t, "interrupted", saved.Steps[0].Status)
		require.Equal(t, "prior-native-job", saved.Steps[0].ExecutionID)
		api.call(t, "POST", "harnesses/interrupted/cancel/", nil, 409, nil)
	})
}

func (api harnessTestAPI) start(t *testing.T, request harness.Request) string {
	t.Helper()
	var initial harness.Run
	api.call(t, "POST", "harnesses/", request, 202, &initial)
	require.Equal(t, "running", initial.Status)
	require.NotEmpty(t, initial.ID)
	return "harnesses/" + initial.ID + "/"
}

func (api harnessTestAPI) await(t *testing.T, path, status string) harness.Run {
	t.Helper()
	deadline := time.NewTimer(120 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var run harness.Run
		api.call(t, "GET", path, nil, 200, &run)
		if run.Status != "running" {
			require.Equal(t, status, run.Status, "%s", run.Error)
			return run
		}
		select {
		case <-deadline.C:
			t.Fatalf("timeout waiting for %s", path)
		case <-ticker.C:
		}
	}
}

func TestHarnessAPIBuiltin(t *testing.T) {
	image := os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE")
	if image == "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE=alpine:3.20 to run the built-in Harness in Docker")
	}
	for _, mode := range []string{"simulate", "execute"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "execute" && image != "alpine:3.20" {
				t.Skip("the built-in workflow uses alpine:3.20")
			}
			api := newHarnessTestAPI(t, t.TempDir(), mode)
			request := harnessDemo()
			request.Mode = mode
			path := api.start(t, request)
			final := api.await(t, path, "completed")
			require.Len(t, final.Steps, 3)
			require.NotEmpty(t, final.WorkflowID)
			var index struct{ Runs []harness.Run }
			api.call(t, "GET", "harnesses/", nil, 200, &index)
			require.Equal(t, []harness.Run{final}, index.Runs)
			for i, step := range final.Steps {
				require.Equal(t, "completed", step.Status)
				require.NotEmpty(t, step.PlanID)
				require.NotEmpty(t, step.ExecutionID)
				require.Equal(t, final.WorkflowID, step.WorkflowID)
				require.Equal(t, fmt.Sprintf("%s-v%d", final.WorkflowID, i+1), step.VersionID)
				var version domain.WorkflowVersion
				api.call(t, "GET", "workflow-versions/"+step.VersionID+"/", nil, 200, &version)
				require.Len(t, version.Activities, []int{1, 3, 4}[i])
				require.Len(t, version.Dependencies, []int{0, 2, 4}[i])
				var monitor struct {
					HarnessBatch struct{ ActivityIDs []string }
				}
				api.call(t, "GET", "execution-runs/"+step.ExecutionID+"/?view=monitor", nil, 200, &monitor)
				require.Len(t, monitor.HarnessBatch.ActivityIDs, []int{1, 2, 1}[i])
				require.Len(t, step.Capacity, 1)
				require.Equal(t, 2.0, step.Capacity[0].CPU)
			}
			if mode == "execute" {
				require.Contains(t, final.Steps[2].Observation, "score=0.86")
			}
			yaml := api.call(t, "GET", "workflow-definitions/"+final.WorkflowID+"/export/", nil, 200, nil)
			require.Contains(t, yaml, "compare")
			require.NotContains(t, yaml, "test-daemon-token")
		})
	}
}

// Exercise the same model discovery, credentials API and inference protocol as
// Desktop, without sending the test inputs to an external provider.
func (api harnessTestAPI) connectModel(t *testing.T, chat http.HandlerFunc) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("daemon token reached model discovery")
		}
		fmt.Fprint(w, `{"data":[{"id":"local-chat"}]}`)
	})
	mux.HandleFunc("POST /v1/chat/completions", chat)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	body := map[string]string{"baseUrl": server.URL}
	path := "harness-providers/ollama/"
	api.call(t, "POST", path+"credentials/", body, 200, nil)
	var inventory struct{ Models []string }
	api.call(t, "GET", path+"models/", nil, 200, &inventory)
	require.Equal(t, []string{"local-chat"}, inventory.Models)
}

func TestHarnessAPIModelSelection(t *testing.T) {
	api := newHarnessTestAPI(t, t.TempDir(), "")
	api.connectModel(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected inference") })
	r := harnessDemo()
	r.Provider, r.Model, r.Mode, r.EnvironmentID = "ollama", "missing", "compose", ""
	api.call(t, "POST", "harnesses/", r, 422, nil)
	var inventory struct {
		Providers []struct {
			ID        string
			Connected bool
			Local     bool
		}
	}
	api.call(t, "GET", "harness-providers/", nil, 200, &inventory)
	require.Len(t, inventory.Providers, 5)
	for _, provider := range inventory.Providers {
		if provider.ID == "codex" || provider.ID == "claude" {
			require.True(t, provider.Local)
			continue
		}
		require.False(t, provider.Local)
		require.Equal(t, provider.ID == "ollama", provider.Connected)
	}
	api.call(t, "DELETE", "harness-providers/ollama/credentials/", nil, 200, nil)
	api.call(t, "GET", "harness-providers/ollama/models/", nil, 409, nil)
}

func TestHarnessAPIModelDecisions(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE to test Docker composition")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "")
	source := requests.Workflow{Name: "demo", Spec: requests.WorkflowSpec{
		Namespace: "research", Image: "alpine:3.20",
		Activities: []requests.WorkflowActivity{
			{Name: "train", Run: "echo PRIVATE_AUTHOR_COMMAND", ExpectedOutputs: []string{"metrics"}},
			{Name: "collect", Run: "cat metrics", DependsOn: []string{"train"}},
		},
	}}
	api.call(t, "POST", "workflow-definitions/", source, 201, nil)
	catalog := api.catalog(t, source.Name)
	require.Len(t, catalog.Activities, 2, "the user's demo workflow must not be shadowed by builtin.demo")
	require.Equal(t, "train", catalog.Activities[0].Name)

	replies := make(chan string, 3)
	replies <- `{"reason":"invalid","actions":[{"template":"train","command":"INJECTED"}],"done":false}`
	replies <- `{"reason":"collect two trials","actions":[{"template":"train","repeat":2}],"done":false}`
	replies <- `{"reason":"join both trials","actions":[{"template":"collect"}],"done":true}`
	close(replies)
	prompts := make(chan string, 4)
	api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("Authorization") != "" {
			t.Errorf("invalid inference request: %v", err)
		}
		reply, ok := <-replies
		if !ok {
			http.Error(w, "unexpected model call", 500)
			return
		}
		prompts <- string(data)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, reply)
	})
	request := harness.Request{
		Provider: "ollama", Model: "local-chat", WorkflowID: "demo", CatalogVersion: catalog.Version, ProfileID: "parallel",
		Goal: "Run two trials.", Mode: "compose", Activities: []string{"train", "collect"}, RequiredActivity: "collect",
		Context:  "Use independent seeds.",
		MaxSteps: 2, MaxActivities: 3, MaxPerTemplate: 2, TimeoutMinutes: 2,
	}
	final := api.await(t, api.start(t, request), "completed")
	require.Len(t, prompts, 3)
	first, correction, last := <-prompts, <-prompts, <-prompts
	require.NotContains(t, first+correction+last, "PRIVATE_AUTHOR_COMMAND")
	require.Contains(t, first, "Use independent seeds.")
	require.Contains(t, correction, "correction")
	require.Contains(t, last, "train-2")
	require.Len(t, final.Steps, 2)
	require.Empty(t, final.Steps[0].ExecutionID)
	require.ElementsMatch(t, []string{"train", "train-2"}, final.Steps[1].Activities[0].DependsOn)
	var workflow domain.WorkflowDefinition
	saved := api.call(t, "GET", "workflow-definitions/"+final.WorkflowID+"/", nil, 200, &workflow)
	require.NotContains(t, saved, "INJECTED")
	require.Contains(t, saved, "PRIVATE_AUTHOR_COMMAND")
	require.Equal(t, 2, workflow.Version.Version)
	require.Len(t, workflow.Version.Activities, 3)
	var copy domain.WorkflowDefinition
	api.call(t, "POST", "workflow-definition-actions/duplicate/"+final.WorkflowID+"/", map[string]string{"name": "independent trials"}, 201, &copy)
	require.Len(t, copy.Version.Activities, 3)
	for _, node := range copy.Version.Activities {
		if node.Name != "collect" {
			require.Equal(t, []any{"metrics"}, node.Metadata["expectedOutputs"])
		}
	}
	for _, a := range workflow.Version.Activities {
		if a.Name == "collect" {
			continue
		}
		require.Equal(t, []any{"metrics"}, a.Metadata["expectedOutputs"])
		want := map[string]string{"train": "1", "train-2": "2"}
		require.Equal(t, want[a.Name], a.Command.Environment["AKOFLOW_HARNESS_OCCURRENCE"])
	}
}

func TestHarnessAPICancel(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE to test worker cancellation")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "")
	started, stopped := make(chan struct{}), make(chan struct{})
	api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(15 * time.Second):
			t.Error("cancellation did not reach the provider")
		}
	})
	req := harnessDemo()
	req.Provider, req.Model, req.Mode, req.EnvironmentID = "ollama", "local-chat", "compose", ""
	path := api.start(t, req)
	select {
	case <-started:
	case <-time.After(time.Minute):
		t.Fatal("no inference request")
	}
	api.call(t, "POST", "factory-reset/", nil, 409, nil)
	api.call(t, "POST", path+"cancel/", nil, 200, nil)
	run := api.await(t, path, "cancelled")
	require.Empty(t, run.WorkflowID)
	require.Empty(t, run.Steps)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("model request did not stop")
	}
}

func TestHarnessAPINamedFlow(t *testing.T) {
	// Reuse the native authoring fixture with a bounded loop, conditional,
	// two parallel prerequisites and a downstream join.
	data, err := os.ReadFile("../../internal/api/requests/testdata/flow-dag.yaml")
	require.NoError(t, err)
	var source map[string]any
	require.NoError(t, yaml.Unmarshal(data, &source))

	for _, tc := range []struct {
		placement        string
		weight, physical int
	}{{"shared", 12, 6}, {"perActivity", 13, 18}} {
		t.Run(tc.placement, func(t *testing.T) {
			api := newHarnessTestAPI(t, t.TempDir(), "")
			source["spec"].(map[string]any)["flow"].(map[string]any)["placement"] = tc.placement
			api.call(t, "POST", "workflow-definitions/", source, 201, nil)

			const id = "lote-com-dependencias"
			catalog := api.catalog(t, id)
			var group harness.Template
			for _, activity := range catalog.Activities {
				if activity.Name == "ajuste" {
					group = activity
				}
			}
			require.True(t, group.Atomic)
			require.Equal(t, tc.weight, group.ActivityCount)
			require.ElementsMatch(t, []string{"validar", "conferir"}, group.DependsOn)
			r := harness.Request{
				WorkflowID: id, CatalogVersion: catalog.Version, Mode: "compose", ProfileID: "parallel", Provider: "builtin",
				Goal: "Run the full DAG", RequiredActivity: "finalizar", TimeoutMinutes: 1, MaxSteps: 5,
				Activities: []string{"preparar", "validar", "conferir", "ajuste", "consolidar", "finalizar"}, MaxActivities: tc.weight + 4,
			}
			response := api.call(t, "POST", "harnesses/", r, 422, nil)
			require.Contains(t, response, "budget")
			t.Run("compose", func(t *testing.T) {
				if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" {
					t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE to test Docker composition")
				}
				r.MaxActivities++
				final := api.await(t, api.start(t, r), "completed")
				require.Len(t, final.Steps, 5)
				require.Equal(t, tc.weight, final.Steps[2].Activities[0].ActivityCount)
				var generated domain.WorkflowDefinition
				api.call(t, "GET", "workflow-definitions/"+final.WorkflowID+"/", nil, 200, &generated)
				require.Len(t, generated.Version.Activities, tc.physical)
				portable := requests.PortableWorkflow(generated)
				require.NotNil(t, portable.Spec.Flow)
				require.Equal(t, tc.placement, portable.Spec.Flow.Placement)
				require.Equal(t, 5, portable.Spec.Flow.Steps[0].Repeat.MaxIterations)
				require.Empty(t, portable.Spec.Triggers, "composition must not copy a recurring schedule")
			})
		})
	}
}
