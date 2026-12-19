package workflow_engine_api_handler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/stretchr/testify/require"
)

func TestHarnessToolsUseOnlyGrantedImages(t *testing.T) {
	const python = "docker.io/library/python:3.13-slim"
	const shared = "ghcr.io/mlflow/mlflow:v3.18.2"
	require.Empty(t, harnessTools(nil))
	require.Empty(t, harnessTools([]string{
		"not an image", "example.com/library/python:3.13-slim", "python:3.12-slim",
		"ubuntu:24.04@sha256:" + strings.Repeat("a", 64),
	}))
	tools := harnessTools([]string{shared, "bash:5.2", python, "python:3.13-slim"})
	require.Equal(t, []harness.Tool{
		{Name: "python", Title: "Python", Image: python},
		{Name: "mlflow", Title: "MLflow", Image: shared},
		{Name: "scikit-learn", Title: "scikit-learn", Image: shared},
		{Name: "numpy", Title: "NumPy", Image: shared},
	}, tools)
	data, err := json.Marshal(tools[0])
	require.NoError(t, err)
	require.JSONEq(t, `{"name":"python","title":"Python","image":"docker.io/library/python:3.13-slim"}`, string(data))
}

func TestGeneratedScriptKeepsReviewedCommandAndUsesTheChosenToolLimits(t *testing.T) {
	var presets []struct {
		Activity requests.WorkflowActivity `json:"activity"`
	}
	require.NoError(t, json.Unmarshal(activityPresets, &presets))
	require.NotEmpty(t, presets)
	for _, preset := range presets {
		a := preset.Activity
		t.Run(a.Name, func(t *testing.T) {
			node := harness.Activity{
				Name: "summarize", Tool: a.Name, Image: a.Image,
				Command: "printf '%s' reviewed", ProposedCommand: "echo rejected",
			}
			if a.Name == "python" {
				node.Image = "index.docker.io/library/python:3.13-slim"
			}
			expected := requests.WorkflowActivity{
				Name: node.Name, Image: node.Image, Run: node.Command,
				CPULimit: a.CPULimit, MemoryLimit: a.MemoryLimit,
				Metadata: map[string]any{"activityPreset": a.Name, "isolatedActivity": true},
			}
			got := generatedScript(node)
			require.Equal(t, expected, got)
			got.Metadata["activityPreset"] = "edited"
			require.Equal(t, expected, generatedScript(node))
		})
	}
}

func TestGeneratedScriptWithoutMatchingToolUsesNativeDefaults(t *testing.T) {
	for _, tool := range []string{"", "unknown", "pytorch", "scikit-learn"} {
		node := harness.Activity{Name: "python", Tool: tool, Image: "python:3.13-slim", Command: "echo reviewed"}
		require.Equal(t, requests.WorkflowActivity{
			Name: node.Name, Image: node.Image, Run: node.Command,
			CPULimit: "1", MemoryLimit: "256Mi",
			Metadata: map[string]any{"isolatedActivity": true},
		}, generatedScript(node), "requested tool %q", tool)
	}
}
