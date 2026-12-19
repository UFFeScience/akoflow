package harnessdocker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
)

type Complete func(context.Context, string, string) (string, error)

type Session struct {
	ctx      context.Context
	cmd      *exec.Cmd
	name     string
	in       io.WriteCloser
	out      *bufio.Scanner
	complete Complete
}

func Open(ctx context.Context, id string, complete Complete) (harness.Agent, error) {
	ref, err := image(ctx)
	if err != nil {
		return nil, err
	}
	name := "akoflow-harness-" + id
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--pull=never", "--name", name,
		"--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--memory=64m", "--cpus=0.5", "--pids-limit=32", "--user=65534:65534", "-i", ref, "/harness")
	cmd.WaitDelay = 3 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	out := bufio.NewScanner(stdout)
	out.Buffer(nil, 2<<20)
	return &Session{ctx: ctx, cmd: cmd, name: name, in: in, out: out, complete: complete}, nil
}

func (s *Session) Close() {
	s.in.Close()
	if s.cmd.Wait() != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "docker", "rm", "-f", s.name).Run()
	}
}

func (s *Session) Decide(state harness.State) (harness.Decision, error) {
	var d harness.Decision
	err := json.NewEncoder(s.in).Encode(map[string]any{"state": state, "builtin": s.complete == nil})
	if err != nil {
		return d, err
	}
	if !s.out.Scan() {
		if err = s.out.Err(); err != nil {
			return d, err
		}
		return d, fmt.Errorf("harness container stopped before returning a decision")
	}
	raw := s.out.Bytes()
	if s.complete != nil {
		var req struct {
			System string
			Prompt json.RawMessage
		}
		if err = json.Unmarshal(raw, &req); err != nil {
			return d, err
		}
		result, err := s.complete(s.ctx, req.System, string(req.Prompt))
		if err != nil {
			return d, err
		}
		text := strings.TrimSpace(result)
		text = strings.TrimPrefix(text, "\x60\x60\x60json")
		raw = []byte(strings.Trim(strings.TrimSpace(text), "\x60"))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF {
		return d, harness.ErrFormat
	}
	for _, a := range d.Actions {
		if len(state.Containers) > 0 {
			if a.Template != "" {
				return harness.Decision{}, harness.ErrFormat
			}
		} else if a.Command != "" || a.Image != "" || a.Name != "" || a.Tool != "" {
			return harness.Decision{}, harness.ErrFormat
		}
	}
	return d, nil
}
