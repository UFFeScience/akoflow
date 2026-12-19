package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/mcpbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func revisionModel(t *testing.T, api harnessTestAPI, calls *atomic.Int32, release <-chan struct{}) {
	t.Helper()
	api.connectModel(t, func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(raw), "PRIVATE_REVIEW_EDIT") {
			t.Error("reviewer edit reached model")
		}
		activity := harness.Action{Name: "prepare", Image: "alpine:3.20", Command: "echo original > numbers"}
		switch calls.Add(1) {
		case 1:
		case 2:
			for _, key := range []string{"previousProposal", "echo original", "use printf"} {
				if !strings.Contains(string(raw), key) {
					t.Errorf("missing %s in revision", key)
				}
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Second):
				t.Error("revise blocked on the model")
			}
			activity.Command = "printf 42 > numbers"
		case 3, 4:
			if calls.Load() == 3 && strings.Contains(string(raw), "previousProposal") {
				t.Error("previous step revision leaked")
			}
			activity.Name, activity.Command, activity.DependsOn = "total", "cat numbers", []string{"prepare"}
		default:
			t.Error("unexpected inference")
			http.Error(w, "unexpected inference", 500)
			return
		}
		reply, _ := json.Marshal(harness.Decision{Reason: "prepare or read", Actions: []harness.Action{activity}})
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, reply)
	})
}

func TestHarnessRevisionBeforeNativePersistence(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" {
		t.Skip("requires Docker for the Harness worker")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "")
	var calls atomic.Int32
	release := make(chan struct{})
	revisionModel(t, api, &calls, release)
	req := containerGoal()
	req.Mode, req.EnvironmentID = "compose", ""
	path := api.start(t, req)
	first := waitHarnessProposal(t, api, path, 1)
	require.Equal(t, 1, first.Proposal.Revision)
	change := harness.RevisionRequest{Index: 1, Revision: 1, Feedback: "use printf"}
	api.call(t, "POST", path+"revise/", harness.RevisionRequest{Index: 1, Revision: 1, Finish: true}, 409, nil)
	var pending harness.Run
	api.call(t, "POST", path+"revise/", change, 202, &pending)
	require.Equal(t, "running", pending.Status)
	require.Nil(t, pending.Proposal)
	require.Empty(t, pending.Steps)
	api.call(t, "POST", path+"revise/", change, 409, nil)
	api.call(t, "POST", path+"approve/", harness.Approval{Index: 1}, 409, nil)
	close(release)
	revised := waitHarnessProposal(t, api, path, 1)
	require.Equal(t, 2, revised.Proposal.Revision)
	require.Equal(t, change.Feedback, revised.Proposal.Feedback)
	require.Equal(t, "printf 42 > numbers", revised.Proposal.Activities[0].Command)
	var versions int
	require.NoError(t, api.app.database.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM workflow_versions").Scan(&versions))
	require.Zero(t, versions)
	api.call(t, "POST", path+"approve/", harness.Approval{Index: 1}, 409, nil)
	api.call(t, "POST", path+"approve/", harness.Approval{Index: 1, Revision: 1}, 409, nil)
	edited := "printf 42 > numbers # PRIVATE_REVIEW_EDIT" + strings.Repeat("x", 1500)
	approval := harness.Approval{Index: 1, Revision: 2, Edits: []harness.CommandEdit{{Name: "prepare", Command: edited}}}
	api.call(t, "POST", path+"approve/", approval, 200, nil)
	second := waitHarnessProposal(t, api, path, 2)
	require.Equal(t, 1, second.Proposal.Revision)
	require.Empty(t, second.Proposal.Feedback)
	require.Equal(t, edited, second.Steps[0].Activities[0].Command)
	require.Equal(t, change.Feedback, second.Steps[0].Feedback)
	require.Equal(t, 2, second.Steps[0].Revision)
	testMCPRevisionReplay(t, api, path, first.ID)
	api.call(t, "POST", path+"revise/", harness.RevisionRequest{Index: 2, Revision: 1, Finish: true}, 409, nil)
	api.call(t, "POST", path+"revise/", harness.RevisionRequest{Index: 2, Revision: 2, Finish: true}, 202, nil)
	final := api.await(t, path, "completed")
	require.Equal(t, second.Steps, final.Steps)
	require.Contains(t, final.Summary, "Finished by the reviewer")
	require.Equal(t, int32(4), calls.Load())
	require.NoError(t, api.app.database.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM workflow_versions").Scan(&versions))
	require.Equal(t, 1, versions)
}

func testMCPRevisionReplay(t *testing.T, api harnessTestAPI, path, id string) {
	t.Helper()
	s := harnessMCPSession(t, api, mcpbridge.Write)
	input := &mcp.CallToolParams{Name: "revise_harness_step", Arguments: map[string]any{
		"requestId": "revision-2", "path": map[string]string{"runId": id},
		"body": harness.RevisionRequest{Index: 2, Revision: 1, Feedback: "read previous output"},
	}}
	for range 2 {
		result, err := s.CallTool(t.Context(), input)
		require.NoError(t, err)
		require.False(t, result.IsError, "%s", result.Content[0].(*mcp.TextContent).Text)
		run := waitHarnessProposal(t, api, path, 2)
		require.Equal(t, 2, run.Proposal.Revision)
		require.Equal(t, "read previous output", run.Proposal.Feedback)
	}
}

func TestHarnessRevisionAPIValidation(t *testing.T) {
	api := newHarnessTestAPI(t, t.TempDir(), "")
	var capabilities struct{ SupportsStepRevision bool }
	api.call(t, "GET", "harnesses/", nil, 200, &capabilities)
	require.True(t, capabilities.SupportsStepRevision)
	path := "harnesses/unknown/revise/"
	api.call(t, "POST", path, map[string]any{"index": 1, "revision": 1, "edits": []any{}}, 400, nil)
	api.call(t, "POST", path, map[string]any{"index": 1, "revision": 1, "containers": []string{"other"}}, 400, nil)
	api.call(t, "POST", path, harness.RevisionRequest{Index: 1, Feedback: "missing revision"}, 422, nil)
	api.call(t, "POST", path, harness.RevisionRequest{Index: 1, Revision: 1, Finish: true, Feedback: "both"}, 422, nil)
	api.call(t, "POST", path, harness.RevisionRequest{Index: 1, Revision: 1, Feedback: "update"}, 409, nil)
}
