package mcpcontrol_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	api "github.com/UFFeScience/akoflow/internal/api/handlers/workflow_engine_api_handler"
	"github.com/UFFeScience/akoflow/internal/application/harnessprovider"
	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/token"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestManagedHarnessDiscoveryAndSelection(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var requests, starts atomic.Int32
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected model request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"data":[{"id":"other"},{"id":"qwen2.5:3b"}]}`)
	}))
	defer ollama.Close()
	f := newFixtureWithAPI(t, harnessDaemon(t, &starts))
	f.enable(t)
	const base = "/akoflow-api/harness-providers/"
	status, _ := f.request(t, "POST", base+"ollama/credentials/", map[string]string{"baseUrl": ollama.URL}, "operator-secret")
	require.Equal(t, http.StatusOK, status)
	model := map[string]any{"enabled": true, "provider": "ollama", "model": "qwen2.5:3b"}
	status, _ = f.request(t, "PUT", base+"default/", model, "operator-secret")
	require.Equal(t, http.StatusOK, status)
	for _, permission := range []string{"read", "write", "admin"} {
		t.Run(permission, func(t *testing.T) {
			id, credential := f.add(t, permission)
			session := managedHarnessSession(t, f, credential)
			before, dispatched := requests.Load(), starts.Load()
			checkHarnessDiscovery(t, f, session, id, permission != "read")
			providers := harnessData(t, session, "list_harness_providers", map[string]any{})
			require.Equal(t, before, requests.Load(), "discovery must not contact a model account")
			require.Equal(t, model, providers["defaultModel"])
			choice := providers["defaultModel"].(map[string]any)
			models := harnessData(t, session, "list_harness_models", map[string]any{
				"path": map[string]any{"provider": choice["provider"]},
			})
			require.Contains(t, models["models"], choice["model"])
			args := map[string]any{"requestId": "start-" + id, "body": map[string]any{
				"goal": "Summarize results", "provider": choice["provider"], "model": choice["model"],
			}}
			if permission == "read" {
				requireUnavailableTool(t, session, "start_harness", args)
				require.Equal(t, dispatched, starts.Load())
				return
			}
			require.Equal(t, "test-run", harnessData(t, session, "start_harness", args)["id"])
			require.Equal(t, dispatched+1, starts.Load())
			if permission == "admin" {
				// Unknown tools close the HTTP session. Use a fresh one per rejection.
				for _, name := range []string{"set_harness_default", "connect_harness_provider", "disconnect_harness_provider"} {
					requireUnavailableTool(t, managedHarnessSession(t, f, credential), name, map[string]any{"requestId": id + "-" + name})
				}
			}
		})
	}
}

func harnessDaemon(t *testing.T, starts *atomic.Int32) http.Handler {
	t.Helper()
	h, err := api.New(api.Dependencies{
		HarnessProviders: harnessprovider.New(token.New(t.TempDir())),
		Environments:     struct{ ports.EnvironmentCatalog }{},
		Workflows:        struct{ ports.WorkflowStore }{},
		Plans:            struct{ ports.PlanStore }{},
		Events:           struct{ ports.EventPublisher }{},
		Validator:        struct{ ports.PlanValidator }{},
		Executions:       struct{ api.ExecutionQuery }{},
		Topologies:       struct{ ports.NetworkTopologyStore }{},
		Scopes:           struct{ ports.ExecutionScopeStore }{},
		Resources:        struct{ ports.ResourceInventory }{},
		Instance:         struct{ ports.InstanceStore }{},
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /akoflow-api/harness-providers/{$}", h.ListHarnessProviders)
	mux.HandleFunc("GET /akoflow-api/harness-providers/{provider}/models/", h.ListHarnessModels)
	mux.HandleFunc("POST /akoflow-api/harness-providers/{provider}/credentials/", h.ConnectHarnessProvider)
	mux.HandleFunc("DELETE /akoflow-api/harness-providers/{provider}/credentials/", h.DisconnectHarnessProvider)
	mux.HandleFunc("PUT /akoflow-api/harness-providers/default/{$}", h.SetHarnessDefault)
	mux.HandleFunc("GET /akoflow-api/instance/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"desktop-test-instance"}`)
	})
	// Capture the submission at the daemon boundary without invoking inference or Docker.
	mux.HandleFunc("POST /akoflow-api/harnesses/", func(w http.ResponseWriter, r *http.Request) {
		starts.Add(1)
		var input struct{ Provider, Model string }
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Provider != "ollama" || input.Model != "qwen2.5:3b" {
			t.Error("the selected provider and model did not reach the daemon")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, `{"id":"test-run"}`)
	})
	return mux
}

func managedHarnessSession(t *testing.T, f *fixture, credential string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "Harness connection test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: f.server.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{credential}},
		DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { session.Close() })
	return session
}

func checkHarnessDiscovery(t *testing.T, f *fixture, session *mcp.ClientSession, id string, write bool) {
	t.Helper()
	names := map[string]bool{}
	for tool, err := range session.Tools(t.Context(), nil) {
		require.NoError(t, err)
		names[tool.Name] = true
	}
	status, probe := f.request(t, "POST", "/akoflow-api/mcp/clients/"+id+"/probe/", nil, "operator-secret")
	require.Equal(t, http.StatusOK, status)
	checks := fmt.Sprint(probe["checks"])
	for _, name := range []string{"list_harness_providers", "list_harness_models"} {
		require.True(t, names[name])
		require.Contains(t, checks, name)
	}
	require.Equal(t, write, names["start_harness"])
	if write {
		require.Contains(t, checks, "start_harness")
	} else {
		require.NotContains(t, checks, "start_harness")
	}
	for _, name := range []string{"set_harness_default", "connect_harness_provider", "disconnect_harness_provider"} {
		require.False(t, names[name], "unexpected tool %s", name)
	}
}

func requireUnavailableTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) {
	t.Helper()
	_, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.ErrorContains(t, err, "unknown tool")
}

func harnessData(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	require.False(t, result.IsError, "%s failed: %v", name, result.Content)
	return result.StructuredContent.(map[string]any)["data"].(map[string]any)
}
