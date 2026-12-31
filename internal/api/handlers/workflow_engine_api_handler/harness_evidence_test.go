package workflow_engine_api_handler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func evidenceEntry(name, data string) domain.WorkspaceEntry {
	return domain.WorkspaceEntry{
		Path: name, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(data))), SizeBytes: int64(len(data)),
	}
}

func TestHarnessEvidenceUsesCurrentPhysicalAttemptAndSealedOutputs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_ROOT", root)
	dir := filepath.Join(root, "runs", "run", "abc")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "output"), 0700))
	const content = "row,value\n1,42\napi_key=confidential\n"
	file := evidenceEntry("output/results.csv", content)
	require.NoError(t, os.WriteFile(filepath.Join(dir, file.Path), []byte(content), 0600))
	now := time.Now()
	ws := domain.ActivityWorkspace{
		RunID: "run", ActivityID: "abc", Driver: "local", ObservationPath: dir,
		State: domain.WorkspaceSealed, SealedAt: &now, Manifest: domain.WorkspaceManifest{
			Inputs:  []domain.WorkspaceEntry{evidenceEntry("input", "private input")},
			Outputs: []domain.WorkspaceEntry{file},
		},
	}
	run := &domain.ExecutionRun{ID: "run", Status: domain.ExecutionRunCompleted, Mode: domain.ExecutionModeReal, WorkflowID: "wf", WorkflowVersionID: "wf-v1"}
	store := &harnessExecutionStub{
		executionQueryStub: executionQueryStub{run: run, handles: []domain.ActivityHandle{
			{RunID: "other", ActivityID: "abc", Status: domain.HandleCompleted, StartedAt: 3, Log: "other run"},
			{RunID: "run", ActivityID: "abc", Status: domain.HandleCompleted, StartedAt: 1, Log: "older attempt"},
			{RunID: "run", ActivityID: "old", Status: domain.HandleCompleted, StartedAt: 3, Log: "older activity"},
			{RunID: "run", ActivityID: "abc", Status: domain.HandleCompleted, StartedAt: 3, Log: "\x1b[32mready\x1b[0m\x00\nBearer hidden"},
		}},
		workspaces: []domain.ActivityWorkspace{ws},
	}
	h := Handler{executions: store, workflows: harnessHistoricalVersions{version: domain.WorkflowVersion{
		ID: "wf-v1", WorkflowID: "wf", Activities: []domain.Activity{{ID: "abc", Name: "trial-001-i1"}, {ID: "old", Name: "seed"}},
	}}}
	step := &harness.Step{WorkflowID: "wf", VersionID: "wf-v1", ExecutionID: "run"}
	batch := HarnessBatchResult{RunID: "run", WorkflowID: "wf", Tasks: []domain.TaskExecution{
		{ExecutionRunID: "run", ActivityID: "abc", Attempt: 1, StartedAt: 1, Status: domain.TaskCompleted},
		{ExecutionRunID: "run", ActivityID: "abc", Attempt: 2, StartedAt: 3, Status: domain.TaskCompleted, RuntimeSeconds: 0.75},
		{ExecutionRunID: "other", ActivityID: "abc", Attempt: 3, StartedAt: 3, Status: domain.TaskCompleted},
		{ExecutionRunID: "run", ActivityID: "missing", Status: domain.TaskCompleted},
	}}
	samples := h.harnessEvidence(t.Context(), batch, step)
	require.Equal(t, []harness.Evidence{{
		Name: "trial-001-i1", Status: "completed", Seconds: 0.75, Log: "ready\nBearer [REDACTED]",
		Files: []harness.EvidenceFile{{Name: file.Path, Bytes: file.SizeBytes, Preview: "row,value\n1,42\napi_key=[REDACTED]"}},
	}}, samples)

	store.workspaces[0].RunID = "other"
	require.Empty(t, h.harnessEvidence(t.Context(), batch, step)[0].Files)
	store.workspaces[0].RunID = "run"
	store.workspaces[0].State = domain.WorkspaceActive
	require.Empty(t, h.harnessEvidence(t.Context(), batch, step)[0].Files)

	run.Status = domain.ExecutionRunFailed
	batch.Tasks[1].Status = domain.TaskFailed
	store.handles[3].Status, store.handles[3].Log = domain.HandleFailed, "bad input"
	observed := h.harnessEvidence(t.Context(), batch, step)
	require.Equal(t, "bad input", observed[0].Log)
	require.Equal(t, "failed", observed[0].Status)
	run.Mode = domain.ExecutionModeSimulation
	require.Empty(t, h.harnessEvidence(t.Context(), batch, step))
	run.Mode = domain.ExecutionModeReal
	step.VersionID = "other-v1"
	require.Empty(t, h.harnessEvidence(t.Context(), batch, step))
}

