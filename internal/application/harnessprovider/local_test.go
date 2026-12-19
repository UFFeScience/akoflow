package harnessprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if name == Codex || name == Claude {
		fakeCLI(name)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type invocation struct {
	Args      []string
	Input     string
	Directory string
}

func fakeCLI(name string) {
	for _, key := range []string{"AKOFLOW_API_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "NODE_OPTIONS"} {
		if os.Getenv(key) != "" {
			os.Exit(2)
		}
	}
	if slices.Contains(os.Args, "features") {
		fmt.Println("shell_tool stable false")
		return
	}
	if slices.Contains(os.Args, "--help") {
		if strings.Contains(os.Args[0], "incompatible-cli") {
			fmt.Println("legacy client")
			return
		}
		if name == Codex {
			fmt.Println("--ignore-user-config --ephemeral --sandbox --disable --model <MODEL>")
		} else {
			fmt.Println("--safe-mode --restricted --tools --strict-mcp-config --no-session-persistence --model <model>")
		}
		return
	}
	data, _ := io.ReadAll(os.Stdin)
	prompt := string(data)
	switch {
	case strings.HasSuffix(prompt, "\nsleep"):
		time.Sleep(15 * time.Second)
	case strings.HasSuffix(prompt, "\nfail"):
		fmt.Fprint(os.Stderr, "private diagnostics: "+prompt)
		fmt.Print("private reply")
		os.Exit(1)
	case strings.HasSuffix(prompt, "\nhuge"):
		fmt.Print(strings.Repeat("x", 2<<20))
	case strings.HasSuffix(prompt, "\nempty"):
		return
	case slices.Contains(os.Args, "--json") || slices.Contains(os.Args, "stream-json"):
		fakeChatCLI(name, prompt)
	default:
		dir, _ := os.Getwd()
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			os.Exit(3)
		}
		json.NewEncoder(os.Stdout).Encode(invocation{os.Args[1:], prompt, dir})
	}
}

func installCLI(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if name == Codex {
		t.Setenv("CODEX_HOME", t.TempDir())
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	executable, err := os.Executable()
	require.NoError(t, err)
	file := filepath.Join(dir, name)
	require.NoError(t, os.Link(executable, file))
	return file
}

func TestLocalAgentsDoNotManageAccounts(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	s := store{Codex: "other", Claude: "external"}
	c := New(s)
	for _, item := range c.Providers()[3:] {
		require.True(t, item.Local)
		require.False(t, item.Connected)
		_, err := c.Models(t.Context(), item.ID)
		require.ErrorContains(t, err, "not installed")
		_, err = c.Connect(t.Context(), item.ID, "key", "")
		require.ErrorIs(t, err, errLocalAccount)
		require.ErrorIs(t, c.Disconnect(item.ID), errLocalAccount)
	}
	require.NoError(t, c.ScheduleReset())
	require.NoError(t, c.ApplyPendingReset())
	require.Equal(t, store{Codex: "other", Claude: "external"}, s)
}

func TestLocalAgentRejectsIncompatibleExecutable(t *testing.T) {
	t.Run("incompatible-cli", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "incompatible-cli")
		require.NoError(t, os.Mkdir(dir, 0700))
		path := installCLI(t, Codex)
		require.NoError(t, os.Rename(path, filepath.Join(dir, filepath.Base(path))))
		t.Setenv("PATH", dir)
		cli := New(store{})
		_, err := cli.BindModel(t.Context(), Codex, "default")
		require.ErrorContains(t, err, "update Codex CLI")
	})
}

func TestLocalAgentDecisionUsesStdinOnly(t *testing.T) {
	for _, key := range []string{"AKOFLOW_API_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "NODE_OPTIONS"} {
		t.Setenv(key, "private")
	}
	for _, cli := range localAgents {
		t.Run(cli.id, func(t *testing.T) {
			file := installCLI(t, cli.id)
			client := New(store(nil))
			index := client.Providers()
			i := slices.IndexFunc(index, func(p Provider) bool { return p.ID == cli.id })
			require.NotEqual(t, -1, i)
			require.True(t, index[i].Local && index[i].Connected)
			encoded, err := json.Marshal(index)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), file)
			models, err := client.Models(t.Context(), cli.id)
			require.NoError(t, err)
			require.Equal(t, "default", models[0])
			_, err = client.BindModel(t.Context(), cli.id, "--unsafe")
			require.Error(t, err)
			fn, err := client.BindModel(t.Context(), cli.id, models[len(models)-1])
			require.NoError(t, err)
			const goal = "private prompt; $(false) \n --help"
			reply, err := fn(t.Context(), "system", goal)
			require.NoError(t, err)
			var call invocation
			require.NoError(t, json.Unmarshal([]byte(reply), &call))
			require.Contains(t, call.Input, "system\n\n"+goal)
			args := strings.Join(call.Args, " ")
			require.NotContains(t, args, "private prompt")
			require.NotContains(t, args, "system\n")
			require.NoDirExists(t, call.Directory)
			if cli.id == Codex {
				require.Len(t, models, 1)
				require.True(t, strings.HasSuffix(args, " -"))
				for _, flag := range []string{"--sandbox read-only", "--disable shell_tool", "--disable plugins", "--ignore-user-config", "--ephemeral", "--disable hooks", "--disable apps", "--disable multi_agent"} {
					require.Contains(t, args, flag)
				}
			} else {
				require.Equal(t, []string{"default", "sonnet", "opus", "haiku"}, models)
				for _, flag := range []string{"--model haiku", "--safe-mode", "--strict-mcp-config", "--restricted", "--tools  --", "--no-session-persistence", "--permission-mode dontAsk"} {
					require.Contains(t, args, flag)
				}
			}
			require.NoError(t, os.Remove(file))
			_, err = fn(t.Context(), "", "private")
			require.ErrorIs(t, err, ErrConnectionChanged)
		})
	}
}

func TestLocalAgentOutputBoundaries(t *testing.T) {
	installCLI(t, Claude)
	fn, err := New(store{}).BindModel(t.Context(), Claude, "default")
	require.NoError(t, err)
	for _, prompt := range []string{"fail", "huge", "empty"} {
		output, err := fn(t.Context(), "private instructions", prompt)
		require.Error(t, err)
		require.Empty(t, output)
		require.NotContains(t, err.Error(), "private")
		if prompt == "empty" {
			require.ErrorIs(t, err, harness.ErrFormat)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err = fn(ctx, "", "sleep")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
