package workflow_engine_api_handler

import (
	"fmt"
	"slices"

	"github.com/UFFeScience/akoflow/internal/api/requests"
)

// A data dependency may name a physical call within a per-activity Flow.
// Keep those exact endpoints for materialization. Reject a connection that
// would require running an external activity in the middle of the block.
func (block *harnessFlow) projectEdges(spec *requests.WorkflowSpec, proxy *requests.WorkflowActivity, external []requests.WorkflowActivity) error {
	edges := spec.DataDependencies
	spec.DataDependencies = nil
	for _, edge := range edges {
		insideFrom := slices.Contains(block.names, edge.ProducerActivity)
		insideTo := slices.Contains(block.names, edge.ConsumerActivity)
		if !insideFrom && !insideTo {
			spec.DataDependencies = append(spec.DataDependencies, edge)
			continue
		}
		if !insideFrom && !slices.Contains(proxy.DependsOn, edge.ProducerActivity) {
			return fmt.Errorf("data dependency %q into Flow %q needs %q in flow.dependsOn", edge.LogicalName, block.name, edge.ProducerActivity)
		}
		if !insideTo {
			for _, a := range external {
				if a.Name == edge.ConsumerActivity && !slices.Contains(a.DependsOn, block.name) {
					return fmt.Errorf("data dependency %q leaving Flow %q requires %q to depend on the whole Flow", edge.LogicalName, block.name, a.Name)
				}
			}
		}
		block.edges = append(block.edges, edge)
	}
	return nil
}

func (block *harnessFlow) restoreEdges(spec *requests.WorkflowSpec, external []requests.WorkflowActivity) {
	for _, original := range block.edges {
		if slices.Contains(block.names, original.ProducerActivity) && slices.Contains(block.names, original.ConsumerActivity) {
			spec.DataDependencies = append(spec.DataDependencies, original)
			continue
		}
		for _, node := range external {
			template := node.Metadata["harnessTemplate"]
			edge := original
			switch {
			case template == edge.ProducerActivity && slices.Contains(spec.Flow.DependsOn, node.Name):
				edge.ProducerActivity = node.Name
			case template == edge.ConsumerActivity && slices.Contains(node.DependsOn, block.name):
				edge.ConsumerActivity = node.Name
			default:
				continue
			}
			spec.DataDependencies = append(spec.DataDependencies, edge)
		}
	}
}
