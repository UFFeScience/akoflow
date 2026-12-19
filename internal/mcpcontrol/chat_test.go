package mcpcontrol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type exampleChat struct {
	choices []string
	prompts []string
	changed bool
}

func (p *exampleChat) BindConversation(_ context.Context, provider, model string) (
	func(context.Context, string, string) (string, error),
	func(context.Context, string, string, func(string) error) error, func() error, error) {
	if provider != "ollama" || model != "example" {
		return nil, nil, nil, errors.New("inactive model")
	}
	decide := func(ctx context.Context, system, prompt string) (string, error) {
		p.prompts = append(p.prompts, prompt)
		if len(p.choices) == 0 {
			return "", errors.New("unexpected inference")
		}
		result := p.choices[0]
		p.choices = p.choices[1:]
		return result, nil
	}
	stream := func(ctx context.Context, system, prompt string, emit func(string) error) error {
		p.prompts = append(p.prompts, prompt)
		if err := emit("Olá "); err != nil {
			return err
		}
		return emit("mundo!")
	}
	account := func() error {
		if p.changed {
			return errors.New("account changed")
		}
		return nil
	}
	return decide, stream, account, nil
}

func newChatManager(t *testing.T, provider ChatProvider, daemon http.HandlerFunc) *Manager {
	t.Helper()
	srv := httptest.NewServer(daemon)
	t.Cleanup(srv.Close)
	m, err := New(Options{
		Chat: provider, InitiallyEnabled: true, Directory: t.TempDir(), APIURL: srv.URL + "/akoflow-api", APIToken: "server-private",
		ChatInstance: func(_ context.Context, id string) bool { return id == "one" },
	})
	require.NoError(t, err)
	t.Cleanup(m.Close)
	return m
}

func chatInput() chatRequest {
	return chatRequest{InstanceID: "one", Provider: "ollama", Model: "example", Path: "/workflows", Messages: []chatMessage{{Role: "user", Content: "List the workflows"}}}
}

const chatPath = "/akoflow-api/mcp/chat/"

func requestChat(t *testing.T, m *Manager, method, path string, body any, status int) string {
	t.Helper()
	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	m.ControlHandler().ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	if status == 200 && path == chatPath {
		require.Equal(t, "application/x-ndjson", w.Header().Get("Content-Type"))
		require.True(t, w.Flushed)
	}
	return w.Body.String()
}

func eventsOf(t *testing.T, raw string) []chatEvent {
	t.Helper()
	var events []chatEvent
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		var e chatEvent
		require.NoError(t, json.Unmarshal([]byte(line), &e))
		events = append(events, e)
	}
	return events
}

func TestChatSDKAndStream(t *testing.T) {
	p := &exampleChat{choices: []string{
		`{"tool":"list_workflows","arguments":{"view":"all"},"more":true}`,
		`{"tool":"get_workflow","arguments":{"workflowId":"delta"}}`,
	}}
	m := newChatManager(t, p, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer server-private" || r.Header.Get("X-Akoflow-Client") != "mcp/akoflow-desktop-chat" {
			t.Error("missing private MCP identity")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.RequestURI() {
		case "/akoflow-api/workflow-definitions/?view=catalog":
			io.WriteString(w, `[{"id":"delta","name":"Delta","password":"private","definition":"hidden"}]`)
		case "/akoflow-api/workflow-definitions/delta/":
			io.WriteString(w, `{"id":"delta","name":"Delta","token":"secret-123"}`)
		default:
			t.Error("unexpected dispatch", r.URL)
		}
	})
	req := chatInput()
	raw := requestChat(t, m, "POST", chatPath, req, 200)
	for _, secret := range []string{"server-private", "secret-123", "hidden", "private"} {
		require.NotContains(t, raw, secret)
	}
	require.Contains(t, raw, "/workflows/delta")
	var order []any
	for _, e := range eventsOf(t, raw) {
		if e["type"] != "status" {
			order = append(order, e["type"])
		}
	}
	require.Equal(t, []any{"tool", "result", "tool", "result", "delta", "delta", "done"}, order)
	require.Contains(t, p.prompts[1], "Delta")
	require.Contains(t, p.prompts[2], "get_workflow")
	require.NotContains(t, p.prompts[2], "secret-123")
	require.Empty(t, m.clients)
}

