package main

import (
	"path/filepath"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harnessprovider"
	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/token"
	"github.com/stretchr/testify/require"
)

func TestHarnessAPIProviderFactoryReset(t *testing.T) {
	t.Setenv("AKOFLOW_RESTART_ON_INSTANCE_SWITCH", "false")
	root := t.TempDir()
	accounts := token.New(filepath.Join(root, "credentials", "harness"))
	dummy := map[string]string{
		"openrouter": "router-example-key",
		"opencode":   "zen-example-key",
		"ollama":     "http://localhost:11434",
	}
	for id, key := range dummy {
		_, err := accounts.Save(id, key)
		require.NoError(t, err)
	}
	check := func(t *testing.T, api harnessTestAPI, connected bool) {
		t.Helper()
		var inventory struct{ Providers []harnessprovider.Provider }
		data := api.call(t, "GET", "harness-providers/", nil, 200, &inventory)
		require.Len(t, inventory.Providers, len(dummy)+2)
		for _, item := range inventory.Providers {
			if item.Local {
				require.Contains(t, []string{"codex", "claude"}, item.ID)
				continue
			}
			require.Equal(t, connected, item.Connected, item.ID)
		}
		require.NotContains(t, data, dummy["openrouter"])
		require.NotContains(t, data, dummy["opencode"])
	}
	t.Run("request", func(t *testing.T) {
		api := newHarnessTestAPI(t, root, "")
		check(t, api, true)
		api.call(t, "POST", "factory-reset/", nil, 202, nil)
		// A pending model validation can complete during the restart window.
		_, err := accounts.Save("openrouter", "replacement-key")
		require.NoError(t, err)
	})
	t.Run("restart", func(t *testing.T) {
		api := newHarnessTestAPI(t, root, "")
		check(t, api, false)
		for id := range dummy {
			require.NoFileExists(t, filepath.Join(root, "credentials", "harness", id+".token"))
		}
	})
}