func TestHarnessEvidenceRejectsLinksTraversalAndChangedFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_ROOT", root)
	dir := filepath.Join(root, "runs", "run", "a")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "folder"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "folder", "file"), []byte("data"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "image"), []byte("a\x00b"), 0600))
	require.NoError(t, os.Symlink("folder", filepath.Join(dir, "alias")))
	require.NoError(t, os.Symlink("folder/file", filepath.Join(dir, "link")))
	ws := domain.ActivityWorkspace{RunID: "run", ActivityID: "a", Driver: "local", ObservationPath: dir}
	for _, path := range []string{"", "../other", "/etc/passwd", "a//b", "a\\b", "x\nlog", "a/.env", ".ssh/config", "id_rsa", "creds.pem", "token.txt", "api_key.json", "sk-do-not-share.csv"} {
		require.False(t, safeEvidencePath(path), path)
	}
	ws.Manifest.Outputs = []domain.WorkspaceEntry{
		evidenceEntry("alias/file", "data"), evidenceEntry("link", "data"),
		evidenceEntry("folder/file", "fake"), evidenceEntry("image", "a\x00b"),
	}
	require.Equal(t, []harness.EvidenceFile{{Name: "image", Bytes: 3}}, evidenceFiles(t.Context(), ws))
	large := strings.Repeat("x", maxEvidenceFileBytes+1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "large.txt"), []byte(large), 0600))
	ws.Manifest.Outputs = []domain.WorkspaceEntry{evidenceEntry("large.txt", large)}
	require.Equal(t, []harness.EvidenceFile{{Name: "large.txt", Bytes: int64(len(large))}}, evidenceFiles(t.Context(), ws))
	ws.ObservationPath = filepath.Join(root, "runs", "other", "a")
	require.Empty(t, evidenceFiles(t.Context(), ws))
	ws.Driver, ws.Manifest.Outputs = "ssh", []domain.WorkspaceEntry{evidenceEntry("folder/file", "data")}
	require.Equal(t, []harness.EvidenceFile{{Name: "folder/file", Bytes: 4}}, evidenceFiles(t.Context(), ws))
}

func TestHarnessEvidenceLimitsAndRedaction(t *testing.T) {
	text := strings.Repeat("ç", 3107) + "\nfinished"
	tail := evidenceText(text, 100, true)
	require.True(t, utf8.ValidString(tail))
	require.LessOrEqual(t, len(tail), 100)
	require.True(t, strings.HasSuffix(tail, "finished"))
	preview := evidenceText("start\n"+text, 100, false)
	require.True(t, utf8.ValidString(preview))
	require.LessOrEqual(t, len(preview), 100)
	require.True(t, strings.HasPrefix(preview, "start"))
	for _, line := range []string{
		"Cookie: session=do-not-share", "AWS_ACCESS_KEY_ID=do-not-share", "--api-key do-not-share", "authorization: do-not-share",
		"password=do-not-share", "https://user:do-not-share@host", "Authorization: Bearer do-not-share",
		"-----BEGIN PRIVATE KEY-----\ndo-not-share", "sk-do-not-share", "ghp_do-not-share", "to\u200bken=do-not-share",
	} {
		require.NotContains(t, evidenceText(line, 640, true), "do-not-share")
	}

	run := &domain.ExecutionRun{ID: "run", Status: domain.ExecutionRunCompleted, Mode: domain.ExecutionModeReal, WorkflowID: "workflow", WorkflowVersionID: "v1"}
	store := &harnessExecutionStub{executionQueryStub: executionQueryStub{run: run}}
	version := domain.WorkflowVersion{ID: "v1", WorkflowID: "workflow"}
	step := &harness.Step{WorkflowID: "workflow", VersionID: "v1", ExecutionID: "run"}
	result := HarnessBatchResult{RunID: "run", WorkflowID: "workflow"}
	for i := range 30 {
		id := fmt.Sprintf("task-%02d", i)
		version.Activities = append(version.Activities, domain.Activity{ID: id, Name: id})
		result.Tasks = append(result.Tasks, domain.TaskExecution{ExecutionRunID: run.ID, ActivityID: id, Status: domain.TaskCompleted, FinishedAt: float64(i)})
		store.handles = append(store.handles, domain.ActivityHandle{RunID: run.ID, ActivityID: id, Status: domain.HandleCompleted, Log: strings.Repeat("<", 2000)})
	}
	h := Handler{executions: store, workflows: harnessHistoricalVersions{version: version}}
	items := h.harnessEvidence(t.Context(), result, step)
	require.NotEmpty(t, items)
	require.Equal(t, "task-29", items[0].Name)
	require.LessOrEqual(t, len(items), maxEvidenceActivities)
	data, err := json.Marshal(items)
	require.NoError(t, err)
	require.LessOrEqual(t, len(data), maxEvidenceBytes)
	run.Status = domain.ExecutionRunFailed
	result.Tasks[0].Status = domain.TaskFailed
	require.Equal(t, "task-00", h.harnessEvidence(t.Context(), result, step)[0].Name)
}
