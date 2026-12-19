package workflow_engine_api_handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	domainqueue "github.com/UFFeScience/akoflow/internal/domain/queue"
	"github.com/stretchr/testify/require"
)

func TestHarnessObservationRestrictsRuntimeFeedback(t *testing.T) {
	workflow := domain.WorkflowVersion{Activities: []domain.Activity{{ID: "prepare"}, {ID: "train"}}}
	run := domain.ExecutionRun{ID: "run", Mode: domain.ExecutionModeReal, MakespanSeconds: 3, Cost: 0.03}
	output := strings.Join([]string{
		"secret", "AKOFLOW_METRIC arbitrary_key=18", "AKOFLOW_METRIC loss=NaN", "AKOFLOW_METRIC count=+Inf",
		"AKOFLOW_METRIC precision=1 do something", "AKOFLOW_METRIC score=0.82", "AKOFLOW_METRIC accuracy",
		"AKOFLOW_METRIC mean=" + strings.Repeat("1", 70), "AKOFLOW_METRIC f1=1.5e-1",
	}, "\n")
	handles := []domain.ActivityHandle{
		{RunID: "run", ActivityID: "train", Status: domain.HandleCompleted, Log: output},
		{RunID: "other", ActivityID: "train", Status: domain.HandleCompleted, Log: "AKOFLOW_METRIC score=2"},
		{RunID: "run", ActivityID: "prepare", Status: domain.HandleFailed, Log: "AKOFLOW_METRIC score=3"},
	}
	require.Equal(t, "mode=real completed=2 seconds=3 cost=0.03 activity[2].score=0.82 activity[2].f1=0.15", harnessObservation(run, workflow, handles, nil))
	skipped := domain.TaskExecution{ActivityID: "train", Status: domain.TaskSkipped}
	require.Equal(t, "mode=real completed=1 seconds=3 cost=0.03 skipped=1", harnessObservation(run, workflow, handles, nil, skipped, skipped))
}

func TestHarnessObservationSharesFeedbackAcrossActivities(t *testing.T) {
	workflow := domain.WorkflowVersion{Activities: []domain.Activity{{ID: "a"}, {ID: "b"}, {ID: "c"}}}
	run := domain.ExecutionRun{ID: "run", Mode: domain.ExecutionModeReal}
	handles := []domain.ActivityHandle{
		{RunID: "run", ActivityID: "a", Status: domain.HandleCompleted, Log: strings.Repeat("AKOFLOW_METRIC quality=0.5\n", 5000)},
		{RunID: "run", ActivityID: "b", Status: domain.HandleCompleted, Log: "AKOFLOW_METRIC score=0.9\nAKOFLOW_METRIC loss=0.1"},
		{RunID: "run", ActivityID: "c", Status: domain.HandleCompleted, Log: "AKOFLOW_METRIC score=999"},
	}
	skipped := domain.TaskExecution{ActivityID: "c", Status: domain.TaskSkipped}
	got := harnessObservation(run, workflow, handles, nil, skipped)
	prefix := "mode=real completed=2 seconds=0 cost=0 skipped=1 metricsTruncated=1" +
		" activity[1].quality=0.5 activity[2].score=0.9 activity[1].quality=0.5 activity[2].loss=0.1"
	require.True(t, strings.HasPrefix(got, prefix), got)
	require.NotContains(t, got, "activity[3]")
	require.LessOrEqual(t, len(got), 1024)
	handles[0], handles[1] = handles[1], handles[0]
	require.Equal(t, got, harnessObservation(run, workflow, handles, nil, skipped))
}

