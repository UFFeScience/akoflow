package requests

import (
	"encoding/json"
	"fmt"

	"slices"
	"strings"
)

type ExecutionSettings struct {
	Timeout string         `json:"timeout,omitempty"`
	Retry   *RetrySettings `json:"retry,omitempty"`
}
type RetrySettings struct {
	Attempts int    `json:"attempts"`
	Delay    string `json:"delay,omitempty"`
}
type CacheSettings struct {
	Enabled  bool     `json:"enabled"`
	Strategy string   `json:"strategy,omitempty"`
	Key      string   `json:"key,omitempty"`
	Inputs   []string `json:"inputs,omitempty"`
}
type RecoverySettings struct {
	Mode string `json:"mode"`
	Key  string `json:"key"`
}

func applyPolicies(spec WorkflowSpec) (WorkflowSpec, error) {
	spec.Activities = slices.Clone(spec.Activities)
	for i, a := range spec.Activities {
		if _, ok := a.Metadata["activitySettings"]; ok {
			return spec, fmt.Errorf("reserved activitySettings")
		}
		if a.Execution == nil && a.Cache == nil && a.Recovery == nil {
			continue
		}
		original := a.Run
		shell := "sh"
		if spec.Flow != nil {
			shell = "bash"
		}
		command := shell + " -c " + shellLiteral(a.Run)
		if a.Command.Entrypoint != "" {
			if spec.Flow != nil {
				return spec, fmt.Errorf("flow policies require run")
			}
			args := []string{a.Command.Entrypoint}
			args = append(args, a.Command.Arguments...)
			command = ""
			for _, arg := range args {
				command += shellLiteral(arg) + " "
			}
			original = strings.TrimSpace(command)
		} else if a.Run == "" {
			return spec, fmt.Errorf("missing command for %s", a.Name)
		}
		script, err := a.policyScript(command)
		if err != nil {
			return spec, fmt.Errorf("activity %s: %w", a.Name, err)
		}
		settings := map[string]any{"execution": a.Execution, "cache": a.Cache, "recovery": a.Recovery, "script": original}
		if spec.Flow == nil {
			settings["command"] = a.Command
			settings["run"] = a.Run
		}
		raw, err := json.Marshal(settings)
		if err != nil {
			return spec, err
		}
		a.settings = string(raw)
		a.Run = script
		if spec.Flow == nil {
			a.Command.Entrypoint = "sh"
			a.Command.Arguments = []string{"-c", script}
		}
		spec.Activities[i] = a
	}
	return spec, nil
}

func (a WorkflowActivity) policyScript(command string) (string, error) {
	attempts, delay := 1, "0"
	if x := a.Execution; x != nil {
		if x.Timeout != "" {
			d, err := seconds(x.Timeout)
			if err != nil {
				return "", err
			}
			command = "timeout " + d + " " + command
		}
		if r := x.Retry; r != nil {
			attempts = r.Attempts
			if attempts < 1 || attempts > 100 {
				return "", fmt.Errorf("attempts must be 1..100")
			}
			if r.Delay != "" {
				d, err := seconds(r.Delay)
				if err != nil {
					return "", err
				}
				delay = d
			}
		}
	}
	if attempts > 1 {
		command = fmt.Sprintf(`AKOFLOW_ATTEMPT=1
export AKOFLOW_ATTEMPT
while :; do
 echo "Attempt $AKOFLOW_ATTEMPT/%d" >&2
 %s && break
 status=$?
 [ "$AKOFLOW_ATTEMPT" -lt %d ] || exit "$status"
 sleep %s || exit 1
 AKOFLOW_ATTEMPT=$((AKOFLOW_ATTEMPT+1))
done`, attempts, command, attempts, delay)
	}
	return a.workspaceResult(command)
}
func (a WorkflowActivity) workspaceResult(command string) (string, error) {
	cache := a.Cache != nil && a.Cache.Enabled
	if !cache && a.Recovery == nil {
		return command, nil
	}
	if cache && a.Recovery != nil {
		return "", fmt.Errorf("choose cache or recovery")
	}
	if len(a.Outputs)+len(a.ExpectedOutputs) > 0 {
		return "", fmt.Errorf("workspace reuse requires stdout-only output")
	}
	var mode, key string
	var files []string
	if cache {
		mode, key = a.Cache.Strategy, a.Cache.Key
		if mode == "" {
			mode = "inputs"
		}
		switch mode {
		case "inputs", "incremental":
			files = slices.Clone(a.Cache.Inputs)
			for _, binding := range a.Inputs {
				files = append(files, binding.Path)
			}
			slices.Sort(files)
		case "key", "memoize", "reuse":
		default:
			return "", fmt.Errorf("unknown cache strategy")
		}
	} else {
		mode, key = a.Recovery.Mode, a.Recovery.Key
		if mode != "checkpoint" && mode != "resume" {
			return "", fmt.Errorf("unknown recovery mode")
		}
	}
	if key == "" && (mode == "inputs" || mode == "incremental") {
		key = a.Name
	}
	if !fileName.MatchString(key) {
		return "", fmt.Errorf("invalid workspace key")
	}
	prefix := "set -eu\nfolder=\"${AKOFLOW_ROOT:-$PWD}/.akoflow-results\"\nmkdir -p \"$folder\"\nentry=\"$folder/" + key + "\"\n"
	if mode == "inputs" || mode == "incremental" {
		prefix += "context=$(env | grep -E '^AKOFLOW_(ITEM|PARAM_.*|ITERATION)=' | sort)\ndigest=$(printf '%s\\000%s' \"$context\" " + shellLiteral(command) + " | sha256sum)\ndigest=${digest%% *}\n"
		for _, file := range files {
			if !fileName.MatchString(file) {
				return "", fmt.Errorf("invalid input filename")
			}
			prefix += "part=$(sha256sum " + shellLiteral(file) + ")\ndigest=$(printf '%s' \"$digest:$part\" | sha256sum)\ndigest=${digest%% *}\n"
		}
		prefix += "entry=$entry-$digest\n"
	}
	if mode == "reuse" {
		return prefix + "cat \"$entry\"", nil
	}
	if mode != "checkpoint" {
		prefix += "if [ -f \"$entry\" ]; then echo Cache-hit >&2; cat \"$entry\"; exit 0; fi\n"
	}
	return prefix + `tmp=$(mktemp "$folder/tmp.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
(
` + command + `
) > "$tmp"
mv "$tmp" "$entry"
cat "$entry"`, nil
}
