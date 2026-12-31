package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestHarnessOllamaCompose(t *testing.T) {
	data, err := os.ReadFile("../../docker-compose.yml")
	require.NoError(t, err)
	var stack struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
			ExtraHosts  []string          `yaml:"extra_hosts"`
		} `yaml:"services"`
	}
	require.NoError(t, yaml.Unmarshal(data, &stack))
	daemon := stack.Services["akoflow-server"]
	require.Contains(t, daemon.ExtraHosts, "host.docker.internal:host-gateway")
	require.Equal(t, "${AKOFLOW_OLLAMA_URL:-}", daemon.Environment["AKOFLOW_OLLAMA_URL"])
	require.NotContains(t, stack.Services["buildkitd"].Environment, "AKOFLOW_OLLAMA_URL")
}
