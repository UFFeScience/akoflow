package requests

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func readOperator(t *testing.T, path string) Workflow {
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc any
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	data, err := json.Marshal(doc)
	require.NoError(t, err)
	var w Workflow
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&w))
	return w
}
func TestOperatorExamples(t *testing.T) {
	paths, err := filepath.Glob("testdata/operators/*.yaml")
	require.NoError(t, err)
	require.Len(t, paths, 12)
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			w := readOperator(t, path)
			d, err := w.Domain()
			require.NoError(t, err)
			require.NotEmpty(t, d.Version.Activities)
			dir := t.TempDir()
			results := map[string]string{}
			log := ""
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			for _, a := range d.Version.Activities {
				guards, _ := a.Metadata["flowGuards"].(string)
				skip := false
				for _, guard := range strings.Fields(guards) {
					name, v, _ := strings.Cut(guard, "=")
					codes, inv := strings.CutPrefix(v, "!")
					if results[name] == "" || slices.Contains(strings.Split(codes, ","), results[name]) == inv {
						skip = true
						break
					}
				}
				if skip {
					continue
				}
				if a.Metadata["flowWebhookFields"] != nil {
					a.Command.Arguments = append(a.Command.Arguments, "akoflow-webhook", `{"batch":"A","count":3,"approved":true}`)
				}
				cmd := exec.CommandContext(ctx, a.Command.Entrypoint, a.Command.Arguments...)
				cmd.Dir = dir
				out, err := cmd.CombinedOutput()
				log += string(out)
				if w.Name == "example-compensate" {
					require.Error(t, err)
				} else {
					require.NoError(t, err, log)
				}
				for _, line := range strings.Split(string(out), "\n") {
					if v, ok := strings.CutPrefix(line, "AKOFLOW_DECISION="); ok {
						results[a.Name] = v
					}
				}
			}
			require.NotContains(t, log, "unbound variable")
			checkOperatorLog(t, strings.TrimSuffix(filepath.Base(path), ".yaml"), log, dir)
			exported := PortableWorkflow(d)
			require.Equal(t, w.Spec.Flow, exported.Spec.Flow)
			_, err = exported.Domain()
			require.NoError(t, err)
		})
	}
}
func checkOperatorLog(t *testing.T, op, log, dir string) {
	switch op {
	case "webhook":
		require.Contains(t, log, "Received webhook.json")
	case "approval", "wait":
		require.Contains(t, log, op+" released")
	case "quorum":
		require.Contains(t, log, "join 2")
	case "matrix":
		require.ElementsMatch(t, []string{"1 a", "1 b", "2 a", "2 b"}, strings.Split(strings.TrimSpace(log), "\n"))
	case "repeat", "pipeline", "foreach":
		require.Equal(t, 3, strings.Count(log, "work"))
	case "switch", "if":
		require.Equal(t, 1, strings.Count(log, "work"))
		require.NotContains(t, log, "done")
	default:
		require.Contains(t, log, "work")
		require.Contains(t, log, "done")
	}
}
func TestInvalidOperators(t *testing.T) {
	for _, op := range strings.Fields("unknown switch while until foreach matrix parallel map scatter gather " +
		"reduce pipeline batch when filter break continue any quorum race join retry timeout checkpoint wait sensor event webhook approval signal trigger subworkflow dynamic cache memoize reuse incremental resume") {
		t.Run(op, func(t *testing.T) {
			w := readOperator(t, "testdata/operators/foreach.yaml")
			w.Spec.Flow.Steps = []Step{{OperatorSpec: OperatorSpec{Operator: op}}}
			_, err := w.Domain()
			require.Error(t, err)
		})
	}
}