func TestHarnessObservationBoundsCompleteMetrics(t *testing.T) {
	workflow := domain.WorkflowVersion{Activities: []domain.Activity{{ID: "a"}}}
	run := domain.ExecutionRun{ID: "run", Mode: domain.ExecutionModeReal}
	log := strings.Repeat("AKOFLOW_METRIC score=1\n", 48) + "AKOFLOW_METRIC score=1.23456\n"
	handles := []domain.ActivityHandle{{RunID: "run", ActivityID: "a", Status: domain.HandleCompleted, Log: log + "AKOFLOW_METRIC arbitrary=2\n"}}
	header := "mode=real completed=1 seconds=0 cost=0"
	metrics := strings.Repeat(" activity[1].score=1", 48)
	got := harnessObservation(run, workflow, handles, nil)
	require.Len(t, got, 1024)
	require.Equal(t, header+metrics+" activity[1].score=1.23456", got)

	handles[0].Log += "AKOFLOW_METRIC score=2"
	require.Equal(t, header+" metricsTruncated=1"+metrics, harnessObservation(run, workflow, handles, nil))
}

func TestHarnessRejectsForgedWorkspaceReferences(t *testing.T) {
	request := httptest.NewRequest("POST", "/execution-runs/", strings.NewReader(`{"harnessInputs":{"b":[{"runId":"other","producerActivityId":"secret"}]}}`))
	request.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newTestHandler().CreateExecution(w, request)
	require.Equal(t, 400, w.Code)
	require.Contains(t, w.Body.String(), "harness inputs require a supervised batch")
}

func TestHarnessEstimatesOnlyNewAssignments(t *testing.T) {
	metadata := map[string]any{"cloudCost.old": "old", "placement": "heft"}
	plan := domain.SchedulePlan{
		ID: "plan", Metadata: metadata,
		Predicted: domain.PredictedMetrics{Cost: 100, MakespanSeconds: 50},
		Assignments: []domain.PlanAssignment{
			{ResourceID: "cpu", PredictedReadyAt: 31, PredictedTransferSeconds: 1, PredictedStartAt: 31, PredictedFinishAt: 33, PredictedCost: 4},
			{ResourceID: "vm", PredictedReadyAt: 33, PredictedStartAt: 34, PredictedFinishAt: 40, PredictedRuntimeSeconds: 6, PredictedCost: 6},
		},
	}
	projectHarnessEstimates(&plan, []domain.Resource{{ID: "vm", Type: domain.ResourceCloudVM, PricePerSecond: 1}})
	require.Equal(t, 1.0, plan.Assignments[0].PredictedReadyAt)
	require.Equal(t, 4.0, plan.Assignments[1].PredictedStartAt)
	require.Equal(t, 10.0, plan.Predicted.MakespanSeconds)
	require.Equal(t, 34.0, plan.Predicted.Cost) // CPU 4, VM 10 seconds + 20 seconds to stop.
	require.Len(t, plan.LifecycleActions, 4)
	require.NotContains(t, plan.Metadata, "cloudCost.old")
	require.Contains(t, plan.Metadata, "cloudCost.vm")
	require.Equal(t, map[string]any{"cloudCost.old": "old", "placement": "heft"}, metadata)
}

func TestHarnessRejectsInvalidExpansions(t *testing.T) {
	def := domain.WorkflowVersion{Activities: []domain.Activity{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}}}
	for _, b := range []HarnessBatch{
		{Mode: "compose"},
		{Mode: "execute"},
		{Mode: "simulate", PriorRuns: map[string]string{"A": ""}},
		{Mode: "simulate", PriorRuns: map[string]string{"other": "prior"}},
		{Mode: "simulate", PriorRuns: map[string]string{"A": "prior", "B": "prior"}},
	} {
		_, _, err := harnessActivities(def, b)
		require.Error(t, err)
	}
	def.Activities[1].ID = "a"
	_, _, err := harnessActivities(def, HarnessBatch{Mode: "simulate"})
	require.ErrorContains(t, err, "duplicate")
}

type harnessEnvironmentStub struct {
	environmentRepositoryStub
	env *domain.EnvironmentDefinition
}

