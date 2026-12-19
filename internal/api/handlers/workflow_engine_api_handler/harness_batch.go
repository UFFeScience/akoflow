package workflow_engine_api_handler

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	applicationexecution "github.com/UFFeScience/akoflow/internal/application/execution"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	executioncontrol "github.com/UFFeScience/akoflow/internal/controlplane/execution"
	"github.com/UFFeScience/akoflow/internal/domain"
	domainexecution "github.com/UFFeScience/akoflow/internal/domain/execution"
	"github.com/google/uuid"
)

// HarnessBatch materializes the cumulative graph as a new native version.
// Only the daemon supplies PriorRuns, keyed by the already executed activity name.
type HarnessBatch struct {
	target         harnessEnvironmentPin
	metricOrdinals map[string]int
	onPrepared     func(HarnessBatchResult) error
	CostLeft       *float64
	Step           int
	WorkflowID     string
	Workflow       requests.Workflow
	PriorRuns      map[string]string
	EnvironmentID  string
	Mode           string
}

func (h *Handler) harnessDefinition(ctx context.Context, wf requests.Workflow, workflowID string, step int) (domain.WorkflowDefinition, error) {
	if step == 1 && workflowID == "" {
		return wf.Domain()
	}
	if step < 2 || workflowID == "" {
		return domain.WorkflowDefinition{}, fmt.Errorf("missing base workflow for step %d", step)
	}
	base, err := h.workflows.Find(ctx, workflowID)
	if err != nil {
		return domain.WorkflowDefinition{}, err
	}
	if base == nil || base.Archived || base.Version.Archived || base.Version.Version != step-1 {
		return domain.WorkflowDefinition{}, fmt.Errorf("the generated workflow changed or was archived during the harness run")
	}
	return wf.NextVersion(*base)
}

type HarnessBatchResult struct {
	Estimate    domain.PredictedMetrics
	WorkflowID  string
	PlanID      string
	RunID       string
	Tasks       []domain.TaskExecution
	Observation string
}

func (h *Handler) ExecuteHarnessBatch(ctx context.Context, batch HarnessBatch, submitted func(string)) (HarnessBatchResult, error) {
	var result HarnessBatchResult
	if h.readOnly {
		return result, fmt.Errorf("read-only instances cannot execute harness batches")
	}
	store, ok := h.executionCommands.(ExecutionSubmissionStore)
	if !ok || h.queue == nil || h.executions == nil || h.workflows == nil || h.planning == nil || h.planningStore == nil {
		return result, fmt.Errorf("native planning and execution are unavailable")
	}
	definition, err := h.harnessDefinition(ctx, batch.Workflow, batch.WorkflowID, batch.Step)
	if err != nil {
		return result, err
	}
	ids, mode, err := harnessActivities(definition.Version, batch)
	if err != nil {
		return result, err
	}
	full, err := h.harnessEnvironment(ctx, batch.EnvironmentID, batch.target)
	if err != nil {
		return result, err
	}
	full.Workflow = definition.Version
	full.Run.Mode = mode
	if err := h.workflows.Create(ctx, definition); err != nil {
		return result, err
	}
	result.WorkflowID = definition.ID
	plan, err := h.planHarnessBatch(ctx, full)
	if err != nil {
		return result, err
	}
	full.Plan = *plan
	result.PlanID = plan.ID
	run, err := executioncontrol.ProjectExecutionSubset(full, "harness-batch-"+uuid.NewString(), mode, ids)
	if err != nil {
		return result, err
	}
	run.Run.Title = fmt.Sprintf("%s · Step %d", definition.Name, batch.Step)
	if len(ids) == len(full.Workflow.Activities) {
		run.Plan.LifecycleActions = plan.LifecycleActions
	} else {
		projectHarnessEstimates(&run.Plan, run.Resources)
	}
	result.Estimate = run.Plan.Predicted
	if err = checkHarnessEstimate(ctx, batch, result.Estimate); err != nil {
		return result, err
	}
	if mode == domain.ExecutionModeReal {
		resolveDirectOCIImages(&run.Workflow)
		run.FileRetention = &domainexecution.FileRetention{Mode: "all"}
		run.HarnessInputs, err = h.harnessRecordedInputs(ctx, full.Workflow, ids, batch.PriorRuns)
		if err != nil {
			return result, err
		}
	}
	if batch.onPrepared != nil {
		if err = batch.onPrepared(result); err != nil {
			return result, err
		}
	}
	job, err := applicationexecution.NewExecutionJob(run, "execution-run:"+run.Run.ID, time.Now().UTC())
	if err != nil {
		return result, err
	}
	if _, err := store.SubmitRun(ctx, run.Run, job); err != nil {
		return result, err
	}
	result.RunID = run.Run.ID
	if submitted != nil {
		submitted(result.RunID)
	}
	err = h.observeHarnessRun(ctx, run.Workflow, batch.metricOrdinals, &result)
	return result, err
}

