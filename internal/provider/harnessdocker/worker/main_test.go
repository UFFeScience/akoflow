package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConversation(t *testing.T) {
	const state = `{"profile":{"id":"cautious"},"goal":"try","activitiesLeft":3,"maxPerTemplate":1,"catalog":[{"name":"a"},{"name":"b"},{"name":"c","dependsOn":["a"]}]}`
	var out bytes.Buffer
	err := serve(strings.NewReader(`{"builtin":true,"state":`+state+`}{"builtin":false,"state":`+state+`}`), &out)
	require.ErrorIs(t, err, io.EOF)
	var p plan
	dec := json.NewDecoder(&out)
	require.NoError(t, dec.Decode(&p))
	require.Equal(t, []action{{Template: "a"}}, p.Actions)
	require.False(t, p.Done)
	var q struct {
		System string
		Prompt struct{ ReadyNow []string }
	}
	require.NoError(t, dec.Decode(&q))
	require.Contains(t, q.System, "goal")
	require.Equal(t, []string{"a", "b"}, q.Prompt.ReadyNow)
}

func TestParallelAndBounded(t *testing.T) {
	var s snapshot
	require.NoError(t, json.Unmarshal([]byte(`{"profile":{"id":"parallel"},"history":[{"activities":[{"template":"a"}]}],"catalog":[{"name":"a"},{"name":"b","dependsOn":["a"]},{"name":"c","dependsOn":["a"]}],"activitiesLeft":2}`), &s))
	p := baseline(s)
	require.True(t, p.Done)
	require.Equal(t, []action{{Template: "b"}, {Template: "c"}}, p.Actions)
	s.ActivitiesLeft = 1
	s.Profile.ID = "balanced"
	require.Len(t, baseline(s).Actions, 1)
}