func TestOperatorFailures(t *testing.T) {
	for _, op := range []string{"quorum", "try"} {
		t.Run(op, func(t *testing.T) {
			w := readOperator(t, "testdata/operators/"+op+".yaml")
			for i := range w.Spec.Activities {
				a := &w.Spec.Activities[i]
				a.Run = "exit 9"
			}
			d, err := w.Domain()
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			dir := t.TempDir()
			for _, a := range d.Version.Activities {
				cmd := exec.CommandContext(ctx, a.Command.Entrypoint, a.Command.Arguments...)
				cmd.Dir = dir
				_, err = cmd.CombinedOutput()
				if err != nil {
					break
				}
			}
			require.NoError(t, ctx.Err())
			require.Error(t, err)
		})
	}
}
func TestOperatorValidation(t *testing.T) {
	cases := []OperatorSpec{
		{Operator: "foreach", Mode: "range", End: 10001}, {Operator: "matrix", Parameters: map[string][]any{"bad-key": {1}}},
		{Operator: "matrix", Parameters: map[string][]any{"key": {1}, "KEY": {2}}},
		{Operator: "switch", Cases: map[string][]Step{"256": {{Activity: "work"}}}},
		{Operator: "quorum", Minimum: 3}, {Operator: "parallel", MaxParallel: -1},
		{Operator: "foreach", Mode: "batch", Size: -1},
		{Operator: "subworkflow", Reference: "missing"}, {Operator: "wait", Mode: "file", File: "valid", Timeout: "invalid"},
		{Operator: "trigger", Reference: "missing"}, {Operator: "try", Catch: []Step{{Activity: "missing"}}},
		{Operator: "try", Finally: []Step{{Activity: "missing"}}}, {Operator: "map", Items: []any{}},
	}
	for _, item := range cases {
		t.Run(item.Operator, func(t *testing.T) {
			w := readOperator(t, "testdata/operators/foreach.yaml")
			item.Steps = []Step{{Activity: "work"}}
			w.Spec.Flow.Steps = []Step{{Activity: "work", OperatorSpec: item}}
			_, err := w.Domain()
			require.Error(t, err)
		})
	}
}
func TestOperatorDataIsQuoted(t *testing.T) {
	w := readOperator(t, "testdata/operators/foreach.yaml")
	value := "' $(touch unsafe) ; echo \"x\""
	w.Spec.Flow.Steps[0].Items = []any{value}
	d, err := w.Domain()
	require.NoError(t, err)
	a := d.Version.Activities[0]
	cmd := exec.Command(a.Command.Entrypoint, a.Command.Arguments...)
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	require.NoError(t, err)
	require.Contains(t, string(out), value)
}

func TestDistributedJoin(t *testing.T) {
	w := readOperator(t, "testdata/operators/quorum.yaml")
	require.Len(t, w.Spec.Activities, 3)
	require.Equal(t, 2, w.Spec.Flow.Steps[0].Minimum)
	d, err := w.Domain()
	require.NoError(t, err)
	require.Len(t, d.Version.Activities, 4)
	require.Len(t, d.Version.Dependencies, 3)
	for i, dep := range d.Version.Dependencies {
		require.Equal(t, d.Version.Activities[3].ID, dep.ActivityID)
		require.Equal(t, d.Version.Activities[i].ID, dep.DependsOnActivityID)
	}
}

func TestIsolatedQuorumTallyDependsOnEveryVote(t *testing.T) {
	w := readOperator(t, "testdata/operators/quorum.yaml")
	w.Spec.Flow.Steps[0].MaxParallel = 1
	for i := range w.Spec.Activities {
		w.Spec.Activities[i].Metadata = map[string]any{"isolatedActivity": true}
	}
	d, err := w.Domain()
	require.NoError(t, err)
	votes := d.Version.Activities[:3]
	tally := d.Version.Activities[3]
	var parents []string
	for _, edge := range d.Version.Dependencies {
		if edge.ActivityID == tally.ID {
			parents = append(parents, edge.DependsOnActivityID)
		}
	}
	require.ElementsMatch(t, []string{votes[0].ID, votes[1].ID, votes[2].ID}, parents)
	require.Len(t, d.Version.Dependencies, 5)
}

