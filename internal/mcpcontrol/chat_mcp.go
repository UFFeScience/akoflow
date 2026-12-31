package mcpcontrol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/mcpbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A chat uses the existing MCP server through the SDK. No client credential
// is minted or written to the Desktop, and no external server is started.
func (m *Manager) runChat(ctx context.Context, t *turn, approved *chatCall, enabled bool) error {
	if enabled {
		if err := t.status("Connecting to AkôFlow MCP"); err != nil {
			return err
		}
		pending, err := m.useMCP(ctx, t, approved)
		if err != nil || pending {
			return err
		}
	}
	if err := t.status("Writing response"); err != nil {
		return err
	}
	err := t.answer(ctx, answerPrompt, t.prompt(enabled), func(value string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return t.send(chatEvent{"type": "delta", "text": value})
	})
	if err != nil {
		return err
	}
	return t.status("Response complete")
}

func (m *Manager) useMCP(ctx context.Context, t *turn, approved *chatCall) (bool, error) {
	bridge, err := mcpbridge.New(mcpbridge.Options{
		APIURL: m.options.APIURL, APIToken: m.options.APIToken, ClientID: "desktop-chat",
		Permissions: mcpbridge.Write, Audit: m.options.Audit, StateDirectory: filepath.Join(m.options.Directory, "sessions", "desktop-chat"),
	})
	if err != nil {
		return false, errors.New("MCP is unavailable. Check the daemon settings.")
	}
	defer bridge.Close()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server, err := bridge.Server().Connect(ctx, serverTransport, nil)
	if err != nil {
		return false, errors.New("MCP connection failed")
	}
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "akoflow-desktop-chat", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		return false, errors.New("MCP handshake failed")
	}
	defer session.Close()
	if approved != nil {
		return false, t.invoke(ctx, session, *approved)
	}
	for _, op := range mcpbridge.Catalog() {
		if mcpbridge.Write.Allows(op.Permission()) {
			t.operations = append(t.operations, op)
		}
	}
	if err := t.status(fmt.Sprintf("MCP connected · %d operations", len(t.operations))); err != nil {
		return false, err
	}
	seen := map[string]bool{}
	for round := 0; round < 4; round++ {
		call, more, err := t.choose(ctx)
		if err != nil || call.Name == "" {
			return false, err
		}
		op, ok := t.operation(call.Name)
		if !ok {
			return false, errors.New("The requested MCP tool is unavailable to chat")
		}
		if err := m.arguments(ctx, t, op, &call); err != nil {
			return false, err
		}
		if reviewRequired(op) {
			return true, m.review(ctx, t, call)
		}
		key, _ := json.Marshal(call)
		if seen[string(key)] {
			break
		}
		seen[string(key)] = true
		if err := t.invoke(ctx, session, call); err != nil {
			return false, err
		}
		if !more && t.results[len(t.results)-1]["ok"] == true {
			break
		}
	}
	return false, nil
}

func reviewRequired(op mcpbridge.Operation) bool {
	switch op.Name {
	case "get_execution", "get_execution_activity", "get_user_preferences", "export_archive_instance", "export_console_session_log", "stream_build_output",
		"stream_download", "list_console_commands", "get_execution_logs", "get_cloud_provisioning_log", "support_observations", "query_provenance_sql":
		return true
	}
	return op.Permission() != mcpbridge.Read
}

func (t *turn) operation(name string) (mcpbridge.Operation, bool) {
	for _, op := range t.operations {
		if op.Name == name {
			return op, true
		}
	}
	return mcpbridge.Operation{}, false
}

func (m *Manager) prepareCall(t *turn, op mcpbridge.Operation, call *chatCall) error {
	if call.Arguments == nil {
		call.Arguments = map[string]any{}
	}
	for key := range call.Arguments {
		switch key {
		case "path", "query", "body":
		default:
			return errors.New("MCP arguments must use path, query or body")
		}
	}
	if op.Name == "start_harness" {
		body, ok := call.Arguments["body"].(map[string]any)
		if !ok {
			return errors.New("Specify a Harness goal, allowed containers and execution mode")
		}
		if err := t.prepareHarness(body); err != nil {
			return err
		}
	}
	if op.Permission() != mcpbridge.Read {
		call.Arguments["requestId"] = randomValue(16)
	}
	data, _ := json.Marshal(call.Arguments)
	safe, err := mcpbridge.RedactJSON(data, m.options.APIToken)
	if err != nil || !bytes.Equal(safe, data) || len(data) > 32768 {
		return errors.New("Use credential references and concise MCP arguments. Secrets cannot be submitted in chat.")
	}
	return nil
}

func (t *turn) invoke(ctx context.Context, session *mcp.ClientSession, call chatCall) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.send(chatEvent{"type": "tool", "name": call.Name, "arguments": call.Arguments}); err != nil {
		return err
	}
	started := time.Now()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: call.Name, Arguments: call.Arguments})
	event := chatEvent{"type": "result", "name": call.Name, "ok": false, "summary": "MCP request failed. Check the parameters and connection.", "durationMs": time.Since(started).Milliseconds()}
	if err == nil && result != nil {
		event["ok"] = !result.IsError
		event["summary"] = toolSummary(call.Name, result)
		if !result.IsError {
			if href := toolLink(call, result); href != "" {
				event["href"] = href
			}
		}
	}
	t.results = append(t.results, event)
	return t.send(event)
}

func toolLink(call chatCall, result *mcp.CallToolResult) string {
	if href := map[string]string{
		"list_workflows": "/workflows", "list_harnesses": "/harnesses", "list_environments": "/environments", "list_executions": "/executions",
		"list_resources": "/resources", "list_artifacts": "/artifacts", "list_plans": "/plans", "list_planning_sessions": "/planning-sessions",
	}[call.Name]; href != "" {
		return href
	}
	root := map[string]string{
		"get_harness": "harnesses", "start_harness": "harnesses", "get_workflow": "workflows",
		"create_workflow": "workflows", "get_environment": "environments", "get_resource": "resources",
		"get_execution": "executions", "create_execution": "executions", "get_plan": "plans", "get_artifact": "artifacts",
	}[call.Name]
	envelope, _ := result.StructuredContent.(map[string]any)
	data, _ := envelope["data"].(map[string]any)
	id, _ := data["id"].(string)
	switch call.Name {
	case "create_execution":
		id, _ = data["aggregateId"].(string)
	case "get_execution":
		args, _ := call.Arguments["path"].(map[string]any)
		id, _ = args["runId"].(string)
	}
	if root == "" || id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\?#%") {
		return ""
	}
	return "/" + root + "/" + url.PathEscape(id)
}

func summarizeData(value any, depth int) any {
	if depth >= 4 {
		return "…"
	}
	switch v := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			switch key {
			case "raw", "yaml", "script", "sourceCode", "command", "commands", "environmentVariables", "env", "configuration", "definition", "workflowDefinition", "logsContent":
				continue
			}
			out[key] = summarizeData(item, depth+1)
		}
		return out
	case []any:
		items := make([]any, 0, min(len(v), 12))
		for _, item := range v[:min(len(v), 12)] {
			items = append(items, summarizeData(item, depth+1))
		}
		if len(v) > len(items) {
			return map[string]any{"count": len(v), "first": items}
		}
		return items
	case string:
		return clip(v, 640)
	}
	return value
}

func clip(value string, n int) string {
	if len(value) <= n {
		return value
	}
	rs := []rune(value)
	if len(rs) <= n {
		return value
	}
	return string(rs[:n]) + "…"
}
