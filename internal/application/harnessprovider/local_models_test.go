package harnessprovider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCodexModelsReadVisibleIDsAndForwardSelection(t *testing.T) {
	installCLI(t, Codex)
	client := New(store{})
	cache := filepath.Join(os.Getenv("CODEX_HOME"), "models_cache.json")
	const example = `{"identity":"private","models":[
		{"slug":"example-2.1","visibility":"list","description":"private"},
		{"slug":"example-1","visibility":"list"},
		{"slug":"example-2.1","visibility":"list"},
		{"slug":"default","visibility":"list"},
		{"slug":"--enable","visibility":"list"},
		{"slug":"one --flag","visibility":"list"},
		{"slug":"../../path","visibility":"list"},
		{"slug":"reserved","visibility":"hide"},
		{"slug":"unknown"}
	]}`
	require.NoError(t, os.WriteFile(cache, []byte(example), 0600))
	ids, err := client.Models(t.Context(), Codex)
	require.NoError(t, err)
	require.Equal(t, []string{"default", "example-2.1", "example-1"}, ids)
	for _, id := range []string{"reserved", "unknown", "--enable", "../../path", "other"} {
		_, err = client.BindModel(t.Context(), Codex, id)
		require.Error(t, err)
	}
	fn, err := client.BindModel(t.Context(), Codex, ids[1])
	require.NoError(t, err)
	reply, err := fn(t.Context(), "system", "goal")
	require.NoError(t, err)
	var call invocation
	require.NoError(t, json.Unmarshal([]byte(reply), &call))
	cli, _ := localAgentByID(Codex)
	defaultArgs := cli.arguments("default")
	require.NotContains(t, defaultArgs, "--model")
	require.Equal(t, defaultArgs[:len(defaultArgs)-1], call.Args[:len(call.Args)-3])
	require.Equal(t, []string{"--model", "example-2.1", "-"}, call.Args[len(call.Args)-3:])
	require.NoError(t, os.Remove(cache))
	_, err = client.BindModel(t.Context(), Codex, ids[1])
	require.ErrorContains(t, err, "select an available model")
}

func TestCodexDefaultWithoutUsableCache(t *testing.T) {
	installCLI(t, Codex)
	client := New(store{})
	cache := filepath.Join(os.Getenv("CODEX_HOME"), "models_cache.json")
	require.NoError(t, os.WriteFile(cache, []byte("{"), 0600))
	checkDefault := func() {
		t.Helper()
		ids, err := client.Models(t.Context(), Codex)
		require.NoError(t, err)
		require.Equal(t, []string{"default"}, ids)
		_, err = client.BindModel(t.Context(), Codex, "default")
		require.NoError(t, err)
	}
	checkDefault()
	require.NoError(t, os.Truncate(cache, (8<<20)+1))
	checkDefault()
	require.NoError(t, os.Remove(cache))
	checkDefault()
}

func TestCodexModelsRespectAccountDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", "")
	require.NoError(t, os.Mkdir(filepath.Join(home, ".codex"), 0700))
	cache := filepath.Join(home, ".codex", "models_cache.json")
	require.NoError(t, os.WriteFile(cache, []byte(`{"models":[{"visibility":"list","slug":"model"}]}`), 0600))
	require.Equal(t, []string{"model"}, cachedCodexModels())
	t.Setenv("CODEX_HOME", t.TempDir())
	require.Empty(t, cachedCodexModels())
}

func TestClaudeAdvertisedModelAliases(t *testing.T) {
	const help = `  --fallback-model <model>   'ignored'
  --model <model>           Model for the current session. Use an
                            alias for the latest model (e.g.
                            'fable', 'opus', or 'sonnet') or a
                            model's full name.
  -n, --name <name>         An example 'also-ignored'`
	cli, _ := localAgentByID(Claude)
	ids := cli.availableModels(executable{modelHelp: modelOption(help)})
	require.Equal(t, []string{"default", "sonnet", "opus", "haiku", "fable"}, ids)
	require.NotContains(t, cli.arguments("default"), "--model")
	require.Equal(t, append(cli.arguments("default"), "--model", "fable"), cli.arguments("fable"))
}

func TestLocalModelDiscoveryOffline(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_LOCAL_HARNESS_CLI") != "1" {
		t.Skip("set AKOFLOW_TEST_LOCAL_HARNESS_CLI=1 to verify installed CLIs without invoking inference")
	}
	client := New(store{})
	for _, provider := range []string{Codex, Claude} {
		ids, err := client.Models(t.Context(), provider)
		require.NoError(t, err)
		require.Equal(t, "default", ids[0])
		t.Logf("%s has %d additional local model choices", provider, len(ids)-1)
		_, err = client.BindModel(t.Context(), provider, ids[len(ids)-1])
		require.NoError(t, err)
	}
}
