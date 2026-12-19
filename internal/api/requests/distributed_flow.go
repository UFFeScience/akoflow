package requests

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/UFFeScience/akoflow/internal/domain"
)

type flowExpansion struct {
	recoveryPath   string
	declaredInputs []string
	definitions    map[string]WorkflowActivity
	nodes          []WorkflowActivity
	previous       []string
	block          string
}

type flowScope struct {
	stop      *string
	refs      map[string]flowOutput
	exports   map[string]string
	guards    string
	path      string
	iteration int
	branch    string
	op        string
	env       map[string]string
}

type flowOutput struct {
	path     string
	producer string
}

func expandFlow(spec WorkflowSpec, shared []WorkflowActivity) ([]WorkflowActivity, error) {
	block := shared[0]
	exp := flowExpansion{definitions: map[string]WorkflowActivity{}, previous: block.DependsOn, block: block.Name}
	exp.declaredInputs = block.DependsOn
	for _, activity := range spec.Activities {
		exp.definitions[activity.Name] = activity
	}
	scope := flowScope{refs: map[string]flowOutput{}, path: "s"}
	if err := exp.sequence(spec.Flow.Steps, scope); err != nil {
		return nil, err
	}
	for _, node := range shared[1:] {
		parents := []string{}
		for _, parent := range node.DependsOn {
			if parent == block.Name {
				parents = append(parents, exp.previous...)
			} else {
				parents = append(parents, parent)
			}
		}
		node.DependsOn = parents
		exp.nodes = append(exp.nodes, node)
	}
	return exp.nodes, validateFlowGraph(exp.nodes)
}

func (exp *flowExpansion) sequence(steps []Step, scope flowScope) error {
	for index, step := range steps {
		child := scope
		if step.op != "" {
			child.op = step.op
		}
		child.path = fmt.Sprintf("%s%d", scope.path, index)
		switch {
		case step.OnSuccess != "":
			if step.OnSuccess != "stop" && scope.stop == nil {
				return fmt.Errorf("%s requires a loop", step.OnSuccess)
			}
			exp.add(step, child, "decision")
			guard := " " + exp.previous[0] + "=1"
			scope.guards += guard
			if step.OnSuccess == "break" {
				*scope.stop += guard
			}
		case step.op == "quorum" && len(step.fork) > 0:
			if err := exp.votes(step, child); err != nil {
				return err
			}
		case step.op == "switch":
			if err := exp.choose(step, child); err != nil {
				return err
			}
		case len(step.fork) > 0:
			if err := exp.fanout(step, child); err != nil {
				return err
			}
		case step.Activity != "":
			exp.add(step, child, "script")
		case step.If != nil:
			exp.add(*step.If, child, "decision")
			decision := exp.previous[0]
			for code, branch := range [][]Step{step.Then, step.Else} {
				nested := child
				nested.refs = maps.Clone(scope.refs)
				nested.path += fmt.Sprintf("b%d-", code)
				nested.branch = []string{"true", "false"}[code]
				nested.guards += fmt.Sprintf(" %s=%d", decision, code)
				if err := exp.sequence(branch, nested); err != nil {
					return err
				}
			}
		case step.Repeat != nil:
			if err := exp.repeat(step, child); err != nil {
				return err
			}
		}
		if len(exp.nodes) > 10000 {
			return fmt.Errorf("flow exceeds 10000 planned activities")
		}
	}
	return nil
}

func (exp *flowExpansion) repeat(step Step, scope flowScope) error {
	r := step.Repeat
	for iteration := 1; iteration <= r.MaxIterations; iteration++ {
		inner := scope
		inner.path += "r"
		inner.iteration = iteration
		nextGuard := ""
		inner.stop = &nextGuard
		if r.before != "" {
			check := inner
			check.path += "w"
			exp.add(Step{Activity: r.before}, check, "decision")
			inner.guards += " " + exp.previous[0] + "=0"
			nextGuard = " " + exp.previous[0] + "=0"
		}
		inner.refs = maps.Clone(scope.refs)
		if err := exp.sequence(r.Steps, inner); err != nil {
			return err
		}
		if r.Until != nil {
			inner.path += "u"
			inner.exports = r.Outputs
			exp.add(*r.Until, inner, "until")

			// Only the preceding iteration is needed. A skipped condition stops the next iteration.
			nextGuard += " " + exp.previous[0] + "=1"
		}
		if nextGuard != "" {
			scope.guards = nextGuard
		}
		for key, ref := range r.Outputs {
			scope.refs["steps."+step.ID+".outputs."+key] = inner.refs[ref]
		}
	}
	return nil
}