func TestQuorumExampleThreshold(t *testing.T) {
	for _, minimum := range []int{2, 3} {
		w := readOperator(t, "testdata/operators/quorum.yaml")
		w.Spec.Flow.Steps[0].Minimum = minimum
		d, err := w.Domain()
		require.NoError(t, err)
		dir := t.TempDir()
		for i, a := range d.Version.Activities {
			cmd := exec.Command(a.Command.Entrypoint, a.Command.Arguments...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if i == 3 && minimum == 3 {
				require.Error(t, err)
			} else {
				require.NoError(t, err, string(out))
			}
			want := []string{"AKOFLOW_DECISION=0", "AKOFLOW_DECISION=0", "AKOFLOW_DECISION=1", "join 2"}
			require.Contains(t, string(out), want[i])
		}
	}
}

func TestQuorumAcceptsPartialSuccess(t *testing.T) {
	w := readOperator(t, "testdata/operators/quorum.yaml")
	w.Spec.Flow.Steps[0].Minimum = 1
	w.Spec.Activities[0].Run = "exit 7"
	d, err := w.Domain()
	require.NoError(t, err)
	dir := t.TempDir()
	for i, a := range d.Version.Activities {
		cmd := exec.Command(a.Command.Entrypoint, a.Command.Arguments...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		if i == 0 {
			require.Contains(t, string(out), "AKOFLOW_DECISION=7")
		}
		if i == 3 {
			require.Contains(t, string(out), "join 1")
		}
	}
}

func TestJoinLimitsAndValidation(t *testing.T) {
	w := readOperator(t, "testdata/operators/quorum.yaml")
	step := &w.Spec.Flow.Steps[0]
	step.MaxParallel = 1
	d, err := w.Domain()
	require.NoError(t, err)
	require.Len(t, d.Version.Dependencies, 3)
	require.Equal(t, d.Version.Activities[0].ID, d.Version.Dependencies[0].DependsOnActivityID)
	for _, mutate := range []func(*Step){
		func(s *Step) { s.MaxParallel = -1 },
		func(s *Step) { s.Steps[0].Operator = "map" },
		func(s *Step) { s.Steps[0].Activity = "absent" },
		func(s *Step) { s.ID = "sensor-a" },
		func(s *Step) { s.Minimum = 4 },
	} {
		sample := readOperator(t, "testdata/operators/quorum.yaml")
		mutate(&sample.Spec.Flow.Steps[0])
		_, err = sample.Domain()
		require.Error(t, err)
	}
}

func TestWebhookCompatibilityAndValidation(t *testing.T) {
	w := readOperator(t, "testdata/webhook-empty.yaml")
	d, err := w.Domain()
	require.NoError(t, err)
	require.Nil(t, d.Version.Activities[1].Metadata["flowWebhookFields"])
	for _, change := range []func(*Step){
		func(s *Step) { s.WebhookFields["invalid name"] = "string" },
		func(s *Step) { s.WebhookFields["a"] = "unknown" },
		func(s *Step) { s.Activity = "missing" },
		func(s *Step) { s.Operator = "signal" },
		func(s *Step) { s.ID = "work" },
		func(s *Step) {
			for i := range 65 {
				s.WebhookFields[strings.Repeat("x", i+1)] = "string"
			}
		},
	} {
		w = readOperator(t, "testdata/operators/webhook.yaml")
		change(&w.Spec.Flow.Steps[1])
		_, err = w.Domain()
		require.Error(t, err)
	}
	w = readOperator(t, "testdata/operators/webhook.yaml")
	w.Spec.Flow.Steps[1].Activity = ""
	_, err = w.Domain()
	require.NoError(t, err)
}

func TestIsolatedCollectionLimitsScheduleWithoutSharingLanes(t *testing.T) {
	for _, op := range []string{"foreach", "matrix", "pipeline"} {
		w := readOperator(t, "testdata/operators/"+op+".yaml")
		w.Spec.Flow.Steps[0].MaxParallel = 1
		for i := range w.Spec.Activities {
			w.Spec.Activities[i].Metadata = map[string]any{"isolatedActivity": true}
		}
		d, err := w.Domain()
		require.NoError(t, err)
		wait, transfers := 0, 0
		for _, edge := range d.Version.Dependencies {
			if edge.TransfersWorkspace() {
				transfers++
			} else {
				wait++
			}
		}
		if op == "pipeline" {
			require.Equal(t, 3, transfers)
		} else {
			require.Zero(t, transfers)
		}
		require.Equal(t, len(d.Version.Activities)-1-transfers, wait)
	}
}
