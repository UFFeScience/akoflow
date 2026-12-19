package requests

import (
	"fmt"

	"strings"
)

func collectCalls(steps []Step, calls map[string]bool, depth int) error {
	if depth > 12 {
		return fmt.Errorf("flow nesting exceeds 12 levels")
	}
	for _, step := range steps {
		if step.Activity != "" {
			calls[step.Activity] = true
		}
		if step.Repeat != nil {
			if step.Repeat.before != "" {
				calls[step.Repeat.before] = true
			}
			if step.Repeat.Until != nil {
				calls[step.Repeat.Until.Activity] = true
			}
			if err := collectCalls(step.Repeat.Steps, calls, depth+1); err != nil {
				return err
			}
		}
		if step.If != nil {
			calls[step.If.Activity] = true
		}
		for _, branch := range append([][]Step{step.Then, step.Else}, step.fork...) {
			if err := collectCalls(branch, calls, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func planFlow(spec WorkflowSpec) ([]WorkflowActivity, error) {
	spec, err := prepareOperators(spec)
	if err != nil {
		return nil, err
	}
	calls := map[string]bool{}
	if err := collectCalls(spec.Flow.Steps, calls, 0); err != nil {
		return nil, err
	}
	block := spec
	block.DataDependencies = nil
	block.Activities = nil
	var nodes []WorkflowActivity
	for _, a := range spec.Activities {
		if calls[a.Name] || spec.Flow.Name == "" {
			if spec.Flow.Placement == "shared" && a.Metadata["isolatedActivity"] == true {
				return nil, fmt.Errorf("isolated activities require perActivity placement")
			}
			if spec.Flow.Placement != "shared" {
				a.CPULimit, a.MemoryLimit, a.ResourceSelector = "", "", ""
				a.Command.Executable = nil
				a.Metadata = nil
				if a.Image != "" {
					a.Image = ""
				}
			}
			block.Activities = append(block.Activities, a)
			continue
		}
		if len(a.Inputs)+len(a.Outputs) > 0 {
			return nil, fmt.Errorf("file bindings on %s require a step inside the flow", a.Name)
		}
		if a.Run != "" && a.Command.Entrypoint == "" {
			a.Command.Entrypoint = "bash"
			a.Command.Arguments = []string{"-c", a.Run}
		}
		nodes = append(nodes, a)
	}
	compiled, err := compileFlow(block)
	if err != nil {
		return nil, err
	}
	if spec.Flow.Name != "" {
		if !flowName.MatchString(spec.Flow.Name) || calls[spec.Flow.Name] {
			return nil, fmt.Errorf("choose a distinct flow name")
		}
		compiled.Name = spec.Flow.Name
	}
	compiled.DependsOn = spec.Flow.DependsOn
	nodes = append([]WorkflowActivity{compiled}, nodes...)
	if err := validateFlowGraph(nodes); err != nil {
		return nil, err
	}
	switch spec.Flow.Placement {
	case "shared":
		return nodes, nil
	case "", "perActivity":
		return expandFlow(spec, nodes)
	default:
		return nil, fmt.Errorf("unknown flow placement")
	}
}

func validateFlowGraph(nodes []WorkflowActivity) error {
	remaining := map[string]int{}
	children := map[string][]string{}
	ids := map[string]bool{}
	for _, node := range nodes {
		id := identifier(node.Name)
		if id == "" || ids[id] {
			return fmt.Errorf("invalid or duplicate activity identifier %q", node.Name)
		}
		ids[id] = true
		remaining[node.Name] = len(node.DependsOn)
	}
	var ready []string
	for _, node := range nodes {
		seen := map[string]bool{}
		if len(node.DependsOn) == 0 {
			ready = append(ready, node.Name)
		}
		for _, name := range node.DependsOn {
			if _, ok := remaining[name]; !ok || seen[name] || strings.TrimSpace(name) == "" {
				return fmt.Errorf("invalid dependency %q on %s", name, node.Name)
			}
			seen[name] = true
			children[name] = append(children[name], node.Name)
		}
	}
	for len(ready) > 0 {
		name := ready[0]
		ready = ready[1:]
		delete(remaining, name)
		for _, child := range children[name] {
			remaining[child]--
			if remaining[child] == 0 {
				ready = append(ready, child)
			}
		}
	}
	if len(remaining) > 0 {
		return fmt.Errorf("dependency cycle: use repeat inside the flow")
	}
	return nil
}
