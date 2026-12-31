package mcpcontrol

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harnessprovider"
	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/token"
	"github.com/stretchr/testify/require"
)

// Exercise a local model without exposing any actual workflow or client data.
func TestLocalOllamaChat(t *testing.T) {
	url := os.Getenv("AKOFLOW_TEST_CHAT_OLLAMA")
	if url == "" {
		t.Skip("optional Ollama test")
	}
	providers := harnessprovider.New(token.New(t.TempDir()))
	_, err := providers.Connect(t.Context(), "ollama", "", url)
	require.NoError(t, err)
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/akoflow-api/workflow-definitions/" || r.URL.Query().Get("view") != "catalog" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"sample1","name":"Delta river"},{"id":"sample2","name":"Atlas"}]`))
	}))
	defer daemon.Close()
	m, err := New(Options{Directory: t.TempDir(), APIURL: daemon.URL + "/akoflow-api", Chat: providers, InitiallyEnabled: true})
	require.NoError(t, err)
	defer m.Close()
	for _, item := range []struct{ question, event, name string }{
		{"Consulte pelo MCP quais workflows tenho na minha instância. Responda em português apenas com os nomes.", "result", "list_workflows"},
		{"Inicie um Harness em modo compose usando o container alpine:3.20 com o objetivo de escrever 42 em um arquivo.", "approval", "start_harness"},
	} {
		data, err := json.Marshal(chatRequest{Provider: "ollama", Model: "qwen2.5:3b", Path: "/workflows", Messages: []chatMessage{{Role: "user", Content: item.question}}})
		require.NoError(t, err)
		req := httptest.NewRequest("POST", "/akoflow-api/mcp/chat/", strings.NewReader(string(data)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		m.ControlHandler().ServeHTTP(w, req)
		events := w.Body.String()
		require.Contains(t, events, `"type":"done"`)
		require.Contains(t, events, `"type":"`+item.event+`"`)
		require.Contains(t, events, `"name":"`+item.name+`"`)
		if item.event == "result" {
			require.Contains(t, events, `"ok":true`)
			require.Greater(t, strings.Count(events, `"type":"delta"`), 1)
		} else {
			require.NotContains(t, events, `"type":"tool"`)
		}
	}
}
