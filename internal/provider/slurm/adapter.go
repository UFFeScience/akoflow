package slurm

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	runtimecommon "github.com/UFFeScience/akoflow/internal/provider"
)

type Adapter struct {
	executor             runtimecommon.CommandExecutor
	partition            string
	scriptDirectory      string
	submitFromStdin      bool
	eligibleNodeFallback bool
	directMu             sync.RWMutex
	directResults        map[string]directResult
	directCancels        map[string]context.CancelFunc
}

type directResult struct {
	output     string
	err        error
	finishedAt float64
}

type Config struct {
	Partition       string
	ScriptDirectory string
	// SubmitFromStdin is required for an SSH-backed adapter: the audit copy of
	// the script stays with the engine while sbatch receives its contents on the
	// remote login node's stdin.
	SubmitFromStdin bool
	// EligibleNodeFallback is opt-in and keeps the original node's feature set.
	EligibleNodeFallback bool
}

func New(executor runtimecommon.CommandExecutor, partition string) *Adapter {
	return NewWithConfig(executor, Config{Partition: partition, ScriptDirectory: "storage/slurm/scripts"})
}

func NewWithConfig(executor runtimecommon.CommandExecutor, config Config) *Adapter {
	return &Adapter{executor: executor, partition: config.Partition,
		scriptDirectory: config.ScriptDirectory, submitFromStdin: config.SubmitFromStdin, eligibleNodeFallback: config.EligibleNodeFallback,
		directResults: make(map[string]directResult), directCancels: make(map[string]context.CancelFunc)}
}

func (*Adapter) Modes() []domain.ExecutionMode {
	return []domain.ExecutionMode{domain.ExecutionModeReal}
}

func (a *Adapter) Start(ctx context.Context, execution domain.ActivityExecutionContext) (domain.ActivityHandle, error) {
	if execution.Activity.Isolated() {
		return domain.ActivityHandle{}, fmt.Errorf("isolated activities require a Docker runtime with network isolation")
	}
	if err := validateSlurmPrerequisites(execution.Activity); err != nil {
		return domain.ActivityHandle{}, err
	}
	if execution.Resource.ExecutionTarget == domain.ExecutionTargetDirect {
		if err := validatePreparation(execution); err != nil {
			return domain.ActivityHandle{}, err
		}
		return a.startDirect(ctx, execution)
	}
	if a.executor == nil {
		return domain.ActivityHandle{}, fmt.Errorf("slurm command executor is required")
	}
	partition, node := slurmPlacement(a.partition, execution.Resource)
	activity := execution.Activity
	activity = withBatchWorkspace(execution, activity)
	plannedNode := node
	fallbackFeatures := ""
	fallbackExcluded := ""
	if a.eligibleNodeFallback && node != "" {
		var err error
		node, fallbackFeatures, fallbackExcluded, err = a.eligibleNodes(ctx, partition, node, execution.Resource)
		if err != nil {
			return domain.ActivityHandle{}, err
		}
	}
	script, err := batchScript(execution.Run.ID, activity, partition, node)
	if err != nil {
		return domain.ActivityHandle{}, err
	}
	// Bind reconciliation to this exact run/activity/attempt, never an activity
	// name shared by another run. The bounded hash also fits Slurm name limits.
	jobName := fmt.Sprintf("akoflow-%x", sha256.Sum256([]byte(execution.HandleID())))
	script = strings.Replace(script, "#SBATCH --job-name="+shellToken("akoflow-"+activity.ID), "#SBATCH --job-name="+jobName, 1)
	if a.eligibleNodeFallback && plannedNode != "" {
		script, err = a.applyEligibleNodeGuard(ctx, execution, activity, script, plannedNode, node, partition, fallbackFeatures, fallbackExcluded)
		if err != nil {
			return domain.ActivityHandle{}, err
		}
	}
	scriptPath, err := a.saveScript(execution.Run.ID, activity.ID, ".sbatch", script)
	if err != nil {
		return domain.ActivityHandle{}, err
	}
	arguments, input := []string{"--parsable", scriptPath}, []byte(nil)
	if a.submitFromStdin {
		arguments, input = []string{"--parsable"}, []byte(script)
	}
	// Re-check the materialization gate immediately before submission. The
	// workspace manifest is the authoritative proof that every required input
	// was verified; no job may cross the sbatch boundary without it.
	if err := validatePreparation(execution); err != nil {
		return domain.ActivityHandle{}, err
	}
	output, err := a.executor.Run(ctx, "sbatch", arguments, input)
	if err != nil {
		return domain.ActivityHandle{}, a.reconcileSubmission(ctx, jobName, err)
	}
	jobID, err := parseJobID(output)
	if err != nil {
		return domain.ActivityHandle{}, a.reconcileSubmission(ctx, jobName, err)
	}
	submittedAt := runtimecommon.UnixSeconds(time.Now())
	handle := domain.ActivityHandle{ID: runtimecommon.NewID("activity"), RunID: execution.Run.ID,
		ActivityID: activity.ID, ResourceID: execution.Resource.ID,
		RuntimeID: execution.RuntimeID, ExternalID: jobID,
		Status: domain.HandleStarting, StartedAt: submittedAt,
		Metadata: map[string]any{"executionTarget": string(domain.ExecutionTargetBatch), "scriptPath": scriptPath,
			"plannedNode": plannedNode, "eligibleNodes": node, "partition": partition, "eligibleNodeFallback": a.eligibleNodeFallback,
			"logPath":                   slurmLogPath(execution.Run.ID, activity.ID, jobID),
			"sentinelPath":              slurmSentinelPath(execution.Run.ID, activity.ID, jobID),
			"metricsPath":               slurmSentinelPath(execution.Run.ID, activity.ID, jobID) + ".metrics.tsv",
			domain.TimingSubmittedAt:    submittedAt,
			"artifactObservationDriver": "filesystem-diff", "artifactObservationRoot": activity.Command.WorkingDirectory}}
	prepareImageObservation(&handle, activity.Command)
	return handle, nil
}