func (s harnessEnvironmentStub) Find(context.Context, string) (*domain.EnvironmentDefinition, error) {
	return s.env, s.err
}

type harnessQueueStub struct{ cancelled string }

func (q *harnessQueueStub) CancelByAggregate(_ context.Context, _ string, id string, _ time.Time) (int64, error) {
	q.cancelled = id
	return 1, nil
}

type harnessExecutionStub struct {
	executionQueryStub
	executionCommandStub
	WorkspaceQuery
	request    ports.ExecutionRequest
	workspaces []domain.ActivityWorkspace
}

func (s *harnessExecutionStub) SubmitRun(_ context.Context, run domain.ExecutionRun, job domainqueue.Job) (domainqueue.Job, error) {
	s.run = &run
	s.run.Status = domain.ExecutionRunCompleted
	return job, json.Unmarshal(job.Payload, &s.request)
}

func (s *harnessExecutionStub) ListWorkspaces(context.Context, string) ([]domain.ActivityWorkspace, error) {
	return s.workspaces, nil
}

type harnessPlannerStub struct {
	PlanningOrchestrator
	ports.PlanningStore
	session   domain.PlanningSession
	status    domain.PlanningStatus
	cancelled string
	feasible  bool
}

func (s *harnessPlannerStub) Create(_ context.Context, session domain.PlanningSession) (*domain.PlanningSession, error) {
	s.session = session
	return &session, nil
}
func (s *harnessPlannerStub) Cancel(_ context.Context, id string) error {
	s.cancelled = id
	return nil
}
func (s *harnessPlannerStub) FindSession(context.Context, string) (*domain.PlanningSession, error) {
	return &domain.PlanningSession{Status: s.status}, nil
}
func (s *harnessPlannerStub) ListCandidateSummaries(context.Context, string) ([]domain.PlanCandidate, error) {
	return []domain.PlanCandidate{{ID: "heft-1", Feasible: s.feasible}}, nil
}
func (s *harnessPlannerStub) Select(_ context.Context, _, id string) (*domain.SchedulePlan, error) {
	return &domain.SchedulePlan{ID: id, Assignments: []domain.PlanAssignment{{ActivityID: "study-a", ResourceID: "cpu"}}}, nil
}

func harnessBatchFixture() (*Handler, HarnessBatch) {
	h := newTestHandler()
	h.environments = harnessEnvironmentStub{env: &domain.EnvironmentDefinition{
		Version:         domain.EnvironmentVersion{ID: "env-v1"},
		Resources:       []domain.Resource{{ID: "cpu"}},
		Runtimes:        []domain.EnvironmentRuntime{{ID: "local", Mode: domain.RuntimeModeExecution}},
		RuntimeBindings: []domain.ResourceRuntimeBinding{{RuntimeID: "local", ResourceID: "cpu", Enabled: true}},
	}}
	exe := &harnessExecutionStub{}
	h.executions, h.executionCommands = exe, exe
	h.queue = &harnessQueueStub{}
	planner := &harnessPlannerStub{status: domain.PlanningStatusCompleted, feasible: true}
	h.planning, h.planningStore = planner, planner
	wf := requests.Workflow{Name: "study", Spec: requests.WorkflowSpec{
		Namespace: "test", Image: "busybox", Activities: []requests.WorkflowActivity{{Name: "A", Run: "true"}},
	}}
	return h, HarnessBatch{Workflow: wf, Step: 1, EnvironmentID: "env", Mode: "execute"}
}

