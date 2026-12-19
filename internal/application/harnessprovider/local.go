package harnessprovider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	Codex  = "codex"
	Claude = "claude"
)

var errLocalAccount = errors.New("manage the local CLI account on the AkôFlow daemon machine")

type localAgent struct {
	id, name string
	models   []string
}

var localAgents = [...]localAgent{
	{Codex, "Codex CLI", []string{"default"}},
	{Claude, "Claude Code", []string{"default", "sonnet", "opus", "haiku"}},
}

func localAgentByID(id string) (localAgent, bool) {
	for _, cli := range localAgents {
		if cli.id == id {
			return cli, true
		}
	}
	return localAgent{}, false
}

type executable struct {
	path      string
	info      os.FileInfo
	modelHelp string
}

func (cli localAgent) executable() (executable, bool) {
	path, err := exec.LookPath(cli.id)
	if err != nil || !filepath.IsAbs(path) {
		return executable{}, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return executable{}, false
	}
	return executable{path: path, info: info}, true
}

func (file executable) matches(cli localAgent) bool {
	current, ok := cli.executable()
	return ok && file.path == current.path && os.SameFile(file.info, current.info) &&
		file.info.Size() == current.info.Size() && file.info.ModTime().Equal(current.info.ModTime())
}

// Discovery is deliberately offline. Compatibility indicates that the CLI can
// be called without its tools. Authentication stays entirely inside the CLI.
func (cli localAgent) detect(ctx context.Context) (executable, error) {
	file, ok := cli.executable()
	if !ok {
		return executable{}, fmt.Errorf("%s is not installed on the AkôFlow daemon machine", cli.name)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := []string{"--help"}
	required := []string{"--safe-mode", "--restricted", "--tools", "--strict-mcp-config", "--no-session-persistence"}
	if cli.id == Codex {
		args = []string{"exec", "--help"}
		required = []string{"--ignore-user-config", "--ephemeral", "--sandbox", "--disable"}
	}
	help, err := runCLI(ctx, file.path, args, "")
	if err == nil && cli.id == Codex {
		// --help alone accepts unrecognized feature flags.
		_, err = runCLI(ctx, file.path, append(codexFeatures(), "features", "list"), "")
	}
	if ctx.Err() != nil {
		return executable{}, ctx.Err()
	}
	for _, flag := range required {
		if err != nil || !strings.Contains(help, flag) {
			return executable{}, fmt.Errorf("update %s on the AkôFlow daemon machine to support restricted planning", cli.name)
		}
	}
	file.modelHelp = modelOption(help)
	return file, nil
}

func (cli localAgent) bind(ctx context.Context, model string) (Decision, Stream, func() error, error) {
	file, err := cli.detect(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	if model != "default" && !slices.Contains(cli.availableModels(file), model) {
		return nil, nil, nil, fmt.Errorf("select an available model for %s", cli.name)
	}
	check := func() error {
		if !file.matches(cli) {
			return ErrConnectionChanged
		}
		return nil
	}
	decide := func(ctx context.Context, system, prompt string) (string, error) {
		if err := check(); err != nil {
			return "", err
		}
		reply, err := cli.complete(ctx, file.path, model, system, prompt)
		if err != nil {
			return "", err
		}
		if err := check(); err != nil {
			return "", err
		}
		return reply, nil
	}
	stream := func(ctx context.Context, system, prompt string, emit func(string) error) error {
		if err := check(); err != nil {
			return err
		}
		output := textStream{emit: emit, check: check}
		return cli.stream(ctx, file.path, model, system, prompt, &output)
	}
	return decide, stream, check, nil
}