func harnessActivities(workflow domain.WorkflowVersion, batch HarnessBatch) ([]string, domain.ExecutionMode, error) {
	mode := domain.ExecutionModeReal
	switch batch.Mode {
	case "simulate":
		mode = domain.ExecutionModeSimulation
	case "execute":
	default:
		return nil, "", fmt.Errorf("invalid harness mode")
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, a := range workflow.Activities {
		if seen[a.ID] {
			return nil, "", fmt.Errorf("activity %q has a duplicate identifier", a.Name)
		}
		seen[a.ID] = true
		if prior, done := batch.PriorRuns[a.Name]; done {
			if prior == "" {
				return nil, "", fmt.Errorf("missing run for completed activity %q", a.Name)
			}
			continue
		}
		if mode == domain.ExecutionModeReal && !a.Supports(domain.ActivityCapabilityReal) {
			return nil, "", fmt.Errorf("activity %q requires an executable for real execution", a.Name)
		}
		ids = append(ids, a.ID)
	}
	if len(ids) == 0 || len(ids)+len(batch.PriorRuns) != len(workflow.Activities) {
		return nil, "", fmt.Errorf("a batch must preserve prior activities and add at least one activity")
	}
	return ids, mode, nil
}

// Retry reads only. A submitted batch must never be replayed if its first
// observation fails or the execution record is temporarily unavailable.
func readHarnessExecution[T any](ctx context.Context, id string, read func(context.Context, string) (T, error)) (T, error) {
	var zero T
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		value, err := read(ctx, id)
		if err == nil || attempt == 3 {
			return value, err
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(time.Duration(attempt) * 100 * time.Millisecond):
		}
	}
}

func (h *Handler) submittedHarnessRun(ctx context.Context, id string) (*domain.ExecutionRun, error) {
	run, err := h.executions.FindRun(ctx, id)
	if err == nil && run == nil {
		err = errors.New("submitted execution is missing")
	}
	return run, err
}

func (h *Handler) observeHarnessRun(ctx context.Context, workflow domain.WorkflowVersion, metricOrdinals map[string]int, result *HarnessBatchResult) error {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		run, err := readHarnessExecution(ctx, result.RunID, h.submittedHarnessRun)
		if ctx.Err() != nil {
			return h.cancelHarnessRun(ctx, result.RunID)
		}
		if err != nil {
			return errors.Join(
				fmt.Errorf("could not supervise native execution %s: %w", result.RunID, err),
				h.cancelHarnessRun(ctx, result.RunID),
			)
		}
		switch run.Status {
		case domain.ExecutionRunCompleted:
			result.Tasks, err = readHarnessExecution(ctx, run.ID, h.executions.ListTasks)
			if err != nil {
				return err
			}
			var handles []domain.ActivityHandle
			if run.Mode == domain.ExecutionModeReal {
				handles, err = readHarnessExecution(ctx, run.ID, h.processHandles)
				if err != nil {
					return err
				}
			}
			result.Observation = harnessObservation(*run, workflow, handles, metricOrdinals, result.Tasks...)
			return nil
		case domain.ExecutionRunFailed:
			result.Tasks, err = readHarnessExecution(ctx, run.ID, h.executions.ListTasks)
			if err != nil {
				return err
			}
			result.Observation = fmt.Sprintf("mode=%s failed seconds=%.4g cost=%.4g. Discard this batch and choose a correction with new activity names.", run.Mode, run.MakespanSeconds, run.Cost)
			return fmt.Errorf("native execution %s %w, see execution details", run.ID, harness.ErrBatchFailed)
		case domain.ExecutionRunCancelled:
			return fmt.Errorf("native execution %s %s, see execution details", run.ID, run.Status)
		}
		select {
		case <-ctx.Done():
			return h.cancelHarnessRun(ctx, result.RunID)
		case <-ticker.C:
		}
	}
}

