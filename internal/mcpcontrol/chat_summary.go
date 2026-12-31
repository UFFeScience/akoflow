package mcpcontrol

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func toolSummary(name string, result *mcp.CallToolResult) string {
	if envelope, ok := result.StructuredContent.(map[string]any); ok {
		if data, ok := envelope["data"]; ok {
			if record, ok := data.(map[string]any); ok && !result.IsError && (name == "get_harness" || name == "start_harness" || name == "approve_harness_step" || name == "revise_harness_step") {
				return harnessSummary(record)
			}
			if !result.IsError && strings.HasPrefix(name, "list_") {
				if records, ok := listRecords(data); ok {
					return summarizeList(name, records)
				}
			}
			compact := summarizeData(data, 0)
			body, _ := json.Marshal(compact)
			if len(body) > 4400 {
				return "Partial result (truncated): " + clip(string(body), 4200)
			}
			return string(body)
		}
		if envelope["downloadId"] != nil {
			return "Large or binary result. Inspect the resource in AkôFlow."
		}
	}
	for _, item := range result.Content {
		if text, ok := item.(*mcp.TextContent); ok {
			return clip(text.Text, 2000)
		}
	}
	return "No content returned"
}

func listRecords(value any) ([]any, bool) {
	if items, ok := value.([]any); ok {
		return items, true
	}
	if record, ok := value.(map[string]any); ok {
		for _, field := range []string{"items", "runs", "providers", "models"} {
			if records, ok := record[field].([]any); ok {
				return records, true
			}
		}
	}
	return nil, false
}

// Keep list results useful for subsequent ID lookups without including the
// full workflow graph, artifact metadata or embedded log/command text.
func summarizeList(name string, records []any) string {
	rows := make([]any, 0, min(len(records), 100))
	remaining := 6300
	keys := []string{"id", "name", "status", "goal", "provider", "model", "mode", "connected", "createdAt", "type", "versionId", "workflowId", "environmentId"}
	if name == "list_workflows" {
		keys = []string{"id", "name"}
	}
	for _, record := range records {
		var row any
		if item, ok := record.(map[string]any); ok {
			fields := map[string]any{}
			for _, k := range keys {
				if v, ok := item[k]; ok {
					fields[k] = summarizeData(v, 2)
				}
			}
			if len(fields) > 0 {
				row = fields
			}
		}
		if row == nil {
			row = summarizeData(record, 1)
		}
		payload, _ := json.Marshal(row)
		remaining -= len(payload)
		if remaining < 0 || len(rows) >= 100 {
			break
		}
		rows = append(rows, row)
	}
	summary := map[string]any{"count": len(records), "items": rows, "truncated": len(records) > len(rows)}
	data, _ := json.Marshal(summary)
	return string(data)
}

// Show actual names and edges rather than relying on the model's narrative.
// Keep raw commands, evidence and environment configuration out of chat.
func harnessSummary(data map[string]any) string {
	out := selectedFields(data, "id", "status", "workflowId", "summary", "error", "blockedReason")
	request, _ := data["request"].(map[string]any)
	out["request"] = selectedFields(request, "goal", "mode", "containers", "provider", "model", "environmentId")
	steps, _ := data["steps"].([]any)
	out["stepCount"] = len(steps)
	batch := make([]any, 0, min(len(steps), 8))
	remaining := 5000
	for i := len(steps) - 1; i >= 0; i-- {
		step, _ := steps[i].(map[string]any)
		item := harnessStepSummary(step)
		encoded, _ := json.Marshal(item)
		remaining -= len(encoded)
		if len(batch) == 8 || remaining < 0 && len(batch) > 0 {
			break
		}
		batch = append(batch, item)
	}
	slices.Reverse(batch)
	out["steps"] = batch
	out["truncated"] = len(batch) < len(steps)
	if proposal, ok := data["proposal"].(map[string]any); ok {
		out["pendingProposal"] = harnessStepSummary(proposal)
	}
	body, _ := json.Marshal(out)
	if len(body) > 10500 {
		return "Partial result (truncated): " + clip(string(body), 8000)
	}
	return string(body)
}

func harnessStepSummary(step map[string]any) map[string]any {
	out := selectedFields(step, "index", "revision", "status", "versionId", "executionId", "estimatedSeconds", "assessment", "goalMet", "observation")
	activities, _ := step["activities"].([]any)
	items := make([]any, 0, len(activities))
	for _, raw := range activities {
		a, _ := raw.(map[string]any)
		items = append(items, selectedFields(a, "name", "image", "dependsOn", "status"))
	}
	out["activities"] = items
	return out
}

func selectedFields(data map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, key := range keys {
		if v, ok := data[key]; ok {
			out[key] = summarizeData(v, 1)
		}
	}
	return out
}