func withBatchWorkspace(execution domain.ActivityExecutionContext, activity domain.Activity) domain.Activity {
	if activity.Command.WorkingDirectory == "" {
		activity.Command.WorkingDirectory = slurmArtifactRoot(execution.Run.ID, activity.ID)
		if root, _ := execution.Resource.Metadata["homeDirectory"].(string); filepath.IsAbs(root) {
			activity.Command.WorkingDirectory = filepath.Join(root, activity.Command.WorkingDirectory)
		}
	}
	return activity
}

func slurmPlacement(defaultPartition string, resource domain.Resource) (string, string) {
	partition, node := defaultPartition, ""
	if resource.Type == domain.ResourceHPCPartition && resource.ProviderID != "" {
		partition = resource.ProviderID
	}
	if resource.Type == domain.ResourceHPCMachine && resource.ProviderID != "" {
		node = resource.ProviderID
	}
	return partition, node
}

// An SSH failure does not prove sbatch failed remotely. Cancel only jobs whose
// exact attempt-bound name matches, using a fresh bounded context even when
// the workflow context was cancelled. Never resubmit an uncertain submission.
func (a *Adapter) reconcileSubmission(ctx context.Context, jobName string, cause error) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	jobs, err := a.matchingSubmissionJobs(cleanup, jobName)
	if err != nil {
		return uncertainSubmission(jobName, fmt.Errorf("submission outcome uncertain; reconciliation unavailable: %v; original: %w", err, cause))
	}
	if len(jobs) > 0 {
		if _, err := a.executor.Run(cleanup, "scancel", jobs, nil); err != nil {
			return uncertainSubmission(jobName, fmt.Errorf("submission outcome uncertain; cancellation failed: %v; original: %w", err, cause))
		}
		return uncertainSubmission(jobName, fmt.Errorf("submission failed; cancellation of %d exact-attempt jobs is not yet confirmed: %w", len(jobs), cause))
	}
	return fmt.Errorf("submission failed; exact-attempt reconciliation requested cancellation of %d jobs: %w", len(jobs), cause)
}

func validatePreparation(execution domain.ActivityExecutionContext) error {
	if execution.Preparation == nil {
		return nil
	}
	if err := execution.Preparation.Ready(); err != nil {
		return fmt.Errorf("activity %q is not ready for Slurm: %w", execution.Activity.ID, err)
	}
	return nil
}

func parseJobID(output []byte) (string, error) {
	lines := strings.Split(string(output), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" {
			continue
		}
		jobID := strings.Split(line, ";")[0]
		if _, err := strconv.ParseUint(jobID, 10, 64); err == nil {
			return jobID, nil
		}
	}
	return "", fmt.Errorf("invalid Slurm job id in output %q", strings.TrimSpace(string(output)))
}

func (a *Adapter) Inspect(ctx context.Context, handle domain.ActivityHandle) (domain.ActivityHandle, error) {
	if pending, _ := handle.Metadata[ports.RuntimeReconciliationPending].(bool); pending {
		handle.Status = domain.HandleStarting
		return handle, nil
	}
	if handle.Metadata["executionTarget"] == string(domain.ExecutionTargetDirect) {
		return a.inspectDirect(handle), nil
	}
	// Observation is read-only. A stuck accounting service or transport must
	// not hold the supervisor's entire inspection batch indefinitely.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	output, err := a.executor.Run(ctx, "sh", []string{"-s", "--",
		metadataString(handle, "logPath"), metadataString(handle, "metricsPath"),
		metadataString(handle, "sentinelPath"), handle.ExternalID}, []byte(slurmInspectionScript))
	if err != nil {
		if handle.Metadata == nil {
			handle.Metadata = make(map[string]any)
		}
		handle.Metadata["statusQueryWarning"] = "Slurm inspection unavailable: " + err.Error()
		return handle, nil
	}
	sections := inspectionSections(string(output))
	if len(sections) == 0 {
		// Compatibility for command executors and older tests that return the
		// accounting row directly.
		return applySlurmStatus(handle, string(output)), nil
	}
	delete(handle.Metadata, "runtimeWaitReason")
	if slurmControlState(sections["SCONTROL"]) == "PENDING" {
		for _, field := range strings.Fields(sections["SCONTROL"]) {
			if reason, found := strings.CutPrefix(field, "Reason="); found && reason != "" && reason != "None" {
				if handle.Metadata == nil {
					handle.Metadata = make(map[string]any)
				}
				handle.Metadata["runtimeWaitReason"] = reason
				break
			}
		}
	}
	handle.Log = sections["LOG"]
	applyMetricSamples(&handle, sections["METRICS"])
	if observed, found := applySentinelStatus(handle, sections["SENTINEL"]); found {
		return observed, nil
	}
	if accounting := strings.TrimSpace(sections["SACCT"]); accounting != "" {
		return applySlurmStatus(handle, accounting), nil
	}
	if queued := strings.TrimSpace(sections["SQUEUE"]); queued != "" {
		return applySlurmStatus(handle, queued), nil
	}
	if state := slurmControlState(sections["SCONTROL"]); state != "" {
		return applySlurmStatus(handle, state+"|"), nil
	}
	if handle.Metadata == nil {
		handle.Metadata = make(map[string]any)
	}
	handle.Metadata["statusQueryWarning"] = "job absent from sentinel, sacct, squeue and scontrol"
	return handle, nil
}

const slurmInspectionScript = `
encode_file() { [ -n "$2" ] && [ -f "$2" ] && base64 < "$2" | tr -d '\n'; }
encode_command() { shift; if command -v timeout >/dev/null 2>&1; then timeout 5 "$@" 2>/dev/null | base64 | tr -d '\n' || true; fi; }
printf 'LOG='; encode_file LOG "$1"; printf '\n'
printf 'METRICS='; encode_file METRICS "$2"; printf '\n'
printf 'SENTINEL='; encode_file SENTINEL "$3"; printf '\n'
if [ -f "$3" ] && grep -q '^publication_complete=1$' "$3" && grep -Eq '^state=(completed|failed)$' "$3"; then
    printf 'SACCT=\nSQUEUE=\nSCONTROL=\n'
    exit 0
fi
printf 'SACCT='; encode_command SACCT sacct -j "$4" --noheader --parsable2 --format=State,ExitCode; printf '\n'
printf 'SQUEUE='; encode_command SQUEUE squeue --noheader --jobs "$4" --format=%T; printf '\n'
printf 'SCONTROL='; encode_command SCONTROL scontrol show job "$4" --oneliner; printf '\n'
`

