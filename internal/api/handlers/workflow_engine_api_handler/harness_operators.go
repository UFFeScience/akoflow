package workflow_engine_api_handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
)

// Rebuild the single native Flow alongside all successful ordinary DAG
// activities, including changes made during review and later consumers.
func (c harnessCatalog) decisionWorkflow(run *harness.Run) (requests.Workflow, error) {
	wf := c.workflow(run)
	for _, step := range run.Steps {
		if step.Flow == nil || step.Status == "failed" {
			continue
		}
		var flow requests.Flow
		if err := json.Unmarshal(step.Flow.Definition, &flow); err != nil {
			return requests.Workflow{}, err
		}
		return withFlow(wf, step.Activities, &flow), nil
	}
	return wf, nil
}

func withFlow(wf requests.Workflow, scripts []harness.Activity, flow *requests.Flow) requests.Workflow {
	wf.Spec.Flow = flow
	wf.Spec.Image = scripts[0].Image
	for i := range wf.Spec.Activities {
		// Preserve the original sh invocation on already materialized DAG nodes.
		a := &wf.Spec.Activities[i]
		a.Command.Entrypoint = "sh"
		a.Command.Arguments = []string{"-c", a.Run}
	}
	for _, a := range scripts {
		wf.Spec.Activities = append(wf.Spec.Activities, generatedScript(a))
	}
	return wf
}

func (c harnessCatalog) compileDecision(run *harness.Run, scripts []harness.Activity, raw json.RawMessage) (*harness.FlowPlan, error) {
	if len(scripts) == 0 {
		return nil, errors.New("a native flow needs at least one script")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var flow requests.Flow
	if decoder.Decode(&flow) != nil || len(flow.Steps) == 0 || (flow.Placement != "" && flow.Placement != "perActivity") {
		return nil, errors.New("provide flow.steps using native operators and perActivity placement only")
	}
	if flow.Name == "" {
		flow.Name = "harness-flow"
	}
	for _, step := range run.Steps {
		if step.Flow != nil && step.Status != "failed" {
			return nil, errors.New("this workflow already has a flow. Add ordinary actions depending on its block name")
		}
	}
	if run.Request.GoalLoop {
		pinOperatorNames(&flow)
	}
	wf := c.workflow(run)
	previous := map[string]bool{}
	for _, a := range wf.Spec.Activities {
		previous[a.Name] = true
	}
	seen := map[string]bool{}
	for _, name := range flow.DependsOn {
		if !previous[name] || seen[name] {
			return nil, errors.New("flow.dependsOn must contain distinct names from previous steps")
		}
		seen[name] = true
	}
	// Compile in isolation as well: a new operator must not be able to
	// consume an old script as a condition or run it again.
	if len(previous) > 0 {
		standalone := flow
		standalone.DependsOn = nil
		base := requests.Workflow{Name: wf.Name, Spec: requests.WorkflowSpec{Namespace: wf.Spec.Namespace}}
		if _, err := withFlow(base, scripts, &standalone).Domain(); err != nil {
			return nil, errors.New("flow steps may reference only scripts in this decision")
		}
	}
	def, err := withFlow(wf, scripts, &flow).Domain()
	if err != nil {
		return nil, fmt.Errorf("invalid native flow: %.240s", err)
	}
	definition, err := json.Marshal(flow)
	if err != nil {
		return nil, err
	}
	nodes, err := flowDecisionNodes(def.Version, previous, run.Request.Containers, scripts)
	if err != nil {
		return nil, err
	}
	return &harness.FlowPlan{Name: flow.Name, Definition: definition, Nodes: nodes}, nil
}

func flowDecisionNodes(v domain.WorkflowVersion, prior map[string]bool, allowed []string, scripts []harness.Activity) ([]harness.FlowNode, error) {
	images := map[string]string{}
	for _, script := range scripts {
		images[script.Name] = script.Image
	}
	names := map[string]string{}
	for _, a := range v.Activities {
		names[a.ID] = a.Name
	}
	parents := map[string][]string{}
	order := map[string][]string{}
	for _, edge := range v.Dependencies {
		if !edge.TransfersWorkspace() {
			order[edge.ActivityID] = append(order[edge.ActivityID], names[edge.DependsOnActivityID])
			continue
		}
		parents[edge.ActivityID] = append(parents[edge.ActivityID], names[edge.DependsOnActivityID])
	}
	var nodes []harness.FlowNode
	for _, a := range v.Activities {
		script, _ := a.Metadata["flowActivity"].(string)
		if prior[a.Name] && script == "" {
			continue
		}
		if script == "" || prior[a.Name] {
			return nil, errors.New("reference every new script inside flow.steps and keep earlier activities outside the flow")
		}
		exe := a.Command.Executable
		if exe == nil || exe.Source.Type != domain.ExecutableSourceOCI || !slices.Contains(allowed, exe.Source.Reference) {
			return nil, errors.New("native flow must use only permitted containers")
		}
		op, _ := a.Metadata["flowOperator"].(string)
		role, _ := a.Metadata["flowRole"].(string)
		branch, _ := a.Metadata["flowBranch"].(string)
		iteration, _ := a.Metadata["flowIteration"].(int)
		calls, _ := a.Metadata["flowEmbeddedCalls"].([]string)
		if a.Metadata["flowDynamicCalls"] == true {
			return nil, errors.New("use explicit items so the harness can bound the iteration count")
		}
		for _, name := range calls {
			if images[name] != exe.Source.Reference {
				return nil, errors.New("all commands inside a combined operator must use the first script's image")
			}
		}
		nodes = append(nodes, harness.FlowNode{
			Calls: calls, OrderOnly: order[a.ID],
			Name: a.Name, Script: script, Image: exe.Source.Reference, Operator: op,
			Role: role, Branch: branch, Iteration: iteration, DependsOn: parents[a.ID],
		})
	}
	return nodes, nil
}

// Default synthetic activity names include the total number of scripts. Pin
// them before compilation so appending a later consumer can't rename a producer.
func pinOperatorNames(flow *requests.Flow) {
	i := 0
	var visit func([]requests.Step)
	visit = func(steps []requests.Step) {
		for n := range steps {
			s := &steps[n]
			switch s.Operator {
			case "wait", "approval", "webhook", "try", "quorum":
				if s.ID == "" {
					i++
					s.ID = fmt.Sprintf("harness-%s-%d", s.Operator, i)
				}
			}
			for _, children := range [][]requests.Step{s.Steps, s.Then, s.Else, s.Default, s.Catch, s.Finally} {
				visit(children)
			}
			if s.Repeat != nil {
				visit(s.Repeat.Steps)
			}
			for _, key := range slices.Sorted(maps.Keys(s.Cases)) {
				visit(s.Cases[key])
			}
		}
	}
	visit(flow.Steps)
	for _, key := range slices.Sorted(maps.Keys(flow.Blocks)) {
		visit(flow.Blocks[key])
	}
}