func (exp *flowExpansion) add(call Step, scope flowScope, role string) {
	a := exp.definitions[call.Activity]
	a.Name = fmt.Sprintf("%s-%03d", call.Activity, len(exp.nodes)+1)
	if scope.iteration > 0 {
		a.Name += fmt.Sprintf("-i%d", scope.iteration)
	}
	a.DependsOn = exp.previous
	if a.Metadata["isolatedActivity"] == true {
		a.DependsOn = uniqueParents(a.DependsOn, exp.declaredInputs)
	}
	metadata := maps.Clone(a.Metadata)
	a.Metadata = map[string]any{
		"flowActivity": call.Activity, "flowBlock": exp.block, "flowRole": role,
		"flowIteration": scope.iteration, "flowBranch": scope.branch, "flowGuards": strings.TrimSpace(scope.guards),
		"flowInputs": call.Inputs, "flowOutputs": a.Outputs, "flowScript": a.Run,
	}
	recordGeneratedCalls(a, call)
	if call.recovery != nil {
		a.Run = exp.recoveryScript(call.recovery, scope.path, a.Run)
		a.Metadata["flowBranch"] = call.recovery.phase
	}
	for key, value := range metadata {
		if !strings.HasPrefix(key, "flow") {
			a.Metadata[key] = value
		}
	}
	var script strings.Builder
	if scope.op != "" {
		a.Metadata["flowOperator"] = scope.op
	}
	if call.gate != "" {
		a.Metadata["flowGate"] = call.gate
		a.Metadata["flowTimeout"] = call.waitSeconds
	}

	script.WriteString("set -eu\nroot=$PWD\n")
	script.WriteString("export AKOFLOW_ROOT=$root\n")
	for _, key := range slices.Sorted(maps.Keys(scope.env)) {
		fmt.Fprintf(&script, "export %s=%s\n", key, shellLiteral(scope.env[key]))
	}
	if len(scope.env) > 0 {
		a.Metadata["flowParameters"] = scope.env
	}
	fmt.Fprintf(&script, "export AKOFLOW_ITERATION=%d\n", scope.iteration)
	fmt.Fprintf(&script, "mkdir -p flow-files/%s\ncd flow-files/%s\n", scope.path, scope.path)
	scope.bindInputs(&script, &a, call)
	for _, key := range slices.Sorted(maps.Keys(a.Outputs)) {
		file := a.Outputs[key].Path
		if !inputPath(a.Inputs, file) {
			fmt.Fprintf(&script, "rm -f -- %s\n", file)
		}
	}
	if len(call.WebhookFields) > 0 {
		a.Metadata["flowWebhookFields"] = call.WebhookFields
		script.WriteString("export AKOFLOW_WEBHOOK_JSON=\"${1:?missing webhook payload}\"\nprintf '%s\\n' \"$AKOFLOW_WEBHOOK_JSON\" > webhook.json\n")
	}
	script.WriteString("status=0\nbash -c '" + strings.ReplaceAll(a.Run, "'", "'\\''") + "' || status=$?\n")
	if role == "vote" {
		script.WriteString("echo \"$status\" > .ako-vote\nprintf '\\nAKOFLOW_DECISION=%s\\n' \"$status\"\n")
	} else if role == "switch" {
		script.WriteString("printf '\\nAKOFLOW_DECISION=%s\\n' \"$status\"\n")
	} else if role == "script" {
		script.WriteString("if ((status)); then exit \"$status\"; fi\n")
	} else {
		script.WriteString("if ((status>1)); then exit \"$status\"; fi\nprintf '\\nAKOFLOW_DECISION=%s\\n' \"$status\"\n")
	}
	for _, key := range slices.Sorted(maps.Keys(a.Outputs)) {
		file := a.Outputs[key].Path
		fmt.Fprintf(&script, "test -f %s || exit 2\n", file)
		if call.ID != "" {
			scope.refs["steps."+call.ID+".outputs."+key] = flowOutput{path: scope.path + "/" + file, producer: a.Name}
		}
	}
	scope.exportRepeatOutputs(&script, &a)
	a.Command = domain.ActivityCommand{Executable: a.Command.Executable, Entrypoint: "bash", Arguments: []string{"-c", script.String()}}
	exp.nodes = append(exp.nodes, a)
	exp.previous = []string{a.Name}
}

func (scope flowScope) bindInputs(script *strings.Builder, activity *WorkflowActivity, call Step) {
	for _, key := range slices.Sorted(maps.Keys(activity.Inputs)) {
		source := scope.refs[call.Inputs[key]]
		if activity.Metadata["isolatedActivity"] == true {
			activity.DependsOn = uniqueParents(activity.DependsOn, []string{source.producer})
		}
		fmt.Fprintf(script, "cp \"$root/flow-files/%s\" %s\n", source.path, activity.Inputs[key].Path)
	}
}

// A repeat can stop before its final planned iteration. Its last executed
// condition becomes the direct producer when the supervisor bypasses skipped
// iterations. Publish only the named exports at the same path on each pass.
func (scope flowScope) exportRepeatOutputs(script *strings.Builder, activity *WorkflowActivity) {
	if activity.Metadata["isolatedActivity"] != true {
		return
	}
	for _, key := range slices.Sorted(maps.Keys(scope.exports)) {
		ref := scope.exports[key]
		source := scope.refs[ref]
		if source.producer == activity.Name {
			continue
		}
		activity.DependsOn = uniqueParents(activity.DependsOn, []string{source.producer})
		file := ".ako-repeat-" + key
		fmt.Fprintf(script, "cp \"$root/flow-files/%s\" %s\n", source.path, file)
		scope.refs[ref] = flowOutput{path: scope.path + "/" + file, producer: activity.Name}
	}
}

func inputPath(files map[string]FlowFile, path string) bool {
	for _, file := range files {
		if file.Path == path {
			return true
		}
	}
	return false
}

func recordGeneratedCalls(a WorkflowActivity, call Step) {
	if a.authoredScript != nil {
		a.Metadata["flowScript"] = *a.authoredScript
		a.Metadata["flowGenerated"] = true
		if len(call.embeddedCalls) != 0 {
			a.Metadata["flowEmbeddedCalls"] = call.embeddedCalls
		}
		if call.dynamicCalls {
			a.Metadata["flowDynamicCalls"] = true
		}
	}
}
