package workflow_engine_api_handler

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
)

// A catalog presents a single approved choice for a native Flow. Scripts stay
// in the daemon. Only its name, placement hints and weight go to the planner.
type harnessFlow struct {
	cpu     float64
	memory  int64
	edges   []requests.WorkflowDataDependency
	name    string
	names   []string
	count   int
	review  string
	flow    requests.Flow
	scripts []requests.WorkflowActivity
}

func (c *harnessCatalog) prepareFlow() error {
	if c.source.Flow == nil {
		return nil
	}
	block, external, err := splitHarnessFlow(c.source)
	if err != nil {
		return err
	}
	c.flow = block
	c.source.Flow = nil
	proxy := block.proxy()
	if err = block.projectEdges(&c.source, &proxy, external); err != nil {
		return err
	}
	c.source.Activities = append(external, proxy)
	return nil
}

func (c harnessCatalog) restoreFlow(wf requests.Workflow) requests.Workflow {
	if c.flow == nil {
		return wf
	}
	var external []requests.WorkflowActivity
	for _, a := range wf.Spec.Activities {
		// An unselected block name may also be a generated repeat name.
		// Only the server-assigned template identity authorizes its scripts.
		if a.Metadata["harnessTemplate"] == c.flow.name && a.Name == c.flow.name {
			flow := c.flow.flow
			flow.DependsOn = a.DependsOn
			wf.Spec.Flow = &flow
			continue
		}
		external = append(external, a)
	}
	if wf.Spec.Flow != nil {
		c.flow.restoreEdges(&wf.Spec, external)
		wf.Spec.Activities = append(external, c.flow.scripts...)
	} else {
		// Named Flow compiles external scripts with Bash. Preserve that
		// interpreter while the agent is still building the prerequisites.
		for i := range external {
			a := &external[i]
			if a.Run != "" && a.Command.Entrypoint == "" {
				a.Command.Entrypoint = "bash"
				a.Command.Arguments = []string{"-c", a.Run}
			}
		}
		wf.Spec.Activities = external
	}
	return wf
}

func (c harnessCatalog) priorNames(node harness.Activity) []string {
	if c.flow != nil && node.Template == c.flow.name {
		return c.flow.names
	}
	return []string{node.Name}
}

var flowMetricOrdinal = regexp.MustCompile("activity\\[([0-9]+)\\]")

// The compiler emits all physical Flow nodes first. Restore logical ordinals
// for clients that use the order of decisions to attribute numeric feedback.
func (c harnessCatalog) flowObservation(step harness.Step, text string) string {
	if c.flow == nil || !strings.Contains(text, "activity[") {
		return text
	}
	var sequence []int
	for i, node := range step.Activities {
		if node.Template == c.flow.name {
			for range c.flow.names {
				sequence = append(sequence, i+1)
			}
		}
	}
	if len(sequence) == 0 {
		return text
	}
	for i, node := range step.Activities {
		if node.Template != c.flow.name {
			sequence = append(sequence, i+1)
		}
	}
	return flowMetricOrdinal.ReplaceAllStringFunc(text, func(match string) string {
		i, err := strconv.Atoi(match[len("activity[") : len(match)-1])
		if err != nil || i < 1 || i > len(sequence) {
			return match
		}
		return fmt.Sprintf("activity[%d]", sequence[i-1])
	})
}
