package workflow_engine_api_handler

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/operationerror"
)

const (
	maxEvidenceActivities = 8
	maxEvidenceFiles      = 4
	maxEvidenceFileBytes  = 256 << 10
	maxEvidenceBytes      = 8 << 10
)

// Only the opt-in execution loop requests these samples. Evidence is best effort:
// missing files or logs must never turn a completed execution into a failure.
func (h *Handler) harnessEvidence(ctx context.Context, result HarnessBatchResult, step *harness.Step) []harness.Evidence {
	if ctx.Err() != nil || step == nil || result.RunID == "" || step.ExecutionID != result.RunID || step.VersionID == "" ||
		result.WorkflowID == "" || result.WorkflowID != step.WorkflowID || h.executions == nil || h.workflows == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	run, err := h.executions.FindRun(ctx, result.RunID)
	if err != nil || run == nil || run.ID != result.RunID || run.Mode != domain.ExecutionModeReal ||
		run.WorkflowVersionID != step.VersionID || run.WorkflowID != result.WorkflowID ||
		(run.Status != domain.ExecutionRunCompleted && run.Status != domain.ExecutionRunFailed) {
		return nil
	}
	version, err := h.workflows.FindVersion(ctx, step.VersionID)
	if err != nil || version == nil || version.ID != step.VersionID || version.WorkflowID != result.WorkflowID {
		return nil
	}
	names := make(map[string]string, len(version.Activities))
	for _, a := range version.Activities {
		names[a.ID] = a.Name
	}
	tasks := evidenceTasks(*run, result.Tasks, names)
	if len(tasks) == 0 {
		return nil
	}
	handles, err := h.processHandles(ctx, run.ID)
	if err != nil {
		handles = nil
	}
	workspaces := make(map[string]domain.ActivityWorkspace)
	if store, ok := h.executions.(WorkspaceQuery); ok {
		items, err := store.ListWorkspaces(ctx, run.ID)
		if err == nil {
			for _, ws := range items {
				if ws.RunID == run.ID && ws.State == domain.WorkspaceSealed && ws.SealedAt != nil && ws.LastError == "" {
					workspaces[ws.ActivityID] = ws
				}
			}
		}
	}
	var samples []harness.Evidence
	remaining := maxEvidenceBytes - 2
	for _, task := range tasks {
		if len(samples) >= maxEvidenceActivities || ctx.Err() != nil {
			break
		}
		item := harness.Evidence{
			Name:    evidenceText(names[task.ActivityID], 128, false),
			Status:  string(task.Status),
			Seconds: task.RuntimeSeconds,
		}
		if item.Seconds < 0 || math.IsNaN(item.Seconds) || math.IsInf(item.Seconds, 0) {
			item.Seconds = 0
		}
		if task.Status == domain.TaskCompleted || task.Status == domain.TaskFailed {
			item.Log = evidenceLog(task, handles)
			if ws, ok := workspaces[task.ActivityID]; ok {
				item.Files = evidenceFiles(ctx, ws)
			}
		}
		encoded, _ := json.Marshal(item)
		if len(encoded)+1 > remaining {
			item.Files = nil
			encoded, _ = json.Marshal(item)
		}
		if len(encoded)+1 > remaining {
			item.Log = ""
			encoded, _ = json.Marshal(item)
		}
		if len(encoded)+1 > remaining {
			break
		}
		remaining -= len(encoded) + 1
		samples = append(samples, item)
	}
	return samples
}

func evidenceTasks(run domain.ExecutionRun, all []domain.TaskExecution, names map[string]string) []domain.TaskExecution {
	var tasks []domain.TaskExecution
	for _, task := range all {
		if task.ExecutionRunID == run.ID && names[task.ActivityID] != "" {
			tasks = append(tasks, task)
		}
	}
	tasks = latestTaskAttempts(tasks)
	// In a large batch a failed task and the final outputs matter more than
	// early iterations, even when those consume the entire sample budget.
	if len(tasks) > maxEvidenceActivities || run.Status == domain.ExecutionRunFailed {
		slices.SortStableFunc(tasks, func(a, b domain.TaskExecution) int {
			if (a.Status == domain.TaskFailed) != (b.Status == domain.TaskFailed) {
				if a.Status == domain.TaskFailed {
					return -1
				}
				return 1
			}
			return cmp.Compare(b.FinishedAt, a.FinishedAt)
		})
	}
	return tasks
}

func evidenceLog(task domain.TaskExecution, handles []domain.ActivityHandle) string {
	for _, handle := range handles {
		if handle.RunID != task.ExecutionRunID || handle.ActivityID != task.ActivityID ||
			handle.StartedAt != task.StartedAt || string(handle.Status) != string(task.Status) {
			continue
		}
		if handle.Log != "" {
			return evidenceText(handle.Log, 640, true)
		}
	}
	return ""
}

var privateEvidenceFile = regexp.MustCompile(`(?i)(?:api[-_]?key|private[-_]?key|access[-_]?key|password|passwd|credential|secret|token|id_rsa|id_ed25519|\.(?:key|pem|p12|pfx|env|kubeconfig)$)`)

