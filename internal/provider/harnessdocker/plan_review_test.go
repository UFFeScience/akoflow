package harnessdocker

import (
	"github.com/google/uuid"
	"os"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/application/harnessprovider"
	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/token"
	"github.com/stretchr/testify/require"
)

func TestLocalPlanReview(t *testing.T) {
	url := os.Getenv("AKOFLOW_TEST_CHAT_OLLAMA")
	if url == "" {
		t.Skip("optional Ollama test")
	}
	providers := harnessprovider.New(token.New(t.TempDir()))
	_, err := providers.Connect(t.Context(), "ollama", "", url)
	require.NoError(t, err)
	dec, err := providers.BindModel(t.Context(), "ollama", "qwen2.5:3b")
	require.NoError(t, err)
	ag, err := Open(t.Context(), "review-"+uuid.NewString(), dec)
	require.NoError(t, err)
	defer ag.Close()
	state := harness.State{Mode: "compose", Containers: []string{"alpine:3.20"}, Goal: "write 42 to a file", IsolatedActivities: true,
		History: []harness.History{{Activities: []harness.Activity{
			{Name: "write-42", Image: "alpine:3.20", Command: "printf '42' > file.txt"},
			{Name: "verify-file", Image: "alpine:3.20", Command: "cat file.txt", DependsOn: []string{"write-42"}},
		}, Assessment: "write 42 to a file", Observation: "Saved DAG with 2 activities. No execution requested."}},
		CheckOnly: true, StepsLeft: 7, ActivitiesLeft: 18, Profile: harness.Profiles()[0], MaxPerTemplate: 1}
	d, err := ag.Decide(state)
	require.NoError(t, err)
	require.True(t, d.Done)
}