func (h *Handler) cancelHarnessRun(ctx context.Context, id string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// Reserve time to cancel the queue and run even if task discovery stalls.
	lookup, stopLookup := context.WithTimeout(cleanup, 5*time.Second)
	tasks, lookupErr := readHarnessExecution(lookup, id, h.executions.ListTasks)
	stopLookup()
	if lookupErr != nil {
		lookupErr = fmt.Errorf("could not identify active tasks for interruption: %w", lookupErr)
	}
	_, stopErr := h.stopExecution(cleanup, id, tasks, "Harness stopped")
	if err := errors.Join(lookupErr, stopErr); err != nil {
		// A separate cleanup deadline must not be mistaken for the harness
		// reaching its normal time limit after a successful cancellation.
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("cancellation timed out for native execution %s: %v", id, err)
		}
		return fmt.Errorf("could not fully cancel native execution %s: %w", id, err)
	}
	return ctx.Err()
}

const harnessObservationLimit = 1024

func harnessObservation(run domain.ExecutionRun, workflow domain.WorkflowVersion, handles []domain.ActivityHandle, metricOrdinals map[string]int, tasks ...domain.TaskExecution) string {
	var out strings.Builder
	ordinals := map[string]int{}
	for i, a := range workflow.Activities {
		ordinals[a.ID] = i + 1
		if metricOrdinals != nil {
			ordinals[a.ID] = metricOrdinals[a.Name]
		}
	}
	skipped := map[string]bool{}
	for _, task := range latestTaskAttempts(tasks) {
		if ordinals[task.ActivityID] != 0 && task.Status == domain.TaskSkipped {
			skipped[task.ActivityID] = true
		}
	}
	fmt.Fprintf(&out, "mode=%s completed=%d seconds=%.4g cost=%.4g", run.Mode, len(workflow.Activities)-len(skipped), run.MakespanSeconds, run.Cost)
	if len(skipped) > 0 {
		fmt.Fprintf(&out, " skipped=%d", len(skipped))
	}
	// Bound each queue independently. A noisy first activity must not consume
	// the space needed to compare its peers, even across multiple handles.
	type queue struct {
		metrics []string
		bytes   int
	}
	groups := make([]queue, len(workflow.Activities)+1)
	total := out.Len()
	rounds := 0
	for _, handle := range handles {
		index := ordinals[handle.ActivityID]
		if index <= 0 || index >= len(groups) || skipped[handle.ActivityID] || handle.RunID != run.ID || handle.Status != domain.HandleCompleted {
			continue
		}
		group := &groups[index]
		for line := range strings.SplitSeq(handle.Log, "\n") {
			if group.bytes >= harnessObservationLimit {
				break
			}
			if metric := harnessMetric(index, line); metric != "" {
				group.metrics = append(group.metrics, metric)
				group.bytes += len(metric)
				total += len(metric)
			}
		}
		rounds = max(rounds, len(group.metrics))
	}
	if total > harnessObservationLimit {
		out.WriteString(" metricsTruncated=1")
	}
	for round := range rounds {
		for _, group := range groups {
			if round >= len(group.metrics) {
				continue
			}
			metric := group.metrics[round]
			if out.Len()+len(metric) > harnessObservationLimit {
				return out.String()
			}
			out.WriteString(metric)
		}
	}
	return out.String()
}

// Only explicitly marked numeric metrics may leave the daemon. Activity output,
// stderr, paths, handle metadata and arbitrary metric names stay on the runner.
func harnessMetric(index int, line string) string {
	line, ok := strings.CutPrefix(strings.TrimSpace(line), "AKOFLOW_METRIC ")
	if !ok || len(line) > 64 {
		return ""
	}
	key, raw, ok := strings.Cut(line, "=")
	if !ok {
		return ""
	}
	switch key {
	case "score", "accuracy", "f1", "loss", "precision", "recall", "error", "mean", "stddev", "count", "quality", "value":
		value, err := strconv.ParseFloat(raw, 64)
		if err == nil && !math.IsInf(value, 0) && !math.IsNaN(value) {
			return fmt.Sprintf(" activity[%d].%s=%.8g", index, key, value)
		}
	}
	return ""
}

func checkHarnessEstimate(ctx context.Context, b HarnessBatch, estimate domain.PredictedMetrics) error {
	if estimate.Cost < 0 || math.IsNaN(estimate.Cost) || math.IsInf(estimate.Cost, 0) {
		return fmt.Errorf("invalid native cost estimate")
	}
	if b.CostLeft != nil && estimate.Cost > *b.CostLeft {
		return fmt.Errorf("native plan estimates %.6g cost units, above the remaining %.6g; batch was not submitted", estimate.Cost, *b.CostLeft)
	}
	if deadline, ok := ctx.Deadline(); ok && b.Mode == "execute" && estimate.MakespanSeconds > time.Until(deadline).Seconds() {
		return fmt.Errorf("native plan predicts %.6g seconds, beyond the remaining time; batch was not submitted", estimate.MakespanSeconds)
	}
	return nil
}