func TestHarnessUsesNativeSubmissionAndChecksAvailability(t *testing.T) {
	ctx := context.Background()
	h, batch := harnessBatchFixture()
	var id string
	result, err := h.ExecuteHarnessBatch(ctx, batch, func(runID string) { id = runID })
	require.NoError(t, err)
	require.NotEmpty(t, id)
	require.Equal(t, id, result.RunID)
	require.Equal(t, "study", result.WorkflowID)
	require.Equal(t, "heft-1", result.PlanID)
	run := h.executions.(*harnessExecutionStub).request
	require.Equal(t, "all", run.FileRetention.Mode)
	require.Equal(t, "busybox", run.Workflow.Activities[0].Command.Image)
	require.Equal(t, []string{"env-v1"}, run.ExecutionScope.EnvironmentVersionIDs)
	require.Equal(t, run.ExecutionScope.ID, run.NetworkTopology.ExecutionScopeID)
	require.Nil(t, run.ActivityTest)
	h.planning.(*harnessPlannerStub).feasible = false
	failed, err := h.ExecuteHarnessBatch(ctx, batch, nil)
	require.ErrorContains(t, err, "no feasible native plan")
	require.Equal(t, "study", failed.WorkflowID)
	require.Empty(t, failed.RunID)
	h.readOnly = true
	_, err = h.ExecuteHarnessBatch(ctx, batch, nil)
	require.ErrorContains(t, err, "read-only")
	h.readOnly = false
	h.planning = nil
	_, err = h.ExecuteHarnessBatch(ctx, batch, nil)
	require.ErrorContains(t, err, "unavailable")
}

func TestHarnessPlanningSessionPersistsMode(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		runtime domain.RuntimeMode
	}{{"execute", domain.RuntimeModeExecution}, {"simulate", domain.RuntimeModeSimulation}} {
		h, batch := harnessBatchFixture()
		batch.Mode = tc.mode
		h.environments.(harnessEnvironmentStub).env.Runtimes[0].Mode = tc.runtime
		_, err := h.ExecuteHarnessBatch(t.Context(), batch, nil)
		require.NoError(t, err)
		session := h.planning.(*harnessPlannerStub).session
		require.Equal(t, string(tc.runtime), session.Configuration["harnessRuntimeMode"])
	}
}

func TestHarnessPropagatesCancellation(t *testing.T) {
	h, batch := harnessBatchFixture()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err := h.ExecuteHarnessBatch(ctx, batch, func(string) { cancel() })
	require.ErrorIs(t, err, context.Canceled)
	require.NotEmpty(t, result.RunID)
	require.Equal(t, result.RunID, h.queue.(*harnessQueueStub).cancelled)
	_, err = h.planHarnessBatch(ctx, ports.ExecutionRequest{})
	require.ErrorIs(t, err, context.Canceled)
	require.NotEmpty(t, h.planning.(*harnessPlannerStub).cancelled)
}

type harnessSupervisorStub struct {
	*harnessExecutionStub
	runFailures, taskFailures int
	runReads, taskReads       int
	missing, stalled          bool
	interrupted, cancelled    string
	cancelError               error
}

func (s *harnessSupervisorStub) FindRun(context.Context, string) (*domain.ExecutionRun, error) {
	s.runReads++
	if s.runReads <= s.runFailures {
		return nil, errors.New("run read failed")
	}
	if s.missing {
		s.missing = false
		return nil, nil
	}
	return s.run, nil
}

