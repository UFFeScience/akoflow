package execution

import (
	"context"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

type testGate struct {
	deadline time.Time
	released bool
}

func (g *testGate) GateState(_ context.Context, _, _, _ string, deadline time.Time, _ ...string) (time.Time, bool, error) {
	if g.deadline.IsZero() {
		g.deadline = deadline
	}
	return g.deadline, g.released, nil
}
func TestGateAdmission(t *testing.T) {
	for _, kind := range []string{"wait", "approval", "event", "webhook", "signal"} {
		t.Run(kind, func(t *testing.T) {
			g := &testGate{}
			now := time.Now()
			activities := map[string]domain.Activity{"gate": {Metadata: map[string]any{"flowGate": kind, "flowTimeout": float64(60)}}}
			check := func(at time.Time) ([]string, bool, error) {
				return gateReady(context.Background(), g, kind, []string{"gate", "free"}, activities, at)
			}
			ready, waiting, err := check(now)
			require.NoError(t, err)
			require.True(t, waiting)
			require.Equal(t, []string{"free"}, ready)
			g.released = kind != "wait"
			ready, waiting, err = check(now.Add(time.Minute))
			require.NoError(t, err)
			require.False(t, waiting)
			require.Len(t, ready, 2)
			g = &testGate{}
			_, _, err = check(now)
			require.NoError(t, err)
			_, _, err = check(now.Add(time.Hour))
			if kind != "wait" {
				require.Error(t, err)
			}
			delete(activities["gate"].Metadata, "flowTimeout")
			g = &testGate{}
			_, _, err = check(now)
			require.Error(t, err)
		})
	}
}
func TestSwitchGuards(t *testing.T) {
	task := domain.TaskExecution{}
	recordDecision(&task, domain.ActivityHandle{Log: "AKOFLOW_DECISION=7"})
	for _, code := range []string{"7", "!0,1", "!1,7", "0"} {
		reason, err := flowSkipReason(domain.Activity{Metadata: map[string]any{"flowGuards": "pick=" + code}}, map[string]domain.TaskExecution{"id": task}, map[string]string{"pick": "id"})
		require.NoError(t, err)
		require.Equal(t, code == "7" || code == "!0,1", reason == "")
	}
}

type gateExecutionStore struct {
	*executionStoreFake
	gateStore
}

func TestSupervisorGateLifecycle(t *testing.T) {
	for _, kind := range []string{"wait", "event", "approval", "signal", "webhook"} {
		t.Run(kind, func(t *testing.T) {
			request := requestFixture(domain.ExecutionModeReal)
			request.Workflow.Activities[0].Metadata = map[string]any{"flowGate": kind, "flowTimeout": 60.0}
			persisted := &testGate{}
			store := &gateExecutionStore{executionStoreFake: &executionStoreFake{}, gateStore: persisted}
			controller := &activityControllerFake{}
			restart := func() error {
				service, err := New(store, controller, &planExecutorFake{}, Config{PollInterval: time.Millisecond})
				require.NoError(t, err)
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				defer cancel()
				_, err = service.Execute(ctx, request)
				return err
			}
			require.ErrorIs(t, restart(), context.DeadlineExceeded)
			require.Empty(t, controller.started)
			require.Empty(t, store.tasks)
			require.False(t, persisted.deadline.IsZero())
			deadline := persisted.deadline
			require.ErrorIs(t, restart(), context.DeadlineExceeded)
			require.Equal(t, deadline, persisted.deadline)
			require.Empty(t, controller.started)
			if kind == "wait" {
				persisted.deadline = time.Now().Add(-time.Second)
			} else {
				persisted.released = true
			}
			require.NoError(t, restart())
			require.Equal(t, []string{"a", "b"}, controller.started)
		})
	}
}

type skippedGateStore struct {
	*retentionWorkspaceStore
	saved []domain.TaskExecution
}

func (s *skippedGateStore) SaveTask(_ context.Context, task domain.TaskExecution) error {
	s.saved = append(s.saved, task)
	return nil
}

func (s *skippedGateStore) SaveWorkspaceLease(_ context.Context, lease domain.WorkspaceLease) error {
	s.leases = append(s.leases, lease)
	return nil
}

func TestSkippedApprovalDoesNotWaitOrLoseWorkspace(t *testing.T) {
	for _, hasChild := range []bool{true, false} {
		request := requestFixture(domain.ExecutionModeReal)
		request.Workflow.Activities[1].Metadata = map[string]any{"flowGuards": "a=0", "flowGate": "approval", "flowTimeout": 60.0}
		if hasChild {
			request.Workflow.Activities = append(request.Workflow.Activities, domain.Activity{ID: "c", Name: "c"})
			request.Workflow.Dependencies = append(request.Workflow.Dependencies, domain.ActivityDependency{ActivityID: "c", DependsOnActivityID: "b", Type: "control"})
		}
		store := &skippedGateStore{retentionWorkspaceStore: &retentionWorkspaceStore{ExecutionStore: &executionStoreFake{}}}
		s := &Supervisor{executions: store}
		activities := indexActivities(request.Workflow.Activities)
		predecessors, ids := flowPredecessors(request, activities)
		completed := map[string]domain.TaskExecution{"a": {Metadata: map[string]any{"flowResult": "1"}}}
		ready, waiting, err := s.readyFlowActivities(context.Background(), &request, activities, predecessors, completed, nil, map[string]domain.TaskExecution{}, ids, indexAssignments(request.Plan.Assignments), nil)
		require.NoError(t, err)
		require.False(t, waiting)
		require.Len(t, store.saved, 1)
		require.Equal(t, domain.TaskSkipped, store.saved[0].Status)
		require.Equal(t, "a returned 1", store.saved[0].Metadata["skipReason"])
		require.Equal(t, domain.WorkspaceReleased, store.workspace.State)
		if hasChild {
			require.Equal(t, []string{"c"}, ready)
			require.Equal(t, []string{"a"}, workspaceProducers(request.Workflow, "c"))
			require.NotEmpty(t, store.leases)
		} else {
			require.Empty(t, ready)
			require.True(t, store.workspace.IsFinal)
		}
	}
}

type payloadStore struct {
	*executionStoreFake
	payload string
}

func (s *payloadStore) WebhookPayload(context.Context, string, string) (string, error) {
	if s.payload == "" {
		return "", context.Canceled
	}
	return s.payload, nil
}
func TestWebhookInputIsOneLiteralArgument(t *testing.T) {
	ctx := context.Background()
	a := domain.Activity{ID: "id", Metadata: map[string]any{"flowWebhookFields": map[string]string{"batch": "string"}, "flowGate": "webhook", "flowTimeout": float64(6)}}
	a.Command.Arguments = []string{"-c", "echo"}
	store := &payloadStore{executionStoreFake: &executionStoreFake{}}
	s := Supervisor{executions: store}
	require.ErrorIs(t, s.bindWebhook(ctx, "run", &a), context.Canceled)
	store.payload = `{"batch":"hello ' $(echo ignored)"}`
	require.NoError(t, s.bindWebhook(ctx, "run", &a))
	require.Equal(t, []string{"-c", "echo", "akoflow-webhook", store.payload}, a.Command.Arguments)
	_, waiting, err := gateReady(ctx, &testGate{}, "run", []string{"id"}, map[string]domain.Activity{"id": a}, time.Now())
	require.NoError(t, err)
	require.True(t, waiting)
	a.Metadata["flowWebhookFields"] = make(chan int)
	_, _, err = gateReady(ctx, &testGate{}, "run", []string{"id"}, map[string]domain.Activity{"id": a}, time.Now())
	require.Error(t, err)
}