func safeEvidencePath(name string) bool {
	if len(name) > 180 || !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, `\:`) ||
		privateEvidenceFile.MatchString(name) || evidenceToken.MatchString(name) || strings.Count(name, "/") > 8 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	return strings.IndexFunc(name, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune("-_./ ()", r))
	}) < 0
}

func evidenceFiles(ctx context.Context, ws domain.ActivityWorkspace) []harness.EvidenceFile {
	var root *os.Root
	if ws.Driver == "local" && len(ws.Manifest.Outputs) > 0 {
		root = evidenceWorkspaceRoot(ws)
		if root == nil {
			return nil
		}
		defer root.Close()
	}
	var files []harness.EvidenceFile
	for i, entry := range ws.Manifest.Outputs {
		if len(files) == maxEvidenceFiles || i >= 64 || ctx.Err() != nil {
			break
		}
		if !safeEvidencePath(entry.Path) || entry.SizeBytes < 0 {
			continue
		}
		file := harness.EvidenceFile{Name: entry.Path, Bytes: entry.SizeBytes}
		if root != nil {
			preview, ok := evidenceLocalPreview(root, entry)
			if !ok {
				continue
			}
			file.Preview = preview
		}
		files = append(files, file)
	}
	return files
}

// Never use model text, an artifact URI or a recorded host path as an open
// target. Anchor lookups under the daemon's own local workspace hierarchy.
func evidenceWorkspaceRoot(ws domain.ActivityWorkspace) *os.Root {
	base := os.Getenv("AKOFLOW_LOCAL_WORKSPACE_ROOT")
	if base == "" {
		base = filepath.Join(os.TempDir(), "akoflow", "workspace")
	}
	for _, id := range []string{ws.RunID, ws.ActivityID} {
		if id == "." || !fs.ValidPath(id) || strings.ContainsAny(id, `/\:`) {
			return nil
		}
	}
	if ws.ObservationPath != filepath.Join(base, "runs", ws.RunID, ws.ActivityID) {
		return nil
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil
	}
	for _, dir := range []string{"runs", ws.RunID, ws.ActivityID} {
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() {
			root.Close()
			return nil
		}
		child, err := root.OpenRoot(dir)
		root.Close()
		if err != nil {
			return nil
		}
		opened, err := child.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			child.Close()
			return nil
		}
		root = child
	}
	return root
}

func evidenceLocalPreview(root *os.Root, entry domain.WorkspaceEntry) (string, bool) {
	name := filepath.FromSlash(entry.Path)
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil || !info.IsDir() {
			return "", false
		}
	}
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.SizeBytes {
		return "", false
	}
	if entry.SizeBytes == 0 || entry.SizeBytes > maxEvidenceFileBytes || entry.Digest == "" {
		return "", true
	}
	f, err := root.Open(name)
	if err != nil {
		return "", false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, entry.SizeBytes+1))
	if err != nil || int64(len(data)) != entry.SizeBytes {
		return "", false
	}
	sum := sha256.Sum256(data)
	if entry.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
		return "", false
	}
	if !utf8.Valid(data) || bytes.IndexFunc(data, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) >= 0 {
		return "", true
	}
	return evidenceText(string(data), 320, false), true
}

var evidenceANSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
var evidenceToken = regexp.MustCompile(`(?i)\b(?:gh[pousr]_|github_pat_|sk-|xox[baprs]-|AKIA|ASIA|AIza|eyJ)[a-z0-9_./+=-]{8,}`)
var evidenceHeader = regexp.MustCompile(`(?im)(?:^|[ ,;{])["']?(?:(?:set-)?cookie|authorization|proxy-authorization|(?:aws_)?access[_-]?key(?:_id)?|passphrase|session[_-]?id)["']?\s*[:=][^\n]*`)
var evidenceOption = regexp.MustCompile(`(?i)--(?:api[-_]?key|token|password|passwd|secret|credential)\s+[^\n]*`)

func evidenceText(raw string, limit int, tail bool) string {
	const window = 4096
	if len(raw) > window {
		if tail {
			raw = raw[len(raw)-window:]
		} else {
			raw = raw[:window]
		}
	}
	raw = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == utf8.RuneError:
			return -1
		default:
			return r
		}
	}, evidenceANSI.ReplaceAllString(raw, ""))
	if strings.Contains(raw, "PRIVATE KEY-----") {
		return "[REDACTED PRIVATE KEY]"
	}
	raw = evidenceHeader.ReplaceAllString(raw, " [REDACTED]")
	raw = evidenceOption.ReplaceAllString(raw, "[REDACTED]")
	clean := strings.TrimSpace(evidenceToken.ReplaceAllString(operationerror.Sanitize(raw), "[REDACTED]"))
	if len(clean) > limit {
		if tail {
			clean = clean[len(clean)-limit:]
		} else {
			clean = clean[:limit]
		}
	}
	return strings.ToValidUTF8(clean, "")
}
