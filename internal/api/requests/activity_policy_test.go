package requests

import (
	"github.com/stretchr/testify/require"
	"os"
	"os/exec"
	"testing"
)

func TestActivityPolicies(t *testing.T) {
	w := readOperator(t, "testdata/operators/repeat.yaml")
	a := &w.Spec.Activities[0]
	a.Execution = &ExecutionSettings{Retry: &RetrySettings{Attempts: 2, Delay: "1ms"}}
	a.Run = `[ "$AKOFLOW_ATTEMPT" = 2 ] || exit 7; cat data`
	a.Cache = &CacheSettings{Enabled: true, Strategy: "inputs", Inputs: []string{"data"}}
	d, err := w.Domain()
	require.NoError(t, err)
	require.Len(t, d.Version.Activities, 3)
	require.NotEmpty(t, d.Version.Activities[0].Metadata["activitySettings"])
	require.Equal(t, a.Run, FromDomain(d).Spec.Activities[0].Run)
	w.Spec.Flow = nil
	d, err = w.Domain()
	require.NoError(t, err)
	require.Len(t, d.Version.Activities, 1)
	restored := FromDomain(d)
	require.Equal(t, a.Run, restored.Spec.Activities[0].Run)
	require.Equal(t, a.Execution, restored.Spec.Activities[0].Execution)
	_, err = restored.Domain()
	require.NoError(t, err)
	c := d.Version.Activities[0].Command
	dir := t.TempDir()
	run := func() string {
		cmd := exec.Command(c.Entrypoint, c.Arguments...)
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, string(output))
		return string(output)
	}
	require.NoError(t, os.WriteFile(dir+"/data", []byte("first"), 0600))
	require.Contains(t, run(), "Attempt 2/2\nfirst")
	require.Equal(t, "Cache-hit\nfirst", run())
	require.NoError(t, os.WriteFile(dir+"/data", []byte("changed"), 0600))
	require.Contains(t, run(), "Attempt 2/2\nchanged")
}
func TestPolicyValidation(t *testing.T) {
	for _, a := range []WorkflowActivity{
		{Execution: &ExecutionSettings{Retry: &RetrySettings{Attempts: 101}}},
		{Execution: &ExecutionSettings{Timeout: "abc"}},
		{Cache: &CacheSettings{Enabled: true, Key: "../bad"}},
		{Recovery: &RecoverySettings{Mode: "invalid", Key: "x"}},
	} {
		_, err := a.policyScript("true")
		require.Error(t, err)
	}
}

func TestWorkspacePolicies(t *testing.T) {
	dir := t.TempDir()
	run := func(a WorkflowActivity, script string, wantFailure bool) string {
		cmd, err := a.policyScript(script)
		require.NoError(t, err)
		c := exec.Command("sh", "-c", cmd)
		c.Dir = dir
		out, err := c.CombinedOutput()
		if wantFailure {
			require.Error(t, err)
		} else {
			require.NoError(t, err, string(out))
		}
		return string(out)
	}
	for _, strategy := range []string{"memoize", "key", "incremental", "inputs", ""} {
		a := WorkflowActivity{Name: "test", Cache: &CacheSettings{Enabled: true, Strategy: strategy, Key: "k" + strategy}}
		run(a, "exit 5", true)
		require.Equal(t, "one", run(a, "printf one", false))
		require.Contains(t, run(a, "printf one", false), "Cache-hit")
	}
	a := WorkflowActivity{Recovery: &RecoverySettings{Mode: "checkpoint", Key: "result"}}
	require.Equal(t, "saved", run(a, "printf saved", false))
	a.Recovery.Mode = "resume"
	require.Contains(t, run(a, "exit 5", false), "saved")
	a = WorkflowActivity{Cache: &CacheSettings{Enabled: true, Strategy: "reuse", Key: "result"}}
	require.Equal(t, "saved", run(a, "exit 5", false))
	a.Cache.Key = "missing"
	run(a, "echo wrong", true)
	a = WorkflowActivity{Execution: &ExecutionSettings{Timeout: "1s"}}
	run(a, "sleep 3", true)
}
func TestPolicyErrors(t *testing.T) {
	for _, a := range []WorkflowActivity{
		{Cache: &CacheSettings{Enabled: true, Strategy: "bad"}},
		{Cache: &CacheSettings{Enabled: true, Key: "sample", Inputs: []string{"../sample"}}},
		{Cache: &CacheSettings{Enabled: true}, ExpectedOutputs: []string{"out"}},
		{Cache: &CacheSettings{Enabled: true}, Recovery: &RecoverySettings{}},
		{Execution: &ExecutionSettings{Retry: &RetrySettings{Attempts: 2, Delay: "later"}}},
	} {
		_, err := a.policyScript("true")
		require.Error(t, err)
	}
}

func TestNativePolicyCommand(t *testing.T) {
	w := readOperator(t, "testdata/operators/foreach.yaml")
	a := &w.Spec.Activities[0]
	a.Run = ""
	a.Execution = &ExecutionSettings{Retry: &RetrySettings{Attempts: 2}}
	_, err := w.Domain()
	require.Error(t, err)
	a.Command.Entrypoint = "printf"
	a.Command.Arguments = []string{"%s", "it's literal $(false)"}
	_, err = w.Domain()
	require.Error(t, err)
	w.Spec.Flow = nil
	d, err := w.Domain()
	require.NoError(t, err)
	c := d.Version.Activities[0].Command
	out, err := exec.Command(c.Entrypoint, c.Arguments...).Output()
	require.NoError(t, err)
	require.Equal(t, a.Command.Arguments[1], string(out))
	require.Equal(t, a.Command.Arguments, FromDomain(d).Spec.Activities[0].Command.Arguments)
	a.Execution.Timeout = "negative"
	_, err = w.Domain()
	require.Error(t, err)
	a.Execution = nil
	for _, key := range []string{"activitySettings", "flowGuards", "bashFlowSource", "scheduleTemplates"} {
		a.Metadata = map[string]any{key: "invalid"}
		_, err = w.Domain()
		require.Error(t, err)
	}
	a.Metadata = nil
	a.Inputs = map[string]FlowFile{"data": {Path: "bound.txt"}}
	_, err = w.Domain()
	require.Error(t, err)
	a.Cache = &CacheSettings{Enabled: true, Strategy: "inputs"}
	script, err := a.policyScript("true")
	require.NoError(t, err)
	require.Contains(t, script, "bound.txt")
}
