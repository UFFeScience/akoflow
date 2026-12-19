package workflow_engine_api_handler

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/google/go-containerregistry/pkg/name"
)

// Compile with the native authoring pipeline to identify all physical calls,
// including synthetic operators. Only the compiler may set flowGuards, so a
// script cannot declare itself a member of another approved group.
func splitHarnessFlow(spec requests.WorkflowSpec) (*harnessFlow, []requests.WorkflowActivity, error) {
	def, err := (requests.Workflow{Name: "harness-catalog", Spec: spec}).Domain()
	if err != nil {
		return nil, nil, fmt.Errorf("cannot compile the selected Flow: %w", err)
	}
	block := &harnessFlow{name: firstNonEmpty(spec.Flow.Name, "bash-flow"), flow: *spec.Flow}
	outside := map[string]bool{}
	for i, node := range def.Version.Activities {
		_, expanded := node.Metadata["flowGuards"]
		if !expanded && !(i == 0 && block.flow.Placement == "shared") {
			outside[node.Name] = true
			continue
		}
		block.names = append(block.names, node.Name)
		block.cpu = max(block.cpu, node.Resources.CPU)
		block.memory = max(block.memory, node.Resources.MemoryBytes)
	}
	var external []requests.WorkflowActivity
	for _, a := range spec.Activities {
		if outside[a.Name] {
			if a.Name == block.name {
				return nil, nil, fmt.Errorf("Flow name %q conflicts with an external activity", a.Name)
			}
			external = append(external, a)
		} else {
			block.scripts = append(block.scripts, a)
		}
	}
	if err := block.validate(spec, len(external)); err != nil {
		return nil, nil, err
	}
	return block, external, nil
}

func (block *harnessFlow) validate(spec requests.WorkflowSpec, external int) error {
	block.count = len(block.names)
	if block.flow.Placement == "shared" {
		block.count = sharedCallBound(block.flow.Steps)
	}
	if block.count < 1 || block.count > 100 {
		return fmt.Errorf("Flow %q must fit the Harness limit of 100 native activities or shared script calls", block.name)
	}
	// Unnamed synthetic operators can incorporate the number of external
	// activities into their ID. Check stability before accepting an approval.
	if external > 0 && block.flow.Placement != "shared" {
		flow := block.flow
		flow.DependsOn = nil
		spec.Flow = &flow
		spec.Activities = block.scripts
		spec.DataDependencies = nil
		spec.Triggers = nil
		standalone, err := (requests.Workflow{Name: "harness-check", Spec: spec}).Domain()
		if err != nil {
			return fmt.Errorf("cannot isolate Flow %q from its DAG: %w", block.name, err)
		}
		for i, a := range standalone.Version.Activities {
			if i >= len(block.names) || block.names[i] != a.Name {
				return fmt.Errorf("Flow %q contains an operator whose name changes with the DAG; give that operator an explicit id", block.name)
			}
		}
		if len(standalone.Version.Activities) != len(block.names) {
			return fmt.Errorf("Flow %q cannot be isolated from its DAG", block.name)
		}
	}
	review := requests.Workflow{Name: block.name, Spec: requests.WorkflowSpec{Namespace: spec.Namespace, Flow: &block.flow}}
	for _, a := range block.scripts {
		image := firstNonEmpty(a.Image, spec.Image)
		if _, err := name.ParseReference(image); err != nil {
			image = "oci"
		}
		if exe := a.Command.Executable; exe != nil {
			image = string(exe.Source.Type)
			if _, err := name.ParseReference(exe.Source.Reference); exe.Source.Type == domain.ExecutableSourceOCI && err == nil {
				image = exe.Source.Reference
			}
		}
		review.Spec.Activities = append(review.Spec.Activities, requests.WorkflowActivity{
			Name: a.Name, Image: image, Run: a.Run, Inputs: a.Inputs, Outputs: a.Outputs, CPULimit: a.CPULimit, MemoryLimit: a.MemoryLimit,
		})
	}
	body, err := review.YAML()
	if err != nil {
		return err
	}
	block.review = string(body)
	return nil
}

// Shared placement emits a single container. A repeat can still invoke many
// scripts inside it, so charge the worst case and saturate above the cap.
func sharedCallBound(steps []requests.Step) int {
	total := 0
	for _, step := range steps {
		switch {
		case step.If != nil:
			total += 1 + max(sharedCallBound(step.Then), sharedCallBound(step.Else))
		case step.Repeat != nil:
			n := sharedCallBound(step.Repeat.Steps)
			if step.Repeat.Until != nil {
				n++
			}
			total += n * step.Repeat.MaxIterations
		default:
			total++
		}
		if total > 100 {
			return 101
		}
	}
	return total
}

func (block *harnessFlow) proxy() requests.WorkflowActivity {
	return requests.WorkflowActivity{
		Name: block.name, DependsOn: slices.Clone(block.flow.DependsOn),
		CPULimit: strconv.FormatFloat(block.cpu, 'f', -1, 64), MemoryLimit: strconv.FormatInt(block.memory, 10),
	}
}