func (s *harnessSupervisorStub) ListTasks(ctx context.Context, _ string) ([]domain.TaskExecution, error) {
	s.taskReads++
	if s.stalled {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if s.taskReads <= s.taskFailures {
		return nil, errors.New("task read failed")
	}
	return s.tasks, ctx.Err()
}

func (s *harnessSupervisorStub) Interrupt(ctx context.Context, runID, activityID string) (*domain.TaskExecution, error) {
	s.interrupted = runID + "/" + activityID
	return nil, ctx.Err()
}

func (s *harnessSupervisorStub) CancelRun(ctx context.Context, id, _ string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.cancelled = id
	return s.cancelError
}

func supervisedHarnessFixture() (*Handler, HarnessBatch, *harnessSupervisorStub) {
	h, batch := harnessBatchFixture()
	s := &harnessSupervisorStub{harnessExecutionStub: h.executions.(*harnessExecutionStub)}
	h.executions, h.executionCommands, h.activityInterrupter = s, s, s
	return h, batch, s
}

func TestHarnessSupervisorRecoversTransientReadsWithoutResubmitting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, batch, s := supervisedHarnessFixture()
		s.runFailures, s.missing, s.taskFailures = 1, true, 1
		s.tasks = []domain.TaskExecution{{ActivityID: "study-a", Status: domain.TaskCompleted}}
		var submissions []string
		result, err := h.ExecuteHarnessBatch(t.Context(), batch, func(id string) {
			submissions = append(submissions, id)
		})
		require.NoError(t, err)
		require.Equal(t, []string{result.RunID}, submissions)
		require.Equal(t, 3, s.runReads)
		require.Equal(t, 2, s.taskReads)
		require.Equal(t, s.tasks, result.Tasks)
		require.Empty(t, h.queue.(*harnessQueueStub).cancelled)
		require.Empty(t, s.cancelled)
	})
}

func TestHarnessSupervisorStopsUnobservableRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, batch, s := supervisedHarnessFixture()
		s.runFailures, s.taskFailures = 10, 1
		s.tasks = []domain.TaskExecution{{ActivityID: "study-a", Status: domain.TaskRunning}}
		s.cancelError = errors.New("native cancellation failed")
		result, err := h.ExecuteHarnessBatch(t.Context(), batch, nil)
		require.ErrorContains(t, err, "run read failed")
		require.ErrorIs(t, err, s.cancelError)
		require.Equal(t, 3, s.runReads)
		require.Equal(t, result.RunID, h.queue.(*harnessQueueStub).cancelled)
		require.Equal(t, result.RunID+"/study-a", s.interrupted)
		require.Equal(t, result.RunID, s.cancelled)
	})
}

func TestHarnessSupervisorCancellationDuringReadRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, batch, s := supervisedHarnessFixture()
		s.runFailures, s.taskFailures = 1, 1
		s.tasks = []domain.TaskExecution{{ActivityID: "study-a", Status: domain.TaskPreparing}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result, err := h.ExecuteHarnessBatch(ctx, batch, func(string) {
			time.AfterFunc(time.Millisecond, cancel)
		})
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 1, s.runReads)
		require.Equal(t, 2, s.taskReads)
		require.Equal(t, result.RunID, h.queue.(*harnessQueueStub).cancelled)
		require.Equal(t, result.RunID+"/study-a", s.interrupted)
		require.Equal(t, result.RunID, s.cancelled)
	})
}

func TestHarnessSupervisorStillCancelsRunIfTaskLookupStalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, batch, s := supervisedHarnessFixture()
		s.stalled = true
		s.runFailures = 1
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		result, err := h.ExecuteHarnessBatch(ctx, batch, nil)
		require.ErrorContains(t, err, "cancellation timed out")
		require.ErrorContains(t, err, "could not identify active tasks")
		require.NotErrorIs(t, err, ctx.Err())
		require.Equal(t, result.RunID, h.queue.(*harnessQueueStub).cancelled)
		require.Equal(t, result.RunID, s.cancelled)
	})
}

func TestHarnessRejectsChangesByConcurrentAuthor(t *testing.T) {
	h, batch := harnessBatchFixture()
	def, err := batch.Workflow.Domain()
	require.NoError(t, err)
	h.workflows = &workflowRepositoryStub{definition: &def}
	ctx := context.Background()
	next, err := h.harnessDefinition(ctx, batch.Workflow, def.ID, 2)
	require.NoError(t, err)
	require.Equal(t, "study-v2", next.Version.ID)
	_, err = h.harnessDefinition(ctx, batch.Workflow, def.ID, 3)
	require.ErrorContains(t, err, "changed")
	def.Archived = true
	_, err = h.harnessDefinition(ctx, batch.Workflow, def.ID, 2)
	require.ErrorContains(t, err, "archived")
	_, err = h.harnessDefinition(ctx, batch.Workflow, "", 2)
	require.ErrorContains(t, err, "missing")
}

