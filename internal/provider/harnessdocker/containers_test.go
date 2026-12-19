package harnessdocker

import (
	"bufio"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/application/harnessprovider"
	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/token"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func containerState() harness.State {
	return harness.State{
		Containers: []string{"alpine:3.20"}, Profile: harness.Profile{ID: "cautious"},
		Mode: "compose", MaxPerTemplate: 1, ActivitiesLeft: 1, StepsLeft: 1, SecondsLeft: 120,
		Goal:    "Create a single activity named greeting that writes hello to greeting.txt. Finish in this step.",
		History: []harness.History{},
	}
}

func TestContainerDecisionFormat(t *testing.T) {
	for _, invalid := range []string{
		`{"template":"catalog"}`,
		`{"name":"greeting","command":"echo hello","image":"alpine:3.20","template":"other"}`,
		`{"name":"greeting","command":"echo hello","image":"alpine:3.20","mounts":["/"]}`,
		`{"name":"greeting","command":["echo","hello"],"image":"alpine:3.20"}`,
	} {
		session := Session{in: &sink{}, out: bufio.NewScanner(strings.NewReader(`{"reason":"bad","actions":[` + invalid + `],"done":true}`))}
		_, err := session.Decide(containerState())
		require.ErrorIs(t, err, harness.ErrFormat)
	}
}

func TestContainerWorkerModes(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") == "" {
		t.Skip("requires a local Docker daemon")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	agent, err := Open(ctx, uuid.NewString(), nil)
	require.NoError(t, err)
	defer agent.Close()
	state := containerState()
	d, err := agent.Decide(state)
	require.NoError(t, err)
	nodes, err := state.Expand(d)
	require.NoError(t, err)
	require.True(t, d.Done)
	require.Len(t, nodes, 1)
	require.Equal(t, "check-1-alpine", nodes[0].Name)
	require.Contains(t, nodes[0].Command, "check-1-alpine.txt")

	model := func(_ context.Context, system, prompt string) (string, error) {
		require.Contains(t, system, "sh -c")
		require.Contains(t, prompt, "score=0.82")
		require.NotContains(t, prompt, "PRIVATE_HISTORY")
		require.NotContains(t, prompt, "readyNow")
		return `{"reason":"report","actions":[{"name":"report","image":"alpine:3.20","command":"cat score > report","dependsOn":["eval"],"repeat":2}],"done":true}`, nil
	}
	author, err := Open(ctx, uuid.NewString(), model)
	require.NoError(t, err)
	defer author.Close()
	state.Profile.ID, state.ActivitiesLeft, state.MaxPerTemplate = "parallel", 2, 2
	state.History = []harness.History{{
		Observation: "activity[1].score=0.82",
		Activities:  []harness.Activity{{Name: "eval", Template: "eval", Image: state.Containers[0], Command: "echo PRIVATE_HISTORY"}},
	}}
	d, err = author.Decide(state)
	require.NoError(t, err)
	nodes, err = state.Expand(d)
	require.NoError(t, err)
	require.Len(t, nodes, 2)
	require.Equal(t, "report-2", nodes[1].Name)
	require.Equal(t, "cat score > report", nodes[1].Command)
	require.Equal(t, []string{"eval"}, nodes[1].DependsOn)
}

// Optional local model check. Validate the proposed command without running it.
func TestContainerProposalOllama(t *testing.T) {
	model := os.Getenv("AKOFLOW_TEST_HARNESS_OLLAMA_MODEL")
	if model == "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_OLLAMA_MODEL to test a local model with the Docker worker")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	provider := harnessprovider.New(token.New(t.TempDir()))
	_, err := provider.Connect(ctx, harnessprovider.Ollama, "", "")
	require.NoError(t, err)
	complete, err := provider.BindModel(ctx, harnessprovider.Ollama, model)
	require.NoError(t, err)
	agent, err := Open(ctx, uuid.NewString(), complete)
	require.NoError(t, err)
	defer agent.Close()
	state := containerState()
	d, err := agent.Decide(state)
	require.NoError(t, err)
	nodes, err := state.Expand(d)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	require.Equal(t, "greeting", nodes[0].Name)
	require.Equal(t, state.Containers[0], nodes[0].Image)
	require.Contains(t, nodes[0].Command, "greeting.txt")
	require.Contains(t, nodes[0].Command, "hello")
	require.True(t, d.Done)
}