func metadataString(handle domain.ActivityHandle, key string) string {
	value, _ := handle.Metadata[key].(string)
	return value
}

func inspectionSections(payload string) map[string]string {
	result := make(map[string]string)
	for _, line := range strings.Split(payload, "\n") {
		key, encoded, found := strings.Cut(line, "=")
		if !found || (key != "LOG" && key != "METRICS" && key != "SENTINEL" && key != "SACCT" && key != "SQUEUE" && key != "SCONTROL") {
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err == nil {
			result[key] = string(decoded)
		}
	}
	return result
}

func (a *Adapter) sentinelStatus(ctx context.Context, handle domain.ActivityHandle) (domain.ActivityHandle, bool) {
	path, ok := handle.Metadata["sentinelPath"].(string)
	if !ok || path == "" {
		return handle, false
	}
	payload, err := a.executor.Run(ctx, "cat", []string{path}, nil)
	if err != nil {
		return handle, false
	}
	return applySentinelStatus(handle, string(payload))
}

func applySentinelStatus(handle domain.ActivityHandle, payload string) (domain.ActivityHandle, bool) {
	values := sentinelValues(payload)
	if startedAt, err := strconv.ParseFloat(values["started_at"], 64); err == nil && startedAt > 0 {
		handle.StartedAt = startedAt
	}
	if containerStartedAt, err := strconv.ParseFloat(values["container_started_at"], 64); err == nil && containerStartedAt > 0 {
		if handle.Metadata == nil {
			handle.Metadata = make(map[string]any)
		}
		handle.Metadata[domain.TimingContainerStartedAt] = containerStartedAt
	}
	if node := strings.TrimSpace(values["allocated_node"]); node != "" {
		if handle.Metadata == nil {
			handle.Metadata = make(map[string]any)
		}
		handle.Metadata["allocatedNode"] = node
		if cpus, err := strconv.ParseUint(values["node_allocated_cpus"], 10, 32); err == nil && cpus > 0 {
			handle.Metadata["slurmAllocatedCpu"] = cpus
		}
		if memory, err := strconv.ParseUint(values["node_allocated_memory_mib"], 10, 32); err == nil && memory > 0 {
			handle.Metadata["slurmAllocatedMemoryBytes"] = memory * (1 << 20)
		}
		if gpus, err := strconv.ParseUint(values["node_allocated_gpus"], 10, 16); err == nil {
			handle.Metadata["slurmAllocatedGpus"] = gpus
		}
		architecture := values["node_arch"]
		gpuCapacity, gpuErr := strconv.ParseUint(values["node_gpu_capacity"], 10, 16)
		runtimeVersion := values["container_runtime_version"]
		slurmVersion := values["slurm_version"]
		cpuModel := values["node_cpu_model"]
		osType, kernel := values["node_os"], values["node_kernel"]
		cpus, _ := strconv.ParseInt(values["node_cpus"], 10, 32)
		memory, _ := strconv.ParseInt(values["node_memory_kib"], 10, 53)
		if architecture != "" || cpuModel != "" || osType != "" || kernel != "" || cpus > 0 || memory > 0 {
			facts := map[string]any{
				"architecture": architecture, "cpuModel": cpuModel, "os": osType, "kernel": kernel,
				"cpuCores": cpus, "memoryBytes": memory * 1024, "version": runtimeVersion, "schedulerVersion": slurmVersion,
			}
			if gpuErr == nil {
				facts["gpuCapacity"] = gpuCapacity
			}
			handle.Metadata["slurmEnvironment"] = facts
		}
	}
	if started, _ := handle.Metadata[domain.TimingContainerStartedAt].(float64); started > 0 {
		confirmImageObservation(&handle)
	}
	switch values["state"] {
	case "running":
		handle.Status = domain.HandleRunning
	case "completed":
		handle.Status = domain.HandleCompleted
		handle.FinishedAt = sentinelFinishedAt(values)
	case "failed":
		handle.Status = domain.HandleFailed
		handle.FinishedAt = sentinelFinishedAt(values)
		handle.Failure = "Slurm job exited with code " + values["exit_code"]
	default:
		return handle, false
	}
	if code, err := strconv.Atoi(values["exit_code"]); err == nil {
		handle.ExitCode = &code
	}
	if handle.Status == domain.HandleCompleted || handle.Status == domain.HandleFailed {
		handle.Artifacts = slurmArtifacts(handle, values)
	}
	return handle, true
}

func sentinelFinishedAt(values map[string]string) float64 {
	if finishedAt, err := strconv.ParseFloat(values["finished_at"], 64); err == nil && finishedAt > 0 {
		return finishedAt
	}
	return runtimecommon.UnixSeconds(time.Now())
}

func slurmArtifacts(handle domain.ActivityHandle, values map[string]string) *domain.ArtifactManifest {
	root := values["artifact_root"]
	if root == "" {
		root, _ = handle.Metadata["artifactObservationRoot"].(string)
	}
	manifest := &domain.ArtifactManifest{SchemaVersion: 1, RunID: handle.RunID, ActivityID: handle.ActivityID,
		Attempt: 1, Runtime: handle.RuntimeID, Root: root, StartedAt: handle.StartedAt, FinishedAt: handle.FinishedAt,
		Files: make([]domain.ArtifactObservation, 0)}
	if handle.ExitCode != nil {
		manifest.ExitCode = *handle.ExitCode
	}
	manifest.InitialSnapshot = slurmSnapshotEntries(values, "initial.")
	manifest.FinalSnapshot = slurmSnapshotEntries(values, "final.")
	if len(manifest.InitialSnapshot) > 0 || len(manifest.FinalSnapshot) > 0 {
		populateSlurmArtifactDelta(manifest)
	}
	for key, value := range values {
		if !strings.HasPrefix(key, "artifact.") {
			continue
		}
		parts := strings.SplitN(value, "|", 3)
		if len(parts) != 3 {
			continue
		}
		path, err := base64.StdEncoding.DecodeString(parts[0])
		if err != nil {
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err != nil {
			continue
		}
		manifest.Files = append(manifest.Files, domain.ArtifactObservation{Path: string(path), Change: domain.ArtifactCreated, SizeBytes: size, Checksum: "sha256:" + strings.TrimSpace(parts[2])})
		manifest.Summary.CreatedFiles++
		manifest.Summary.OutputBytes += size
	}
	if len(manifest.FinalSnapshot) == 0 {
		manifest.Summary.FinalFiles = len(manifest.Files)
	}
	phase := "completed"
	if manifest.ExitCode != 0 {
		phase = "failed"
	}
	duration := handle.FinishedAt - handle.StartedAt
	if duration < 0 {
		duration = 0
	}
	manifest.Phases = []domain.LifecycleObservation{{Phase: "execution", Status: phase, StartedAt: handle.StartedAt, FinishedAt: handle.FinishedAt, DurationSeconds: duration}}
	return manifest
}

func slurmSnapshotEntries(values map[string]string, prefix string) []domain.ArtifactSnapshotEntry {
	entries := make([]domain.ArtifactSnapshotEntry, 0)
	for key, value := range values {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		parts := strings.SplitN(value, "|", 3)
		if len(parts) != 3 {
			continue
		}
		path, pathErr := base64.StdEncoding.DecodeString(parts[0])
		size, sizeErr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if pathErr != nil || sizeErr != nil {
			continue
		}
		entries = append(entries, domain.ArtifactSnapshotEntry{Path: string(path), SizeBytes: size,
			Checksum: "sha256:" + strings.TrimSpace(parts[2])})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries
}

func populateSlurmArtifactDelta(manifest *domain.ArtifactManifest) {
	initial := make(map[string]domain.ArtifactSnapshotEntry, len(manifest.InitialSnapshot))
	final := make(map[string]domain.ArtifactSnapshotEntry, len(manifest.FinalSnapshot))
	paths := make([]string, 0, len(manifest.InitialSnapshot)+len(manifest.FinalSnapshot))
	seen := make(map[string]bool)
	for _, entry := range manifest.InitialSnapshot {
		initial[entry.Path] = entry
		seen[entry.Path] = true
		paths = append(paths, entry.Path)
	}
	for _, entry := range manifest.FinalSnapshot {
		final[entry.Path] = entry
		if !seen[entry.Path] {
			paths = append(paths, entry.Path)
		}
	}
	sort.Strings(paths)
	manifest.Summary.InitialFiles = len(initial)
	manifest.Summary.FinalFiles = len(final)
	for _, path := range paths {
		before, hadBefore := initial[path]
		after, hasAfter := final[path]
		change := domain.ArtifactCreated
		switch {
		case !hadBefore:
			manifest.Summary.CreatedFiles++
		case !hasAfter:
			change = domain.ArtifactDeleted
			manifest.Summary.DeletedFiles++
			after = before
		case before.Checksum == after.Checksum && before.SizeBytes == after.SizeBytes:
			continue
		default:
			change = domain.ArtifactModified
			manifest.Summary.ModifiedFiles++
		}
		manifest.Files = append(manifest.Files, domain.ArtifactObservation{Path: path, Change: change,
			SizeBytes: after.SizeBytes, Checksum: after.Checksum})
		if change != domain.ArtifactDeleted {
			manifest.Summary.OutputBytes += after.SizeBytes
		}
	}
}

func (a *Adapter) fallbackStatus(ctx context.Context, handle domain.ActivityHandle, sacctErr error) (domain.ActivityHandle, error) {
	if output, err := a.executor.Run(ctx, "squeue", []string{"--noheader", "--jobs", handle.ExternalID, "--format=%T"}, nil); err == nil {
		if strings.TrimSpace(string(output)) != "" {
			return applySlurmStatus(handle, string(output)), nil
		}
	}
	if output, err := a.executor.Run(ctx, "scontrol", []string{"show", "job", handle.ExternalID, "--oneliner"}, nil); err == nil {
		if state := slurmControlState(string(output)); state != "" {
			return applySlurmStatus(handle, state+"|"), nil
		}
	}
	if handle.Metadata == nil {
		handle.Metadata = make(map[string]any)
	}
	// sacct depends on slurmdbd and may be unavailable while the scheduler is
	// healthy. Absence from squeue/scontrol is not proof that the job failed:
	// completed jobs can disappear from controller memory before accounting is
	// restored. Keep polling the AkôFlow sentinel instead of creating a false
	// terminal failure.
	handle.Metadata["statusQueryWarning"] = "sacct unavailable: " + sacctErr.Error()
	return handle, nil
}

func applySlurmStatus(handle domain.ActivityHandle, output string) domain.ActivityHandle {
	line := strings.TrimSpace(strings.Split(output, "\n")[0])
	fields := strings.Split(line, "|")
	if len(fields) == 0 || fields[0] == "" {
		return handle
	}
	state := strings.Split(fields[0], "+")[0]
	switch state {
	case "PENDING", "CONFIGURING":
		handle.Status = domain.HandleStarting
	case "RUNNING", "COMPLETING":
		handle.Status = domain.HandleRunning
	case "COMPLETED":
		handle.Status = domain.HandleCompleted
	case "CANCELLED":
		handle.Status = domain.HandleStopped
	default:
		handle.Status = domain.HandleFailed
		handle.Failure = "Slurm state: " + state
	}
	if len(fields) > 1 {
		codeText := strings.Split(fields[1], ":")[0]
		if code, parseErr := strconv.Atoi(codeText); parseErr == nil {
			handle.ExitCode = &code
		}
	}
	if handle.Status == domain.HandleCompleted || handle.Status == domain.HandleFailed || handle.Status == domain.HandleStopped {
		handle.FinishedAt = runtimecommon.UnixSeconds(time.Now())
	}
	return handle
}

func sentinelValues(payload string) map[string]string {
	values := make(map[string]string)
	for _, line := range strings.Split(payload, "\n") {
		key, value, found := strings.Cut(line, "=")
		if found {
			if key == "artifact" || key == "initial" || key == "final" {
				key = "artifact." + strconv.Itoa(len(values))
				if strings.HasPrefix(line, "initial=") {
					key = "initial." + strconv.Itoa(len(values))
				} else if strings.HasPrefix(line, "final=") {
					key = "final." + strconv.Itoa(len(values))
				}
			}
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return values
}

func slurmControlState(payload string) string {
	for _, field := range strings.Fields(payload) {
		if value, found := strings.CutPrefix(field, "JobState="); found {
			return value
		}
	}
	return ""
}

func (a *Adapter) Stop(ctx context.Context, handle domain.ActivityHandle) error {
	if pending, _ := handle.Metadata[ports.RuntimeReconciliationPending].(bool); pending {
		return a.stopUncertainSubmission(ctx, handle)
	}
	if handle.Metadata["executionTarget"] == string(domain.ExecutionTargetDirect) {
		a.directMu.Lock()
		cancel := a.directCancels[handle.ID]
		a.directMu.Unlock()
		if cancel == nil {
			return fmt.Errorf("direct activity %q is not running", handle.ID)
		}
		cancel()
		return nil
	}
	_, err := a.executor.Run(ctx, "scancel", []string{handle.ExternalID}, nil)
	return err
}

func (a *Adapter) startDirect(ctx context.Context, execution domain.ActivityExecutionContext) (domain.ActivityHandle, error) {
	if a.executor == nil {
		return domain.ActivityHandle{}, fmt.Errorf("slurm command executor is required")
	}
	activity := execution.Activity
	script, err := directScript(activity)
	if err != nil {
		return domain.ActivityHandle{}, err
	}
	scriptPath, err := a.saveScript(execution.Run.ID, activity.ID, ".sh", script)
	if err != nil {
		return domain.ActivityHandle{}, err
	}
	startedAt := runtimecommon.UnixSeconds(time.Now())
	handle := domain.ActivityHandle{ID: execution.HandleID(), RunID: execution.Run.ID,
		ActivityID: activity.ID, ResourceID: execution.Resource.ID, RuntimeID: execution.RuntimeID,
		Status: domain.HandleRunning, StartedAt: startedAt, Metadata: map[string]any{
			"executionTarget": string(domain.ExecutionTargetDirect), "slurmSubmission": "login-node",
			"scriptPath": scriptPath, domain.TimingSubmittedAt: startedAt,
		}}
	prepareImageObservation(&handle, activity.Command)
	runContext, cancel := context.WithCancel(ctx)
	a.directMu.Lock()
	a.directCancels[handle.ID] = cancel
	a.directMu.Unlock()
	go func() {
		output, runErr := a.executor.Run(runContext, "sh", []string{"-s"}, []byte(script))
		a.directMu.Lock()
		a.directResults[handle.ID] = directResult{output: string(output), err: runErr, finishedAt: runtimecommon.UnixSeconds(time.Now())}
		delete(a.directCancels, handle.ID)
		a.directMu.Unlock()
	}()
	return handle, nil
}

func (a *Adapter) inspectDirect(handle domain.ActivityHandle) domain.ActivityHandle {
	a.directMu.RLock()
	result, done := a.directResults[handle.ID]
	a.directMu.RUnlock()
	if !done {
		return handle
	}
	handle.Log = result.output
	handle.FinishedAt = result.finishedAt
	if result.err != nil {
		handle.Status = domain.HandleFailed
		handle.Failure = result.err.Error()
		return handle
	}
	handle.Status = domain.HandleCompleted
	confirmImageObservation(&handle)
	return handle
}

func (a *Adapter) saveScript(runID, activityID, extension, content string) (string, error) {
	if a.scriptDirectory == "" {
		return "", fmt.Errorf("slurm script directory is required")
	}
	directory := filepath.Join(a.scriptDirectory, shellToken(runID), shellToken(activityID))
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", fmt.Errorf("create Slurm script directory: %w", err)
	}
	path := filepath.Join(directory, fmt.Sprintf("%d%s", time.Now().UnixNano(), extension))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("save Slurm script: %w", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve Slurm script path: %w", err)
	}
	return abs, nil
}

func directScript(activity domain.Activity) (string, error) {
	if activity.Command.Entrypoint == "" {
		return "", fmt.Errorf("activity entrypoint is required")
	}
	var script strings.Builder
	script.WriteString("#!/bin/sh\nset -eu\n")
	if err := writeActivityCommand(&script, activity, "", ""); err != nil {
		return "", err
	}
	return script.String(), nil
}

func batchScript(runID string, activity domain.Activity, partition, node string) (string, error) {
	if activity.Command.Entrypoint == "" {
		return "", fmt.Errorf("activity entrypoint is required")
	}
	var script strings.Builder
	writeBatchDirectives(&script, runID, activity, partition, node)
	sentinelPrefix := slurmSentinelPrefix(runID, activity.ID)
	// Keep the sentinel in the submission directory. The activity command may
	// change into its workspace, and a relative sentinel path would otherwise
	// leave the initial `running` file behind while writing completion there.
	script.WriteString("sentinel_dir=$(pwd)\nsentinel=$(printf '%s/%s' \"$sentinel_dir\" ")
	script.WriteString(shellQuote(sentinelPrefix))
	script.WriteString(")\nsentinel=\"${sentinel}${SLURM_JOB_ID}.status\"\n")
	script.WriteString("artifact_root=")
	script.WriteString(shellQuote(activity.Command.WorkingDirectory))
	script.WriteString("\nmkdir -p \"$artifact_root\"\nartifact_root=$(cd \"$artifact_root\" && pwd -P)\n" +
		"container_start_directory=$(mktemp -d \"$artifact_root/.akoflow-container-start.XXXXXX\")\ncontainer_start_marker=\"$container_start_directory/started\"\n" +
		"artifact_before=$(mktemp)\nartifact_after=$(mktemp)\nseed_links=$(mktemp)\nseed_list=$(mktemp)\n")
	writeBatchObservationHelpers(&script)
	script.WriteString(`started_at=$(date +%s.%N)
allocated_node=${SLURMD_NODENAME:-$(hostname -s)}
container_epoch_anchor=$(date +%s.%N)
container_uptime_anchor=$(awk '{print $1}' /proc/uptime)
printf 'state=running\nstarted_at=%s\nallocated_node=%s\nartifact_root=%s\n' "$started_at" "$allocated_node" "$artifact_root" > "$sentinel"
write_node_facts >> "$sentinel"
`)
	if interval := activity.Command.Environment["AKOFLOW_METRIC_INTERVAL_SECONDS"]; interval != "" {
		script.WriteString("AKOFLOW_METRIC_INTERVAL_SECONDS=")
		script.WriteString(shellQuote(interval))
		script.WriteByte('\n')
	}
	script.WriteString(metricSamplerScript)
	// The activity runs with set -e, but sentinel publication must remain
	// best-effort even when final metric sampling or artifact inspection fails.
	// Capture the activity result first, then disable errexit inside the trap.
	script.WriteString("finish() { code=$?; set +e; state=completed; [ \"$code\" -eq 0 ] || state=failed; ")
	script.WriteString("[ -z \"$metric_pid\" ] || { kill \"$metric_pid\" 2>/dev/null || true; wait \"$metric_pid\" 2>/dev/null || true; }; ")
	script.WriteString("[ -z \"$metric_pid\" ] || sample_metrics; ")
	script.WriteString("container_started_at=0; if [ -f \"$container_start_marker\" ]; then container_uptime=$(cat \"$container_start_marker\"); ")
	script.WriteString("container_started_at=$(awk -v epoch=\"$container_epoch_anchor\" -v anchor=\"$container_uptime_anchor\" -v current=\"$container_uptime\" 'BEGIN { printf \"%.9f\", epoch + current - anchor }'); fi; rm -f -- \"$container_start_marker\"; rmdir -- \"$container_start_directory\"; ")
	script.WriteString("while IFS= read -r seed_link; do [ -L \"$seed_link\" ] && rm -f -- \"$seed_link\"; done < \"$seed_links\"; ")
	script.WriteString("snapshot_artifacts \"$artifact_after\" || true; ")
	script.WriteString("finished_at=$(date +%s.%N); { printf 'state=%s\\nexit_code=%s\\nstarted_at=%s\\nfinished_at=%s\\nallocated_node=%s\\ncontainer_started_at=%s\\nartifact_root=%s\\n' \"$state\" \"$code\" \"$started_at\" \"$finished_at\" \"$allocated_node\" \"$container_started_at\" \"$artifact_root\"; ")
	script.WriteString("write_node_facts; ")
	script.WriteString("while IFS= read -r entry; do printf 'initial=%s\\n' \"$entry\"; done < \"$artifact_before\"; ")
	script.WriteString("while IFS= read -r entry; do printf 'final=%s\\n' \"$entry\"; done < \"$artifact_after\"; ")
	// Publish the complete manifest atomically before readers skip accounting.
	script.WriteString("printf 'publication_complete=1\\n'; } > \"${sentinel}.publishing.$$\" && mv -f -- \"${sentinel}.publishing.$$\" \"$sentinel\"; ")
	script.WriteString("rm -f \"${sentinel}.publishing.$$\" \"$artifact_before\" \"$artifact_after\" \"$container_start_marker\" \"$seed_links\" \"$seed_list\"; exit \"$code\"; }\n")
	script.WriteString("trap finish EXIT\nset -eu\n")
	image, err := slurmExecutable(activity.Command)
	if err != nil {
		return "", err
	}
	if image != "" {
		writeSharedImageSeedPreparation(&script, image)
	}
	script.WriteString("snapshot_artifacts \"$artifact_before\"\n")
	if err := writeActivityCommand(&script, activity, "$container_start_marker", "$artifact_root"); err != nil {
		return "", err
	}
	return script.String(), nil
}

func writeBatchObservationHelpers(script *strings.Builder) {
	script.WriteString(`snapshot_artifacts() { destination=$1; : > "$destination"; find "$artifact_root" -type f -exec sh -c '
root=$1; destination=$2; shift 2
for file do
  relative=${file#"$root"/}; size=$(wc -c < "$file") || exit 1; checksum=$(sha256sum "$file" | awk "{print \$1}") || exit 1
  encoded=$(printf "%s" "$relative" | base64 | tr -d "\\n")
  printf "%s|%s|%s\\n" "$encoded" "$size" "$checksum" >> "$destination"
done
' snapshot "$artifact_root" "$destination" {} +; sort -o "$destination" "$destination"; }
`)
	script.WriteString(`node_arch=$(uname -m 2>/dev/null || true)
node_os=$(uname -s 2>/dev/null | tr "[:upper:]" "[:lower:]" || true)
node_kernel=$(uname -r 2>/dev/null || true)
node_cpus=$(getconf _NPROCESSORS_ONLN 2>/dev/null || true)
node_memory_kib=$(awk '/^MemTotal:/ { print $2; exit }' /proc/meminfo 2>/dev/null || true)
slurm_version=$(timeout 2s scontrol --version 2>/dev/null | awk '/^slurm(-wlm)? / { print $2; exit }' || true)
node_allocated_gpus=${SLURM_GPUS_ON_NODE:-}
node_gpu_capacity=
case "$node_allocated_gpus" in
  ""|0|*[!0-9]*) ;;
  *) node_gpu_capacity=$(timeout 2s scontrol show node "$allocated_node" -o 2>/dev/null | awk '
      {for (i=1;i<=NF;i++) if ($i ~ /^CfgTRES=/) {
        n=split($i,items,","); for (j=1;j<=n;j++) if (items[j] ~ /^gres\/gpu=[0-9]+$/) {sub(/^gres\/gpu=/,"",items[j]); print items[j]; exit}
      }}') ;;
esac

node_cpu_model=$(awk -F: '/^model name[[:space:]]*:/ { sub(/^[[:space:]]+/, "", $2); print $2; exit }' /proc/cpuinfo 2>/dev/null || true)
write_node_facts() {
  printf 'node_arch=%s\nnode_cpus=%s\nnode_memory_kib=%s\nnode_cpu_model=%s\nnode_os=%s\nnode_kernel=%s\nnode_allocated_cpus=%s\nnode_allocated_memory_mib=%s\nnode_allocated_gpus=%s\nnode_gpu_capacity=%s\ncontainer_runtime_version=%s\nslurm_version=%s\n' \
    "$node_arch" "$node_cpus" "$node_memory_kib" "$node_cpu_model" "$node_os" "$node_kernel" \
    "${SLURM_CPUS_ON_NODE:-}" "${SLURM_MEM_PER_NODE:-}" \
    "$node_allocated_gpus" "$node_gpu_capacity" "${container_runtime_version:-}" "$slurm_version"
}
`)
}

func writeSharedImageSeedPreparation(script *strings.Builder, image string) {
	script.WriteString("container_runtime=$(command -v apptainer || command -v singularity)\ncontainer_runtime_version=$(\"$container_runtime\" --version 2>/dev/null | awk 'NR==1 {for (i=1;i<=NF;i++) if ($i ~ /^[0-9]+\\.[0-9]+\\.[0-9]+$/) {print $i; exit}}')\n")
	script.WriteString("image=")
	script.WriteString(shellQuote(image))
	script.WriteByte('\n')
	script.WriteString("if \"$container_runtime\" exec \"$image\" test -d /akoflow-wfa-shared; then\n")
	script.WriteString("  \"$container_runtime\" exec \"$image\" find /akoflow-wfa-shared -mindepth 1 \\( -type f -o -type l \\) -print > \"$seed_list\" || { echo 'AkôFlow shared seed preparation failed while listing image inputs.' >&2; exit 70; }\n")
	script.WriteString("  while IFS= read -r seed_source; do\n")
	script.WriteString("    seed_relative=${seed_source#/akoflow-wfa-shared/}\n")
	script.WriteString("    seed_target=$artifact_root/$seed_relative\n")
	script.WriteString("    if [ -e \"$seed_target\" ] || [ -L \"$seed_target\" ]; then continue; fi\n")
	script.WriteString("    mkdir -p -- \"$(dirname \"$seed_target\")\" || { echo \"AkôFlow shared seed preparation could not create the directory for $seed_relative.\" >&2; exit 70; }\n")
	script.WriteString("    ln -s -- \"$seed_source\" \"$seed_target\" || { echo \"AkôFlow shared seed preparation could not link $seed_relative.\" >&2; exit 70; }\n")
	script.WriteString("    printf '%s\\n' \"$seed_target\" >> \"$seed_links\"\n")
	script.WriteString("  done < \"$seed_list\"\n")
	script.WriteString("fi\n")
}

func slurmLogPath(runID, activityID, jobID string) string {
	return slurmSentinelPrefix(runID, activityID) + jobID + ".log"
}

func slurmSentinelPath(runID, activityID, jobID string) string {
	return slurmSentinelPrefix(runID, activityID) + jobID + ".status"
}

func slurmSentinelPrefix(runID, activityID string) string {
	return "akoflow-" + shellToken(runID) + "-" + shellToken(activityID) + "-"
}

func slurmArtifactRoot(runID, activityID string) string {
	return "akoflow-workspaces/" + shellToken(runID) + "/" + shellToken(activityID)
}

func writeActivityCommand(script *strings.Builder, activity domain.Activity, containerStartMarker, containerBindRoot string) error {
	for key, value := range activity.Command.Environment {
		script.WriteString("export ")
		script.WriteString(shellToken(key))
		script.WriteByte('=')
		script.WriteString(shellQuote(value))
		script.WriteByte('\n')
	}
	if activity.Command.WorkingDirectory != "" {
		script.WriteString("cd ")
		if containerBindRoot != "" {
			script.WriteString("\"")
			script.WriteString(containerBindRoot)
			script.WriteString("\"")
		} else {
			script.WriteString(shellQuote(activity.Command.WorkingDirectory))
		}
		script.WriteByte('\n')
	}
	image, err := slurmExecutable(activity.Command)
	if err != nil {
		return err
	}
	if image != "" {
		script.WriteString("${container_runtime:-singularity} exec ")
		if containerBindRoot != "" {
			script.WriteString("--bind \"")
			script.WriteString(containerBindRoot)
			script.WriteString(":")
			script.WriteString(containerBindRoot)
			script.WriteString("\" ")
		}
		script.WriteString(shellQuote(image))
		if containerStartMarker != "" {
			script.WriteString(" /bin/sh -c ")
			// BusyBox, used by many OCI images, does not support date's %N format.
			// /proc/uptime is shared with the node and retains a portable fractional
			// clock; the outer batch script converts it back to epoch time.
			script.WriteString(shellQuote(`awk '{print $1}' /proc/uptime > "$1"; shift; exec "$@"`))
			script.WriteString(" sh ")
			script.WriteString("\"" + containerStartMarker + "\"")
			script.WriteByte(' ')
		} else {
			script.WriteByte(' ')
		}
	}
	script.WriteString(shellQuote(activity.Command.Entrypoint))
	for _, argument := range activity.Command.Arguments {
		script.WriteByte(' ')
		script.WriteString(shellQuote(argument))
	}
	script.WriteByte('\n')
	return nil
}

func validateSlurmPrerequisites(activity domain.Activity) error {
	_, err := slurmExecutable(activity.Command)
	if err != nil {
		return fmt.Errorf("activity %q is not ready for Slurm: %w", activity.ID, err)
	}
	return nil
}

// slurmExecutable never lets a Slurm node fetch an executable itself. The
// control-plane gateway must materialize and transfer every non-shared SIF
// before submission.
func slurmExecutable(command domain.ActivityCommand) (string, error) {
	if resolved := command.ResolvedExecutable; resolved != nil {
		path := resolved.LocalPath
		if path == "" {
			path = resolved.RemotePath
		}
		if path == "" || !resolved.MaterializationDone {
			return "", fmt.Errorf("executable materialization is not committed")
		}
		return path, nil
	}
	ref := command.EffectiveExecutable()
	if ref == nil {
		return "", nil
	}
	// A legacy SIF/path is already a location. Legacy OCI references are not.
	image := strings.TrimSpace(command.Image)
	if ref.Source.Type == domain.ExecutableSourceRemoteFile && ref.Source.Path != "" && ref.Delivery.Strategy == domain.DeliveryUseInPlace {
		return ref.Source.Path, nil
	}
	if image != "" && (strings.HasPrefix(image, "/") || strings.HasPrefix(image, "./") || strings.HasSuffix(image, ".sif")) {
		return image, nil
	}
	return "", fmt.Errorf("executable %q requires artifact materialization before Slurm submission", ref.Source.Reference)
}

func shellToken(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r) {
			return r
		}
		return '-'
	}, value)
}
func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }

func (a *Adapter) applyEligibleNodeGuard(ctx context.Context, execution domain.ActivityExecutionContext, activity domain.Activity, script, plannedNode, node, partition, fallbackFeatures, fallbackExcluded string) (string, error) {
	// Slurm's nodelist requests every listed node; it is not an alternatives
	// list. Use feature constraints and exactly one node, then validate the
	// allocated node against the verified eligible inventory before execution.
	script = strings.Replace(script, "#SBATCH --nodelist="+node+"\n", "#SBATCH --nodes=1\n#SBATCH --constraint="+strings.ReplaceAll(fallbackFeatures, ",", "&")+"\n", 1)
	// Feature matching alone admits nodes rejected by capacity/state checks.
	// Exclude the inventory complement so Slurm cannot allocate such a node
	// and fail the strict eligibility guard after the job has already started.
	if fallbackExcluded != "" {
		script = strings.Replace(script, "#SBATCH --nodes=1\n", "#SBATCH --nodes=1\n#SBATCH --exclude="+fallbackExcluded+"\n", 1)
	}
	// Fail closed on the allocated node before creating a missing workspace
	// or invoking the activity. The marker proves shared filesystem access.
	marker := filepath.Join(activity.Command.WorkingDirectory, ".akoflow-placement-"+shellToken(execution.HandleID()))
	proof := runtimecommon.NewID("placement")
	check := "set -eu\nmkdir -p -- " + shellQuote(activity.Command.WorkingDirectory) + "\ntest -d " + shellQuote(activity.Command.WorkingDirectory) + " || { echo 'Fallback workspace directory unavailable' >&2; exit 70; }\nprintf '%s' " + shellQuote(proof) + " > " + shellQuote(marker) + "\n"
	if _, err := a.executor.Run(ctx, "sh", []string{"-s"}, []byte(check)); err != nil {
		return "", fmt.Errorf("prepare fallback workspace proof: %w", err)
	}
	guard := "set -eu\ncase \"$(hostname -s)\" in " + strings.ReplaceAll(node, ",", "|") + ") ;; *) echo '[AKOFLOW ERROR] allocated fallback node is not eligible'; exit 70 ;; esac\n[ \"$(cat " + shellQuote(marker) + ")\" = " + shellQuote(proof) + " ] || { echo '[AKOFLOW ERROR] fallback workspace is not accessible'; exit 70; }\n"
	image, _ := slurmExecutable(activity.Command)
	if image != "" {
		guard += "test -r " + shellQuote(image) + "\ncommand -v apptainer >/dev/null || command -v singularity >/dev/null\n"
	}
	guard += "printf '[AKOFLOW INFO] Eligible-node fallback: planned=%s allocated=%s partition=%s workspace verified\\n' " + shellQuote(plannedNode) + " \"$(hostname -s)\" " + shellQuote(partition) + "\n"
	guard += "rm -f -- " + shellQuote(marker) + "\n"
	script = strings.Replace(script, "trap finish EXIT\nset -eu\n", "trap finish EXIT\nset -eu\n"+guard, 1)
	return script, nil
}

