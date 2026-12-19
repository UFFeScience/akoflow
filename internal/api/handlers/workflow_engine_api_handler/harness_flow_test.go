package workflow_engine_api_handler

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func harnessFlowFixture(t *testing.T, path string) requests.Workflow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../../requests/testdata", path))
	require.NoError(t, err)
	var wf requests.Workflow
	rec := httptest.NewRecorder()
	require.True(t, decode(rec, yamlRequest(string(data)), &wf), rec.Body.String())
	return wf
}

func harnessCatalogForFlow(t *testing.T, wf requests.Workflow) harnessCatalog {
	t.Helper()
	def, err := wf.Domain()
	require.NoError(t, err)
	h := newTestHandler()
	h.workflows = &workflowRepositoryStub{definition: &def}
	catalog, err := h.harnessCatalog(t.Context(), def.ID)
	require.NoError(t, err)
	require.Nil(t, catalog.source.Flow)
	require.NotNil(t, catalog.flow)
	return catalog
}

func TestHarnessFlowOperatorRoundTrip(t *testing.T) {
	paths, err := filepath.Glob("../../requests/testdata/operators/*.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			wf := harnessFlowFixture(t, "operators/"+filepath.Base(path))
			catalog := harnessCatalogForFlow(t, wf)
			require.Len(t, catalog.Activities, 1)
			entry := catalog.Activities[0]
			require.True(t, entry.Atomic)
			require.Equal(t, "bash-flow", entry.Name)
			require.Contains(t, entry.Command, "steps:")
			safe, err := json.Marshal(entry.Template)
			require.NoError(t, err)
			require.NotContains(t, string(safe), wf.Spec.Activities[0].Run)
			want, err := wf.Domain()
			require.NoError(t, err)
			require.Equal(t, len(want.Version.Activities), entry.ActivityCount)
			var names []string
			for _, item := range want.Version.Activities {
				names = append(names, item.Name)
			}
			node := harness.Activity{Name: entry.Name, Template: entry.Name}
			require.Equal(t, names, catalog.priorNames(node))
			run := harness.Run{ID: "00000000-0000-0000", Steps: []harness.Step{{Index: 1, Activities: []harness.Activity{node}}}}
			generated := catalog.workflow(&run)
			require.Equal(t, wf.Spec, generated.Spec)
			got, err := generated.Domain()
			require.NoError(t, err)
			require.Equal(t, wf.Spec, requests.PortableWorkflow(got).Spec)
			for i, a := range got.Version.Activities {
				require.Equal(t, want.Version.Activities[i].Command, a.Command)
				require.Equal(t, want.Version.Activities[i].Metadata["flowGuards"], a.Metadata["flowGuards"])
			}
		})
	}
}

func TestHarnessFlowIncrementalVersioning(t *testing.T) {
	wf := harnessFlowFixture(t, "flow-dag.yaml")
	c := harnessCatalogForFlow(t, wf)
	require.Len(t, c.Activities, 6)
	require.Len(t, c.flow.names, 13)
	require.Contains(t, c.flow.review, "steps.gerar.outputs.score")
	require.NotContains(t, c.flow.review, "Preparar lote")
	require.NotContains(t, c.flow.review, "diario")
	r := harness.Request{
		Mode: "execute", CatalogVersion: c.Version, MaxActivities: 18, RequiredActivity: "finalizar", MaxPerTemplate: 2,
		Activities: []string{"preparar", "validar", "conferir", "ajuste", "consolidar", "finalizar"},
	}
	templates, err := c.selectTemplates(r)
	require.NoError(t, err)
	state := harness.State{Catalog: templates, ActivitiesLeft: 18, MaxPerTemplate: 2}
	run := harness.Run{ID: "123456789012", Request: r}
	var previous domain.WorkflowDefinition
	for i, group := range [][]string{{"preparar", "validar", "conferir"}, {"ajuste"}, {"consolidar", "finalizar"}} {
		decision := harness.Decision{Reason: "compose next step"}
		for _, name := range group {
			decision.Actions = append(decision.Actions, harness.Action{Template: name})
		}
		nodes, err := state.Expand(decision)
		require.NoError(t, err)
		run.Steps = append(run.Steps, harness.Step{Index: i + 1, Activities: nodes})
		generated := c.workflow(&run)
		require.Empty(t, generated.Spec.Triggers)
		var def domain.WorkflowDefinition
		if i == 0 {
			require.Nil(t, generated.Spec.Flow)
			def, err = generated.Domain()
			require.NoError(t, err)
			require.Equal(t, "bash", def.Version.Activities[0].Command.Entrypoint)
		} else {
			require.Equal(t, wf.Spec.Flow, generated.Spec.Flow)
			def, err = generated.NextVersion(previous)
			require.NoError(t, err)
			require.Equal(t, wf.Spec.Flow, requests.PortableWorkflow(def).Spec.Flow)
		}
		require.Len(t, def.Version.Activities, []int{3, 16, 18}[i])
		require.Len(t, def.Version.Dependencies, []int{2, 16, 18}[i])
		previous = def
		state.History = append(state.History, harness.History{Activities: nodes})
	}
	r.MaxActivities--
	_, err = c.selectTemplates(r)
	require.ErrorContains(t, err, "budget")
	r.MaxActivities = 18
	r.Mode = "simulate"
	_, err = c.selectTemplates(r)
	require.NoError(t, err, "native simulation can use runtimes predicted by the selected plan")
	_, err = state.Expand(harness.Decision{Reason: "repeat", Actions: []harness.Action{{Template: "ajuste"}}})
	require.ErrorContains(t, err, "only once")
}

