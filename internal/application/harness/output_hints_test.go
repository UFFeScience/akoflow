package harness

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOutputHintsInspectOnlyLiteralStdoutRedirections(t *testing.T) {
	for _, tc := range []struct {
		command string
		names   []string
	}{
		{"printf ok > report.txt && echo next >> report.txt && printf hi 1> 'other.csv'", []string{"report.txt", "other.csv"}},
		{`echo x>"numbers.txt"; echo y 2>errors.log`, []string{"numbers.txt"}},
		{`echo output > /absolute && echo hi > ../other && echo value > "$VARIABLE"`, nil},
		{`echo '> argument.txt' # > commented.txt`, nil},
		{`echo $(echo > nested.txt) && echo y > "$VAR.txt"`, nil},
		{`setup() { echo y > hidden.txt; }`, nil},
		{`echo x > bad.txt && (`, nil},
		{`echo x > "bad name.txt"`, nil},
	} {
		require.Equal(t, tc.names, redirectedOutputs(tc.command), tc.command)
	}
	var script strings.Builder
	for i := range 20 {
		fmt.Fprintf(&script, "echo hi > file-%d\n", i)
	}
	require.Len(t, redirectedOutputs(script.String()), 16)
}

func TestOutputHintsRetainOnlyNamesPresentBeforeAndAfterReview(t *testing.T) {
	for _, tc := range []struct {
		approved string
		want     []string
	}{
		{"echo PRIVATE > renamed.txt", nil},
		{"echo PRIVATE > renamed.txt # > first.txt", nil},
		{"echo PRIVATE >> second.txt && echo hi > renamed.txt", []string{"second.txt"}},
		{"echo PRIVATE > second.txt && echo hi > first.txt", []string{"first.txt", "second.txt"}},
		{"echo PRIVATE > first.txt && (", nil},
	} {
		a := Activity{Name: "task", Command: tc.approved, ProposedCommand: "echo original > first.txt && echo hi > second.txt"}
		raw := History{Activities: []Activity{a}, Observation: "count=1"}
		h := raw.forModel()
		require.Equal(t, a, raw.Activities[0])
		require.Equal(t, "count=1", h.Observation)
		require.Empty(t, h.Activities[0].Command)
		require.Empty(t, h.Activities[0].ProposedCommand)
		require.ElementsMatch(t, tc.want, h.Activities[0].OutputFiles)
		if len(tc.want) > 0 {
			require.Equal(t, tc.want, h.Activities[0].OutputFiles)
		}
		encoded, err := json.Marshal(raw)
		require.NoError(t, err)
		for _, hidden := range []string{"renamed.txt", "PRIVATE", "original", "command", "proposedCommand"} {
			require.NotContains(t, string(encoded), hidden)
		}
		filtered, err := json.Marshal(h)
		require.NoError(t, err)
		require.JSONEq(t, string(filtered), string(encoded))
	}
}

func TestCoordinatorNeverExposesRenamedOutputsToAgent(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	input := make(chan State, 1)
	task := revisionTask(func(s State) (Decision, error) {
		if len(s.History) > 0 {
			input <- s
		}
		return proposalFor(s)
	})
	r, err := c.Start(t.Context(), revisionGoal(), task)
	require.NoError(t, err)
	j.next(t)
	edit := CommandEdit{Name: "prepare", Command: "echo PRIVATE > renamed.txt"}
	require.NoError(t, c.Approve(t.Context(), r.ID, 1, edit))
	next := j.next(t)
	require.Equal(t, edit.Command, next.Steps[0].Activities[0].Command)
	require.Equal(t, "echo original > sample", next.Steps[0].Activities[0].ProposedCommand)
	state := <-input
	require.Empty(t, state.History[0].Activities[0].OutputFiles)
	worker, err := json.Marshal(state)
	require.NoError(t, err)
	for _, hidden := range []string{"sample", "PRIVATE", "renamed.txt", "proposedCommand", "command"} {
		require.NotContains(t, string(worker), hidden)
	}
	require.Contains(t, string(worker), "prepare")
	require.Contains(t, string(worker), "score=0.9")
}
