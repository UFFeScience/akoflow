package requests

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func isolatedFileFlow() WorkflowSpec {
	return WorkflowSpec{
		Image: "bash:5.2",
		Activities: []WorkflowActivity{
			{Name: "produce", Run: "echo \"$AKOFLOW_ITERATION\" > result", Outputs: map[string]FlowFile{"value": {Path: "result"}}},
			{Name: "between", Run: "true"},
			{Name: "consume", Run: "cat input", Inputs: map[string]FlowFile{"value": {Path: "input"}}},
		},
		Flow: &Flow{Steps: []Step{
			{ID: "source", Activity: "produce"},
			{Activity: "between"},
			{Activity: "consume", Inputs: map[string]string{"value": "steps.source.outputs.value"}},
		}},
	}
}

func TestIsolatedFlowBindsNamedInputToItsDirectProducer(t *testing.T) {
	spec := isolatedFileFlow()
	legacy, err := planFlow(spec)
	require.NoError(t, err)
	require.Equal(t, []string{legacy[1].Name}, legacy[2].DependsOn)
	for i := range spec.Activities {
		spec.Activities[i].Metadata = map[string]any{"isolatedActivity": true}
	}
	nodes, err := planFlow(spec)
	require.NoError(t, err)
	require.Equal(t, []string{nodes[1].Name, nodes[0].Name}, nodes[2].DependsOn)
	require.Equal(t, legacy[2].Command.Arguments, nodes[2].Command.Arguments)
	require.Equal(t, "0\n", runIsolatedStep(t, nodes[2], "s0/result", "0\n"))
}

func repeatFileFlow(until bool) WorkflowSpec {
	spec := isolatedFileFlow()
	steps := spec.Flow.Steps
	r := &Repeat{
		MaxIterations: 2, Steps: steps[:2],
		Outputs: map[string]string{"result": "steps.source.outputs.value"},
	}
	if until {
		spec.Activities = append(spec.Activities, WorkflowActivity{Name: "done", Run: "test \"$AKOFLOW_ITERATION\" = 1"})
		r.Until = &Step{Activity: "done"}
	}
	for i := range spec.Activities {
		spec.Activities[i].Metadata = map[string]any{"isolatedActivity": true}
	}
	spec.Flow.Steps = []Step{
		{ID: "loop", Repeat: r},
		{Activity: "between"},
		{Activity: "consume", Inputs: map[string]string{"value": "steps.loop.outputs.result"}},
	}
	return spec
}

func TestIsolatedRepeatBindsOutputFromLastIteration(t *testing.T) {
	nodes, err := planFlow(repeatFileFlow(false))
	require.NoError(t, err)
	require.Len(t, nodes, 6)
	require.Equal(t, []string{nodes[4].Name, nodes[2].Name}, nodes[5].DependsOn)
	require.Equal(t, "2\n", runIsolatedStep(t, nodes[5], "s0r0/result", "2\n"))
}

func TestIsolatedRepeatExportsSurviveSkippedIterations(t *testing.T) {
	nodes, err := planFlow(repeatFileFlow(true))
	require.NoError(t, err)
	require.Len(t, nodes, 8)
	for _, i := range []int{2, 5} {
		require.Equal(t, []string{nodes[i-1].Name, nodes[i-2].Name}, nodes[i].DependsOn)
	}
	require.Equal(t, []string{nodes[6].Name, nodes[5].Name}, nodes[7].DependsOn)
	// Simulate the supervisor bypassing a skipped second iteration. Only
	// the first terminal condition's exported file reaches the consumer.
	dir := t.TempDir()
	writeFlowInput(t, dir, "s0r0/result", "1\n")
	require.Contains(t, runFlowCommand(t, nodes[2], dir), "AKOFLOW_DECISION=0")
	const output = "s0ru/.ako-repeat-result"
	value, err := os.ReadFile(filepath.Join(dir, "flow-files", output))
	require.NoError(t, err)
	require.Equal(t, "1\n", runIsolatedStep(t, nodes[7], output, string(value)))
}

func runIsolatedStep(t *testing.T, node WorkflowActivity, path, value string) string {
	t.Helper()
	dir := t.TempDir()
	writeFlowInput(t, dir, path, value)
	return runFlowCommand(t, node, dir)
}

func writeFlowInput(t *testing.T, dir, path, value string) {
	t.Helper()
	file := filepath.Join(dir, "flow-files", path)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
	require.NoError(t, os.WriteFile(file, []byte(value), 0600))
}

func runFlowCommand(t *testing.T, node WorkflowActivity, dir string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), node.Command.Entrypoint, node.Command.Arguments...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}