func TestChatWriteReviewUsesPinnedAccountAndExactArgumentsOnce(t *testing.T) {
	const plan = `{"tool":"start_harness","arguments":{"body":{"goal":"Write 42","mode":"execute","containers":["alpine:3.20"],"environmentId":"local","provider":"unknown","model":"wrong","autonomous":true}}}`
	p := &exampleChat{choices: []string{plan, plan, plan}}
	var calls atomic.Int32
	m := newChatManager(t, p, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		data, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/akoflow-api/harnesses/" || r.Header.Get("X-Request-Id") == "" || !bytes.Contains(data, []byte(`"reviewSteps":true`)) {
			t.Error("unexpected dispatch")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"run-1","status":"running"}`)
	})
	req := chatInput()
	propose := func() string {
		raw := requestChat(t, m, "POST", chatPath, req, 200)
		require.NotContains(t, raw, `"type":"tool"`)
		require.Contains(t, raw, `"model":"example"`)
		require.Contains(t, raw, `"autonomous":false`)
		require.Contains(t, raw, `"goalLoop":true`)
		events := eventsOf(t, raw)
		for _, e := range events {
			if e["type"] == "approval" {
				return e["id"].(string)
			}
		}
		t.Fatal("missing approval")
		return ""
	}
	refused := propose()
	requestChat(t, m, "POST", chatPath, chatRequest{DeclineID: refused}, 200)
	req.ApprovalID = refused
	requestChat(t, m, "POST", chatPath, req, 409)
	req.ApprovalID = ""
	id := propose()
	changed := req
	changed.ApprovalID = id
	changed.Path = "/artifacts"
	requestChat(t, m, "POST", chatPath, changed, 409)
	require.Zero(t, calls.Load())
	req.ApprovalID = id
	require.Contains(t, requestChat(t, m, "POST", chatPath, req, 200), "/harnesses/run-1")
	requestChat(t, m, "POST", chatPath, req, 409)
	req.ApprovalID = ""
	req.ApprovalID = propose()
	p.changed = true
	require.Contains(t, requestChat(t, m, "POST", chatPath, req, 200), "account changed")
	require.Equal(t, int32(1), calls.Load())
}

func TestChatPermissionsAndDisable(t *testing.T) {
	p := &exampleChat{choices: []string{
		`{"tool":"factory_reset"}`, `{"tool":"factory_reset"}`, `{"tool":"get_execution","arguments":{"path":{"runId":"abc"},"query":{"view":"logs"}}}`,
	}}
	m := newChatManager(t, p, func(http.ResponseWriter, *http.Request) { t.Error("unexpected dispatch") })
	req := chatInput()
	require.Contains(t, requestChat(t, m, "POST", chatPath, req, 200), `"type":"error"`)
	result := requestChat(t, m, "POST", chatPath, req, 200)
	require.Contains(t, result, `"type":"approval"`)
	ctx, finish, _, _, err := m.startChat(t.Context(), req)
	require.NoError(t, err)
	defer finish()
	requestChat(t, m, "PUT", "/akoflow-api/mcp/settings/", map[string]bool{"enabled": false}, 200)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("MCP disconnect did not cancel the active turn")
	}
	require.Empty(t, m.chat.pending)
	require.Contains(t, requestChat(t, m, "POST", chatPath, req, 200), `"type":"delta"`)
	require.Contains(t, p.prompts[len(p.prompts)-1], `"mcpEnabled":false`)
	req.Messages[0].Role = "system"
	requestChat(t, m, "POST", chatPath, req, 422)
	req.Messages[0] = chatMessage{Role: "user", Content: "api_key=unsafe"}
	requestChat(t, m, "POST", chatPath, req, 422)
	req.InstanceID = "two"
	requestChat(t, m, "POST", chatPath, req, 409)
}

func TestChatHistoryRevisionInstanceAndReset(t *testing.T) {
	m := newChatManager(t, &exampleChat{}, func(http.ResponseWriter, *http.Request) { t.Error("unexpected dispatch") })
	path := chatPath + "sessions/one/"
	requestChat(t, m, "GET", chatPath+"sessions/two/", nil, 409)
	update := chatArchive{Revision: "empty", Sessions: []transcript{{ID: "one", Title: "Demo", Messages: []transcriptMessage{
		{chatMessage: chatMessage{Role: "user", Content: "api_token=hide-me"}},
		{chatMessage: chatMessage{Role: "assistant", Content: "Ok"}, Events: []chatEvent{{"type": "approval", "id": "temporary"}}},
	}}}}
	requestChat(t, m, "PUT", path, update, 422)
	update.Sessions[0].Messages[1].Events = nil
	requestChat(t, m, "PUT", path, update, 200)
	requestChat(t, m, "PUT", path, update, 409)
	saved := requestChat(t, m, "GET", path, nil, 200)
	require.Contains(t, saved, "Demo")
	require.Contains(t, saved, "[REDACTED]")
	require.NotContains(t, saved, "hide-me")
	require.NoError(t, ScheduleReset(m.options.Directory))
	restored, err := New(m.options)
	require.NoError(t, err)
	defer restored.Close()
	require.NotContains(t, requestChat(t, restored, "GET", path, nil, 200), "Demo")
}

func TestChatHarnessSummaryPreservesActivityGraphWithoutScripts(t *testing.T) {
	const source = `{"id":"run","steps":[{"index":1,"activities":[{"name":"save","command":"hidden"},{"name":"read","dependsOn":["save"]}]}],"proposal":{"index":2,"activities":[{"name":"review"}]}}`
	var data map[string]any
	require.NoError(t, json.Unmarshal([]byte(source), &data))
	summary := harnessSummary(data)
	require.NotContains(t, summary, "hidden")
	require.Contains(t, summary, `"dependsOn":["save"]`)
	require.Contains(t, summary, `"pendingProposal"`)
	require.Contains(t, summary, `"name":"read"`)
}
