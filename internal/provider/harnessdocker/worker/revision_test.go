package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRevisionPromptSeparatesPriorOutputsAndPendingActions(t *testing.T) {
	const input = `{"state":{
		"containers":["alpine:3.20"], "goal":"sum the rows", "feedback":"include row 1",
		"stepsLeft":1, "activitiesLeft":1, "profile":{"id":"cautious"},
		"history":[{"activities":[{"name":"prepare","outputFiles":["rows"],
			"command":"echo PRIVATE_EDIT > rows && echo private > private.txt","proposedCommand":"echo ORIGINAL > rows"}],"observation":"count=3"}],
		"previousProposal":[{"name":"sum","image":"alpine:3.20","dependsOn":["prepare"],"command":"awk 'NR>1' rows"}]
	}}`
	var out bytes.Buffer
	require.ErrorIs(t, serve(strings.NewReader(input), &out), io.EOF)
	require.Contains(t, out.String(), "NR>1")
	require.NotContains(t, out.String(), "PRIVATE_EDIT")
	require.NotContains(t, out.String(), "private.txt")
	require.NotContains(t, out.String(), "ORIGINAL")
	var request struct {
		System string
		Prompt snapshot
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &request))
	require.Contains(t, request.System, "Revise previousProposal")
	require.Contains(t, request.System, "exactly one action")
	require.Contains(t, request.System, "final step")
	require.Equal(t, "include row 1", request.Prompt.Feedback)
	require.Len(t, request.Prompt.PreviousProposal, 1)
	require.Equal(t, "sum", request.Prompt.PreviousProposal[0].Name)
	require.Equal(t, []string{"prepare"}, request.Prompt.PreviousProposal[0].DependsOn)
	require.Empty(t, request.Prompt.History)
	require.Equal(t, []string{"rows"}, request.Prompt.Completed["prepare"])
	require.Equal(t, []string{"count=3"}, request.Prompt.Observations)
}

func TestRevisionExamplesAreStrictDecisionJSON(t *testing.T) {
	for _, example := range []string{reviseFirstExample, reviseFileExample} {
		_, data, found := strings.Cut(example, "\n{")
		require.True(t, found)
		var result struct {
			Actions []struct {
				Name, Image, Command string
				DependsOn            []string
			}
			Reason string
			Done   bool
		}
		dec := json.NewDecoder(strings.NewReader("{" + data))
		dec.DisallowUnknownFields()
		require.NoError(t, dec.Decode(&result))
		require.ErrorIs(t, dec.Decode(new(any)), io.EOF)
		require.NotEmpty(t, result.Reason)
		require.Len(t, result.Actions, 1)
		require.NotEmpty(t, result.Actions[0].Command)
	}
	first := revisionRules(snapshot{StepsLeft: 2, ActivitiesLeft: 3})
	require.Contains(t, first, "dependsOn=[]")
	require.NotContains(t, first, "final step")
}