type harnessHistoricalVersions struct {
	*workflowRepositoryStub
	version domain.WorkflowVersion
}

func (w harnessHistoricalVersions) FindVersion(context.Context, string) (*domain.WorkflowVersion, error) {
	return &w.version, nil
}

func TestHarnessRecordedInputsUseOriginalVersionAndSeal(t *testing.T) {
	ctx := context.Background()
	h, batch := harnessBatchFixture()
	first, err := batch.Workflow.Domain()
	require.NoError(t, err)
	h.workflows = harnessHistoricalVersions{&workflowRepositoryStub{definition: &first}, first.Version}
	batch.Workflow.Spec.Activities = append(batch.Workflow.Spec.Activities, requests.WorkflowActivity{Name: "B", Run: "true", DependsOn: []string{"A"}})
	second, err := batch.Workflow.NextVersion(first)
	require.NoError(t, err)
	exe := h.executions.(*harnessExecutionStub)
	exe.run = &domain.ExecutionRun{ID: "one", Mode: domain.ExecutionModeReal, Status: domain.ExecutionRunCompleted, WorkflowVersionID: first.Version.ID}
	now := time.Now()
	exe.workspaces = []domain.ActivityWorkspace{{
		RunID: "one", ActivityID: "study-a", State: domain.WorkspaceSealed, SealedAt: &now, FileCount: 1,
		Manifest: domain.WorkspaceManifest{Final: []domain.WorkspaceEntry{{Path: "sample", Digest: "sha256:123", SizeBytes: 3}}},
	}}
	read := func() (map[string][]ports.RecordedWorkspaceInput, error) {
		return h.harnessRecordedInputs(ctx, second.Version, []string{"study-v2-b"}, map[string]string{"A": "one"})
	}
	inputs, err := read()
	require.NoError(t, err)
	require.Len(t, inputs["study-v2-b"], 1)
	require.Equal(t, "study-a", inputs["study-v2-b"][0].ProducerActivityID)
	require.Equal(t, "one", inputs["study-v2-b"][0].RunID)
	require.False(t, inputs["study-v2-b"][0].OutputsOnly)
	second.Version.Activities[1].Metadata = map[string]any{"isolatedActivity": true}
	inputs, err = read()
	require.NoError(t, err)
	require.Empty(t, inputs)
	ws := &exe.workspaces[0]
	output := domain.WorkspaceEntry{Path: "result.txt", Digest: "sha256:456", SizeBytes: 3}
	ws.Manifest.Outputs = []domain.WorkspaceEntry{output}
	ws.Manifest.Final = append(ws.Manifest.Final, output)
	ws.FileCount++
	inputs, err = read()
	require.NoError(t, err)
	require.Len(t, inputs["study-v2-b"], 1)
	require.True(t, inputs["study-v2-b"][0].OutputsOnly)
	require.Equal(t, []domain.WorkspaceEntry{output}, inputs["study-v2-b"][0].Entries)
	ws.Manifest.Outputs = nil
	exe.workspaces[0].Manifest.Final = nil
	_, err = read()
	require.ErrorContains(t, err, "incomplete")
	exe.workspaces[0].FileCount = 0
	inputs, err = read()
	require.NoError(t, err)
	require.Empty(t, inputs)
	exe.workspaces[0].State = domain.WorkspaceReleased
	_, err = read()
	require.ErrorContains(t, err, "sealed workspace")
	exe.run.Status = domain.ExecutionRunFailed
	_, err = read()
	require.ErrorContains(t, err, "completed successfully")
	exe.run.Status = domain.ExecutionRunCompleted
	second.Version.WorkflowID = "another-study"
	_, err = read()
	require.ErrorContains(t, err, "earlier version")
}