func writeBatchDirectives(script *strings.Builder, runID string, activity domain.Activity, partition, node string) {
	script.WriteString("#!/bin/sh\n")
	script.WriteString("#SBATCH --job-name=")
	script.WriteString(shellToken("akoflow-" + activity.ID))
	script.WriteByte('\n')
	script.WriteString("#SBATCH --output=")
	script.WriteString(slurmLogPath(runID, activity.ID, "%j"))
	script.WriteByte('\n')
	if partition != "" {
		script.WriteString("#SBATCH --partition=")
		script.WriteString(shellToken(partition))
		script.WriteByte('\n')
	}
	if node != "" {
		script.WriteString("#SBATCH --nodelist=")
		for index, candidate := range strings.Split(node, ",") {
			if index > 0 {
				script.WriteByte(',')
			}
			script.WriteString(shellToken(candidate))
		}
		script.WriteByte('\n')
	}
	if activity.Resources.CPU > 0 {
		script.WriteString(fmt.Sprintf("#SBATCH --cpus-per-task=%d\n", int(activity.Resources.CPU+0.999)))
	}
	if activity.Resources.MemoryBytes > 0 {
		script.WriteString(fmt.Sprintf("#SBATCH --mem=%dM\n", (activity.Resources.MemoryBytes+(1<<20)-1)/(1<<20)))
	}
}
