package requests

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func exampleFlow(t *testing.T) Workflow {
	b, err := os.ReadFile("testdata/bash-flow.yaml")
	require.NoError(t, err)
	var doc any
	require.NoError(t, yaml.Unmarshal(b, &doc))
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	var w Workflow
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&w))
	w.Spec.Flow.Placement = "shared"
	return w
}
func TestBashFlow(t *testing.T) {
	for _, tc := range []struct {
		name, threshold, want string
		limit, count          int
	}{
		{"review", "97", "Activity revisar", 5, 3}, {"publish", "95", "Activity publicar", 5, 3}, {"limit", "97", "Activity revisar", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := exampleFlow(t)
			w.Spec.Activities[2].Run = strings.ReplaceAll(w.Spec.Activities[2].Run, "97", tc.threshold)
			w.Spec.Flow.Steps[0].Repeat.MaxIterations = tc.limit
			d, err := w.Domain()
			require.NoError(t, err)
			require.Equal(t, w, PortableWorkflow(d))
			cmd := d.Version.Activities[0].Command
			out, err := exec.Command(cmd.Entrypoint, cmd.Arguments...).CombinedOutput()
			require.NoError(t, err, string(out))
			require.Equal(t, tc.count, strings.Count(string(out), "Iteration ajustar"))
			require.Contains(t, string(out), tc.want)
		})
	}
}
func TestFlowErrors(t *testing.T) {
	for _, modify := range []func(*Workflow){
		func(w *Workflow) { w.Spec.Activities[0].DependsOn = []string{"revisar"} },
		func(w *Workflow) { w.Spec.Flow.Steps[0].Repeat.MaxIterations = 0 },
		func(w *Workflow) { w.Spec.Flow.Steps[1].If.Activity = "unknown" },
		func(w *Workflow) { w.Spec.Triggers[0].Schedule.Cron = "70 0 * * *" },
		func(w *Workflow) { w.Spec.Flow.Steps[1].If.Inputs["score"] = "missing" },
	} {
		w := exampleFlow(t)
		modify(&w)
		_, err := w.Domain()
		require.Error(t, err)
	}
	for i, code := range []string{"1", "2", "3"} {
		w := exampleFlow(t)
		w.Spec.Activities[i].Run = "exit " + code
		d, err := w.Domain()
		require.NoError(t, err)
		cmd := d.Version.Activities[0].Command
		out, err := exec.Command(cmd.Entrypoint, cmd.Arguments...).CombinedOutput()
		require.Error(t, err)
		require.NotContains(t, string(out), "Activity revisar")
	}
}

func TestRecurringDAGPreservesDependencies(t *testing.T) {
	w := exampleFlow(t)
	w.Spec.Flow = nil
	w.Spec.Activities = []WorkflowActivity{
		{Name: "first", Run: "echo first"},
		{Name: "second", Run: "echo second", DependsOn: []string{"first"}},
	}
	w.Spec.Triggers[0].Schedule.Cron = "30 10 * * 2"
	d, err := w.Domain()
	require.NoError(t, err)
	require.Len(t, d.Version.Dependencies, 1)
	exported := PortableWorkflow(d)
	require.Equal(t, w.Spec.Triggers, exported.Spec.Triggers)
	require.Equal(t, []string{"first"}, exported.Spec.Activities[1].DependsOn)
	require.Nil(t, exported.Spec.Flow)
	_, err = exported.Domain()
	require.NoError(t, err)
}

func TestFixedRepeatAndMissingOutput(t *testing.T) {
	w := exampleFlow(t)
	w.Spec.Flow.Steps[0].Repeat.Until = nil
	d, err := w.Domain()
	require.NoError(t, err)
	cmd := d.Version.Activities[0].Command
	out, err := exec.Command(cmd.Entrypoint, cmd.Arguments...).CombinedOutput()
	require.NoError(t, err)
	require.Equal(t, 5, strings.Count(string(out), "Iteration ajustar"))
	w.Spec.Activities[0].Run = "if [ \"$AKOFLOW_ITERATION\" = 1 ]; then echo 91 >score.txt; fi"
	d, err = w.Domain()
	require.NoError(t, err)
	cmd = d.Version.Activities[0].Command
	out, err = exec.Command(cmd.Entrypoint, cmd.Arguments...).CombinedOutput()
	require.Error(t, err)
	require.NotContains(t, string(out), "Iteration ajustar 3")
}

func TestNamedBlockJoinsDAG(t *testing.T) {
	b, err := os.ReadFile("testdata/flow-dag.yaml")
	require.NoError(t, err)
	var doc any
	require.NoError(t, yaml.Unmarshal(b, &doc))
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	var w Workflow
	require.NoError(t, json.Unmarshal(raw, &w))
	d, err := w.Domain()
	require.NoError(t, err)
	require.Len(t, d.Version.Activities, 18)
	require.Len(t, d.Version.Dependencies, 18)
	require.Equal(t, w, PortableWorkflow(d))
	for _, bad := range []string{"finalizar", "unknown", "processar", "ajuste", "validar"} {
		w.Spec.Flow.DependsOn = []string{"validar", bad}
		_, err = w.Domain()
		require.Error(t, err)
	}
}

func TestDistributedFlowFilesAndBranches(t *testing.T) {
	for _, tc := range []struct{ threshold, branch string }{{"97", "revisar"}, {"95", "publicar"}} {
		t.Run(tc.branch, func(t *testing.T) {
			w := exampleFlow(t)
			w.Spec.Flow.Placement = ""
			w.Spec.Activities[2].Run = strings.ReplaceAll(w.Spec.Activities[2].Run, "97", tc.threshold)
			d, err := w.Domain()
			require.NoError(t, err)
			dir := t.TempDir()
			results := map[string]string{}
			var executed []string
			for _, a := range d.Version.Activities {
				skip := false
				for _, guard := range strings.Fields(a.Metadata["flowGuards"].(string)) {
					name, value, _ := strings.Cut(guard, "=")
					if results[name] != value {
						skip = true
					}
				}
				if skip {
					continue
				}
				cmd := exec.Command(a.Command.Entrypoint, a.Command.Arguments...)
				cmd.Dir = dir
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, string(out))
				executed = append(executed, a.Metadata["flowActivity"].(string))
				if _, value, found := strings.Cut(string(out), "AKOFLOW_DECISION="); found {
					results[a.Name] = strings.TrimSpace(value)
				}
			}
			require.Equal(t, []string{"processar", "avaliar-convergencia", "processar", "avaliar-convergencia", "processar", "avaliar-convergencia", "decidir-publicacao", tc.branch}, executed)
		})
	}
}
