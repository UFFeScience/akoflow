package harnessprovider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
)

func codexFeatures() []string {
	args := []string{"--enable", "skip_host_skill_discovery"}
	for _, feature := range []string{
		"shell_tool", "unified_exec", "shell_snapshot", "view_image", "image_generation",
		"apps", "plugins", "hooks", "multi_agent", "memories", "browser_use", "computer_use",
		"skill_search", "tool_suggest", "goals",
	} {
		args = append(args, "--disable", feature)
	}
	return args
}

func (cli localAgent) arguments(model string) []string {
	return cli.outputArguments(model, false)
}

func (cli localAgent) outputArguments(model string, stream bool) []string {
	if cli.id == Codex {
		args := []string{
			"exec", "--sandbox", "read-only", "--ignore-user-config", "--skip-git-repo-check", "--ephemeral",
			"-c", `approval_policy="never"`, "-c", `web_search="disabled"`, "-c", "project_doc_max_bytes=0",
			"-c", "skills.include_instructions=false", "-c", "skills.bundled.enabled=false",
		}
		args = append(args, codexFeatures()...)
		if stream {
			args = append(args, "--json")
		}
		if model != "default" {
			args = append(args, "--model", model)
		}
		return append(args, "-")
	}
	args := []string{
		"--print", "--safe-mode", "--restricted", "--tools", "", "--strict-mcp-config", "--disable-slash-commands",
		"--setting-sources", "", "--settings", `{"disableAllHooks":true}`, "--permission-mode", "dontAsk",
		"--no-session-persistence",
	}
	if stream {
		args = append(args, "--output-format", "stream-json", "--verbose", "--include-partial-messages")
	} else {
		args = append(args, "--output-format", "text")
	}
	if model != "default" {
		args = append(args, "--model", model)
	}
	return args
}

func (cli localAgent) complete(ctx context.Context, path, model, system, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	input := "Plan only. Never call tools or access the filesystem. Return only the requested JSON decision.\n" + system + "\n\n" + prompt
	out, err := runCLI(ctx, path, cli.arguments(model), input)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%s failed to return a decision. Check the installation, sign-in and account limits on the daemon machine", cli.name)
	}
	if out == "" {
		return "", harness.ErrFormat
	}
	return out, nil
}

type limitedOutput struct {
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (out *limitedOutput) Write(data []byte) (int, error) {
	if out.buf.Len()+len(data) > 1<<20 {
		out.cancel()
		return 0, errors.New("CLI response exceeded the output limit")
	}
	return out.buf.Write(data)
}

func runCLI(ctx context.Context, path string, args []string, input string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &limitedOutput{cancel: cancel}
	if err := executeCLI(ctx, path, args, input, out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.buf.String()), nil
}

// Run directly in a disposable, empty directory. Preserve local account
// discovery but never inherit daemon tokens, API keys, shell hooks or settings.
func executeCLI(ctx context.Context, path string, args []string, input string, out io.Writer) error {
	dir, err := os.MkdirTemp("", "akoflow-decision-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + dir}
	if input == "" {
		cmd.Env = append(cmd.Env, "HOME="+dir, "USERPROFILE="+dir)
	} else {
		for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
			if value := os.Getenv(key); value != "" {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
	}
	cmd.Stdout = out
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = 2 * time.Second
	return cmd.Run()
}
