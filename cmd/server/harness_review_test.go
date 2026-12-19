package main

import (
	"os"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/mcpbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func waitHarnessProposal(t *testing.T, api harnessTestAPI, path string, index int) harness.Run {
	t.Helper()
	for limit := time.Now().Add(90 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		var run harness.Run
		api.call(t, "GET", path, nil, 200, &run)
		require.Equal(t, "running", run.Status, run.Error)
		if run.Proposal != nil {
			require.Equal(t, index, run.Proposal.Index)
			require.Equal(t, "pending", run.Proposal.Status)
			require.Len(t, run.Steps, index-1)
			require.NotEmpty(t, run.Proposal.Reason)
			require.Empty(t, run.Proposal.VersionID)
			require.Empty(t, run.Proposal.ExecutionID)
			return run
		}
		require.True(t, time.Now().Before(limit), "no proposal for %s", path)
	}
}

func TestHarnessReviewBeforeEachNativeSubmission(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") != "alpine:3.20" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE=alpine:3.20 to run reviewed native batches in Docker")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "execute")
	request := harnessDemo()
	request.ReviewSteps = true
	path := api.start(t, request)
	var proposals []*harness.Step
	for i, size := range []int{1, 2, 1} {
		r := waitHarnessProposal(t, api, path, i+1)
		require.Len(t, r.Proposal.Activities, size)
		proposals = append(proposals, r.Proposal)
		for _, table := range []string{"workflow_versions", "execution_runs", "schedule_plans"} {
			var count int
			require.NoError(t, api.app.database.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&count))
			require.Equal(t, i, count, table)
		}
		api.call(t, "POST", path+"approve/", harness.Approval{Index: i + 2}, 409, nil)
		api.call(t, "POST", path+"approve/", map[string]any{"index": i + 1, "mode": "compose"}, 400, nil)
		var accepted harness.Run
		approval := harness.Approval{Index: i + 1}
		api.call(t, "POST", path+"approve/", approval, 200, &accepted)
		require.Len(t, accepted.Steps, i+1)
		require.NotNil(t, accepted.Steps[i].ApprovedAt)
		require.Nil(t, accepted.Proposal)
		api.call(t, "POST", path+"approve/", approval, 409, nil)
	}
	run := api.await(t, path, "completed")
	require.Len(t, run.Steps, 3)
	require.Nil(t, run.Proposal)
	for i, step := range run.Steps {
		require.Equal(t, proposals[i].Activities, step.Activities)
		require.NotEmpty(t, step.VersionID)
		require.NotEmpty(t, step.ExecutionID)
		require.Equal(t, "completed", step.Status)
	}
	require.Contains(t, run.Steps[2].Observation, "score=0.86")
}

func TestHarnessReviewMCPReplayAndCancellation(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE=alpine:3.20 to test MCP approvals in Docker")
	}
	api := newHarnessTestAPI(t, t.TempDir(), "")
	s := harnessMCPSession(t, api, mcpbridge.Write)
	req := harnessDemo()
	req.Mode, req.EnvironmentID, req.ReviewSteps = "compose", "", true
	path := api.start(t, req)
	first := waitHarnessProposal(t, api, path, 1)
	approve := func() {
		t.Helper()
		result, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "approve_harness_step", Arguments: map[string]any{
			"requestId": "approve-once", "path": map[string]string{"runId": first.ID}, "body": harness.Approval{Index: 1},
		}})
		require.NoError(t, err)
		require.False(t, result.IsError, "%s", result.Content[0].(*mcp.TextContent).Text)
	}
	approve()
	second := waitHarnessProposal(t, api, path, 2)
	approve()
	afterReplay := waitHarnessProposal(t, api, path, 2)
	require.Equal(t, second.Proposal, afterReplay.Proposal)
	api.call(t, "POST", path+"cancel/", nil, 200, nil)
	cancelled := api.await(t, path, "cancelled")
	require.Nil(t, cancelled.Proposal)
	require.Len(t, cancelled.Steps, 1)
	require.NotEmpty(t, cancelled.Steps[0].VersionID)
	api.call(t, "POST", path+"approve/", harness.Approval{Index: 2}, 409, nil)
}
