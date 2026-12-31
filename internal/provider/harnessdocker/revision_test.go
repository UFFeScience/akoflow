package harnessdocker

import (
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/stretchr/testify/require"
)

func revisionState() harness.State {
	image := "alpine:3.20"
	return harness.State{
		Containers: []string{image}, Mode: "execute", Profile: harness.Profile{ID: "cautious"},
		MaxPerTemplate: 1, ActivitiesLeft: 1, StepsLeft: 1, SecondsLeft: 1763,
		Goal: "Gere duas atividades. Primeiro grave os números 4, 6 e 8, um por linha, em numeros.txt. " +
			"Depois leia esse arquivo na próxima atividade e some os valores com awk. Imprima a soma no formato AKOFLOW_METRIC count=valor calculado. Finalize após a segunda atividade.",
		Feedback: "O arquivo não tem cabeçalho. Some TODAS as linhas, incluindo a primeira. Remova a condição NR>1. " +
			"Use um único awk que acumula $1 e imprime a métrica count no END. Mantenha o arquivo numeros.txt e a dependência write-numbers.",
		Capacity: []harness.Capacity{{CPU: 2, MemoryBytes: 4 << 30, Count: 1}},
		History: []harness.History{{
			Observation: "mode=real completed=1 seconds=0.135 cost=0",
			Activities: []harness.Activity{{
				Name: "write-numbers", Template: "write-numbers", Image: image, Command: `printf '4\n6\n8' > numeros.txt`, DependsOn: []string{},
			}},
		}},
		PreviousProposal: []harness.Action{{
			Name: "sum-numbers", Image: image, DependsOn: []string{"write-numbers"},
			Command: `awk 'NR>1 {sum+=int($1)} END {print int(sum)}' numeros.txt | awk '{print "AKOFLOW_METRIC count="int($1)}'`,
		}},
	}
}

// These opt-in checks only validate proposals. No generated command runs.
func TestContainerReviewProposalOllama(t *testing.T) {
	agent := localAuthor(t)
	s := revisionState()
	d, err := agent.Decide(s)
	require.NoError(t, err)
	nodes, err := s.Expand(d)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	n := nodes[0]
	require.Equal(t, "sum-numbers", n.Name)
	require.Equal(t, []string{"write-numbers"}, n.DependsOn)
	require.Equal(t, 1, strings.Count(n.Command, "awk"))
	require.NotContains(t, n.Command, "NR>1")
	for _, expected := range []string{"$1", "END", "AKOFLOW_METRIC count=", "numeros.txt"} {
		require.Contains(t, n.Command, expected)
	}
	require.True(t, d.Done)
}

func TestContainerReviewTextProposalOllama(t *testing.T) {
	agent := localAuthor(t)
	s := containerState()
	s.PreviousProposal = []harness.Action{{Name: "greeting", Image: s.Containers[0], Command: "echo hello > greeting.txt"}}
	s.Feedback = "Use printf instead of echo and end the greeting with a newline. Keep the same filename and activity name."
	d, err := agent.Decide(s)
	require.NoError(t, err)
	nodes, err := s.Expand(d)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	n := nodes[0]
	require.Equal(t, "greeting", n.Name)
	require.Empty(t, n.DependsOn)
	require.Contains(t, n.Command, "printf")
	require.NotContains(t, n.Command, "sh -c")
	require.Contains(t, n.Command, "hello")
	require.Contains(t, n.Command, "greeting.txt")
	require.True(t, d.Done)
}
