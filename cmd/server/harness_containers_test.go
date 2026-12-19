package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/stretchr/testify/require"
)

func containerGoal() harness.Request {
	return harness.Request{
		Containers: []string{"alpine:3.20"}, ProfileID: "cautious", Provider: "ollama", Model: "local-chat",
		Goal: "Create a data file, then compute the sum.", ReviewSteps: true,
		Mode: "execute", EnvironmentID: "env", MaxActivities: 3, MaxSteps: 3, TimeoutMinutes: 2,
	}
}

func TestHarnessContainerPermissionsAndPresets(t *testing.T) {
	api := newHarnessTestAPI(t, t.TempDir(), "")
	var capabilities struct{ SupportsContainers, SupportsReviewSteps, SupportsCommandEdits bool }
	api.call(t, "GET", "harnesses/", nil, 200, &capabilities)
	require.True(t, capabilities.SupportsContainers && capabilities.SupportsReviewSteps && capabilities.SupportsCommandEdits)
	r := containerGoal()
	r.ReviewSteps = false
	api.call(t, "POST", "harnesses/", r, 422, nil)
	r.Mode = "compose"
	r.EnvironmentID = ""
	p := harness.PresetInput{Name: "From scratch", Request: r}
	var saved harness.Preset
	api.call(t, "POST", "harness-presets/", p, 201, &saved)
	require.Empty(t, saved.Request.WorkflowID)
	require.Empty(t, saved.Request.Activities)
	require.Equal(t, r.Containers, saved.Request.Containers)
	p.Request.WorkflowID = "builtin.demo"
	api.call(t, "POST", "harness-presets/", p, 422, nil)
}

func TestHarnessFromContainersToNativeWorkflow(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") != "alpine:3.20" {
		t.Skip("requires Docker and alpine:3.20")
	}
	for _, mode := range []string{"compose", "simulate", "execute"} {
		t.Run(mode, func(t *testing.T) {
			api := newHarnessTestAPI(t, t.TempDir(), mode)
			var calls atomic.Int32
			api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || r.Header.Get("Authorization") != "" {
					t.Error("invalid model transport")
				}
				var result harness.Decision
				switch calls.Add(1) {
				case 1:
					result = harness.Decision{Reason: "Not allowed", Actions: []harness.Action{{Name: "write", Image: "busybox:latest", Command: "exit 1"}}}
				case 2:
					result = harness.Decision{Reason: "Produce the data", Actions: []harness.Action{{Name: "write_file", Image: "alpine:3.20", Command: "echo wrong > numbers"}}}
				case 3:
					requireNotSent := []byte("reviewer-edit")
					if bytes.Contains(body, requireNotSent) {
						t.Error("private edit leaked into the prompt")
					}
					result = harness.Decision{Reason: "Sum the file", Done: true,
						Actions: []harness.Action{{Name: "sum", Image: "alpine:3.20", DependsOn: []string{"write-file"},
							Command: "test $(awk '{s+=$1} END {print s}' numbers) = 18 && echo AKOFLOW_METRIC count=18"}}}
				default:
					http.Error(w, "extra model call", 500)
					return
				}
				raw, _ := json.Marshal(result)
				fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, raw)
			})
			r := containerGoal()
			r.Mode = mode
			if mode == "compose" {
				r.EnvironmentID = ""
			}
			path := api.start(t, r)
			p := waitHarnessProposal(t, api, path, 1)
			require.True(t, p.Proposal.Editable)
			require.Empty(t, p.WorkflowID)
			require.Equal(t, "alpine:3.20", p.Proposal.Activities[0].Image)
			approval := harness.Approval{Index: 1, Edits: []harness.CommandEdit{{Name: "other", Command: "exit 1"}}}
			api.call(t, "POST", path+"approve/", approval, 422, nil)
			cmd := "printf '%s\\n' 4 6 8 > numbers # reviewer-edit"
			approval.Edits[0] = harness.CommandEdit{Name: "write-file", Command: cmd}
			api.call(t, "POST", path+"approve/", approval, 200, nil)
			p = waitHarnessProposal(t, api, path, 2)
			require.Equal(t, cmd, p.Steps[0].Activities[0].Command)
			require.Equal(t, "echo wrong > numbers", p.Steps[0].Activities[0].ProposedCommand)
			require.Equal(t, []string{"write-file"}, p.Proposal.Activities[0].DependsOn)
			api.call(t, "POST", path+"approve/", approval, 409, nil)
			api.call(t, "POST", path+"approve/", harness.Approval{Index: 2}, 200, nil)
			run := api.await(t, path, "completed")
			require.Equal(t, int32(3), calls.Load())
			require.NotEmpty(t, run.WorkflowID)
			require.Len(t, run.Steps, 2)
			require.NotEqual(t, run.Steps[0].VersionID, run.Steps[1].VersionID)
			if mode == "execute" {
				require.Contains(t, run.Steps[1].Observation, "count=18")
			}
			if mode != "compose" {
				require.NotEmpty(t, run.Steps[1].PlanID)
				require.NotEmpty(t, run.Steps[1].ExecutionID)
			} else {
				require.Empty(t, run.Steps[1].ExecutionID)
			}
		})
	}
}