func TestHarnessFlowSharedPlacementUsesBoundedCalls(t *testing.T) {
	wf := harnessFlowFixture(t, "bash-flow.yaml")
	wf.Spec.Flow.Placement = "shared"
	c := harnessCatalogForFlow(t, wf)
	require.Equal(t, []string{"bash-flow"}, c.flow.names)
	require.Equal(t, 12, c.flow.count)
	wf.Spec.Flow.Steps[0].Repeat.MaxIterations = 100
	_, _, err := splitHarnessFlow(wf.Spec)
	require.ErrorContains(t, err, "100")
	wf.Spec.Flow.Placement = "perActivity"
	_, _, err = splitHarnessFlow(wf.Spec)
	require.ErrorContains(t, err, "100")
}

func TestHarnessFlowNamedOperatorsRequireStableIdentity(t *testing.T) {
	wf := harnessFlowFixture(t, "operators/wait.yaml")
	wf.Spec.Flow.Name = "gated"
	wf.Spec.Activities = append(wf.Spec.Activities, requests.WorkflowActivity{Name: "collect", Run: "echo done", DependsOn: []string{"gated"}})
	_, _, err := splitHarnessFlow(wf.Spec)
	require.ErrorContains(t, err, "explicit id")
	wf.Spec.Flow.Steps[1].ID = "delay"
	c := harnessCatalogForFlow(t, wf)
	require.Equal(t, []string{"work-001", "delay-002", "finish-003"}, c.flow.names)
}

func TestHarnessFlowRepeatCannotSelectUnapprovedBlock(t *testing.T) {
	wf := harnessFlowFixture(t, "operators/repeat.yaml")
	wf.Spec.Flow.Name = "verify-2"
	wf.Spec.Activities = append(wf.Spec.Activities, requests.WorkflowActivity{Name: "verify", Run: "echo ok"})
	c := harnessCatalogForFlow(t, wf)
	r := harness.Run{ID: "123456789012", Steps: []harness.Step{{Activities: []harness.Activity{{Template: "verify", Name: "verify"}, {Template: "verify", Name: "verify-2"}}}}}
	generated := c.workflow(&r)
	require.Nil(t, generated.Spec.Flow)
	require.Len(t, generated.Spec.Activities, 2)
	require.Equal(t, "echo ok", generated.Spec.Activities[1].Run)
}

func TestHarnessFlowMetricOrdinals(t *testing.T) {
	c := harnessCatalog{flow: &harnessFlow{name: "block", names: []string{"run-001", "run-002"}}}
	step := harness.Step{Activities: []harness.Activity{{Template: "first", Name: "first"}, {Template: "block", Name: "block"}, {Template: "last", Name: "last-2"}}}
	workflow := domain.WorkflowVersion{Activities: []domain.Activity{
		{ID: "a", Name: "run-001"}, {ID: "b", Name: "run-002"}, {ID: "c", Name: "first"}, {ID: "d", Name: "last-2"},
	}}
	handles := []domain.ActivityHandle{
		{RunID: "run", ActivityID: "a", Status: domain.HandleCompleted, Log: "AKOFLOW_METRIC score=1"},
		{RunID: "run", ActivityID: "b", Status: domain.HandleCompleted, Log: "AKOFLOW_METRIC loss=2"},
		{RunID: "run", ActivityID: "c", Status: domain.HandleCompleted, Log: "AKOFLOW_METRIC count=3"},
		{RunID: "run", ActivityID: "d", Status: domain.HandleCompleted, Log: "AKOFLOW_METRIC value=4"},
	}
	run := domain.ExecutionRun{ID: "run", Mode: domain.ExecutionModeReal}
	got := harnessObservation(run, workflow, handles, c.metricOrdinals(step))
	require.Equal(t, "mode=real completed=4 seconds=0 cost=0 activity[1].count=3 activity[2].score=1 activity[3].value=4 activity[2].loss=2", got)
}
