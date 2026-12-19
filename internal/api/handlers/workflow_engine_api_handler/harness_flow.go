package workflow_engine_api_handler

import (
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

// Group physical occurrences before allocating the feedback budget so one
// expanded Flow competes for space as a single activity in the decision.
func (c harnessCatalog) metricOrdinals(step harness.Step) map[string]int {
	ordinals := map[string]int{}
	if step.Flow != nil {
		for i, node := range step.Flow.Nodes {
			ordinals[node.Name] = i + 1
		}
		return ordinals
	}
	for i, node := range step.Activities {
		for _, name := range c.priorNames(node) {
			ordinals[name] = i + 1
		}
	}
	return ordinals
}
