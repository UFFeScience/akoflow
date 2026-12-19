package requests

import (
	"github.com/stretchr/testify/require"
	"os/exec"
	"strings"
	"testing"
)

func TestOperatorModes(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		count      int
	}{
		{"repeat", "before", 6}, {"repeat", "after", 6}, {"foreach", "range", 3}, {"foreach", "batch", 2},
		{"foreach", "parallel", 3}, {"foreach", "file", 1}, {"wait", "file", 3}, {"quorum", "any", 1}, {"quorum", "race", 1}, {"try", "compensate", 1},
	} {
		t.Run(tc.name+"/"+tc.mode, func(t *testing.T) {
			w := readOperator(t, "testdata/operators/"+tc.name+".yaml")
			i := 0
			if tc.name == "wait" {
				i = 1
			}
			step := &w.Spec.Flow.Steps[i]
			step.Mode = tc.mode
			switch tc.name {
			case "repeat":
				w.Spec.Activities = append(w.Spec.Activities, WorkflowActivity{Name: "check", Run: "exit 0"})
				step.Operator = "repeat"
				step.Condition = "check"
				step.MaxIterations = 3
				step.Steps = step.Repeat.Steps
				step.Repeat = nil
			case "foreach":
				switch tc.mode {
				case "file":
					step.Activity = "work"
					step.Steps = nil
					step.Items = nil
					step.File = "data"
				case "range":
					step.Items = nil
					step.End = 3
				case "batch":
					step.Size = 2
				}
			case "quorum":
				step.Minimum = 0
			case "wait":
				step.Timeout = "1s"
				step.Delay = ""
				step.File = "input"
			}
			d, err := w.Domain()
			require.NoError(t, err)
			require.Len(t, d.Version.Activities, tc.count)
			require.Equal(t, tc.mode, FromDomain(d).Spec.Flow.Steps[i].Mode)
			step.Mode = "unexpected"
			_, err = w.Domain()
			require.Error(t, err)
		})
	}
}
func TestFirstResultModes(t *testing.T) {
	for _, mode := range []string{"any", "race"} {
		w := readOperator(t, "testdata/operators/quorum.yaml")
		s := &w.Spec.Flow.Steps[0]
		s.Mode = mode
		s.Minimum = 0
		w.Spec.Activities[0].Run = "exit 7"
		w.Spec.Activities[1].Run = "sleep 0.2; exit 0"
		d, err := w.Domain()
		require.NoError(t, err)
		c := d.Version.Activities[0].Command
		cmd := exec.Command(c.Entrypoint, c.Arguments...)
		cmd.Dir = t.TempDir()
		err = cmd.Run()
		if mode == "race" {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}
func TestRetiredOperatorNames(t *testing.T) {
	for _, op := range strings.Fields("sequence parallel fork join all barrier group while until map range batch scatter dynamic " +
		"when filter fallback compensate event signal trigger retry timeout cache memoize reuse " +
		"incremental checkpoint resume break continue stop gather reduce sensor any race") {
		w := readOperator(t, "testdata/operators/foreach.yaml")
		w.Spec.Flow.Steps[0].Operator = op
		_, err := w.Domain()
		require.ErrorContains(t, err, "unknown operator", op)
	}
}
func TestLoopControlBelongsToActivity(t *testing.T) {
	for _, control := range []string{"continue", "break", "stop"} {
		w := readOperator(t, "testdata/operators/repeat.yaml")
		r := w.Spec.Flow.Steps[0].Repeat
		r.Steps[0].OnSuccess = control
		r.Steps = append(r.Steps, Step{Activity: "work"})
		d, err := w.Domain()
		require.NoError(t, err)
		require.Len(t, d.Version.Activities, 6)
		require.NotEmpty(t, d.Version.Activities[1].Metadata["flowGuards"])
	}
}

func TestModeAndControlValidation(t *testing.T) {
	bad := Step{OperatorSpec: OperatorSpec{Operator: "unknown"}}
	work := Step{Activity: "work"}
	for _, step := range []Step{
		{Activity: "work", OnSuccess: "bad"},
		{Activity: "work", OnSuccess: "break"},
		{OperatorSpec: OperatorSpec{Mode: "before"}},
		{Repeat: &Repeat{Steps: []Step{bad}}},
		{If: &work, Then: []Step{bad}},
		{If: &work, Else: []Step{bad}},
	} {
		w := readOperator(t, "testdata/operators/foreach.yaml")
		w.Spec.Flow.Steps = []Step{step}
		_, err := w.Domain()
		require.Error(t, err)
	}
	for _, spec := range []OperatorSpec{
		{Operator: "if"}, {Operator: "if", Condition: "work"},
		{Operator: "repeat", Condition: "work"},
		{Operator: "repeat", Mode: "before", Condition: "missing"},
		{Operator: "foreach", Mode: "file", File: "../invalid"},
		{Operator: "foreach", Mode: "file", File: "input"},
		{Operator: "foreach", Items: []any{"\x00"}},
		{Operator: "matrix", Parameters: map[string][]any{"rate": {"\x00"}}},
		{Operator: "matrix"},
		{Operator: "quorum", Mode: "any", Minimum: 1},
		{Operator: "quorum", Mode: "race"},
		{Operator: "wait", Mode: "file", File: "../invalid"},
		{Operator: "try", Steps: []Step{bad}},
		{Operator: "switch", Cases: map[string][]Step{"0": {bad}}},
		{Operator: "switch", Cases: map[string][]Step{"0": {work}}, Default: []Step{bad}},
	} {
		w := readOperator(t, "testdata/operators/foreach.yaml")
		s := Step{OperatorSpec: spec}
		if s.Operator == "if" {
			s.Then = []Step{bad}
		}
		if s.Operator == "foreach" || s.Operator == "matrix" {
			s.Steps = []Step{work}
		}
		if s.Operator == "switch" {
			s.Activity = "work"
		}
		w.Spec.Flow.Steps = []Step{s}
		_, err := w.Domain()
		require.Error(t, err, s.Operator)
	}
}
func TestCanonicalDecisionAndRepeat(t *testing.T) {
	w := readOperator(t, "testdata/operators/if.yaml")
	s := &w.Spec.Flow.Steps[0]
	s.Operator = "if"
	s.Condition = s.If.Activity
	s.If = nil
	w.Spec.Flow.Steps = []Step{{OperatorSpec: OperatorSpec{Operator: "repeat", Steps: []Step{*s}, MaxIterations: 2}}}
	d, err := w.Domain()
	require.NoError(t, err)
	require.Len(t, d.Version.Activities, 6)
	w.Spec.Flow.Placement = "shared"
	_, err = w.Domain()
	require.Error(t, err)
}
