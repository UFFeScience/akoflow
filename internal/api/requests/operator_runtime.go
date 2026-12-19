package requests

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

func (b *operatorBuilder) script(name string) (string, error) {
	for _, a := range b.spec.Activities {
		if a.Name == name && a.Run != "" && len(a.Inputs)+len(a.Outputs) == 0 {
			b.used[name] = true
			return "bash -c " + shellLiteral(a.Run), nil
		}
	}
	return "", fmt.Errorf("expected a script without file bindings: %q", name)
}

func (b *operatorBuilder) synthetic(s Step, script, gate string, timeout float64) ([]Step, error) {
	name := fmt.Sprintf("op-%s-%d", s.Operator, len(b.spec.Activities)+1)
	if s.ID != "" {
		name = s.ID
	}
	for _, a := range b.spec.Activities {
		if name == a.Name {
			return nil, fmt.Errorf("operator name collision: %s", name)
		}
	}
	var authored string
	activity := WorkflowActivity{Name: name, Run: script, authoredScript: &authored}
	if s.Activity != "" {
		for _, a := range b.spec.Activities {
			if a.Name == s.Activity {
				authored = a.Run
				if b.isolated {
					activity.Image, activity.CPULimit, activity.MemoryLimit = a.Image, a.CPULimit, a.MemoryLimit
					activity.Metadata = maps.Clone(a.Metadata)
				}
				break
			}
		}
	}
	if b.isolated {
		if activity.Metadata == nil {
			activity.Metadata = map[string]any{}
		}
		activity.Metadata["isolatedActivity"] = true
	}
	b.spec.Activities = append(b.spec.Activities, activity)
	node := Step{Activity: name, ID: s.ID, gate: gate, waitSeconds: timeout}
	switch {
	case s.Operator == "try" || s.Operator == "quorum" && s.Mode != "":
		for _, group := range [][]Step{s.Steps, s.Catch, s.Finally} {
			for _, call := range group {
				node.embeddedCalls = append(node.embeddedCalls, call.Activity)
			}
		}
	case s.Operator == "webhook" && s.Activity != "" && len(s.WebhookFields) > 0:
		node.embeddedCalls = []string{s.Activity}
	case s.Mode == "file" && s.Operator != "wait":
		node.dynamicCalls = true
	}
	return []Step{node}, nil
}

func (b *operatorBuilder) switchStep(s Step, depth int) ([]Step, error) {
	if len(s.Cases) == 0 {
		return nil, fmt.Errorf("cases required")
	}
	node := Step{Activity: s.Activity, OperatorSpec: OperatorSpec{Cases: s.Cases}}
	for _, code := range slices.Sorted(maps.Keys(s.Cases)) {
		n, err := strconv.Atoi(code)
		if err != nil || n < 0 || n > 255 || strconv.Itoa(n) != code {
			return nil, fmt.Errorf("invalid exit code %s", code)
		}
		branch, err := b.lower(s.Cases[code], depth)
		if err != nil {
			return nil, err
		}
		node.fork = append(node.fork, branch)
	}
	if len(s.Default) > 0 {
		branch, err := b.lower(s.Default, depth)
		if err != nil {
			return nil, err
		}
		node.fork = append(node.fork, branch)
	}
	return []Step{node}, nil
}

func (exp *flowExpansion) choose(step Step, scope flowScope) error {
	if _, ok := exp.definitions[step.Activity]; !ok {
		return fmt.Errorf("unknown switch activity")
	}
	exp.add(step, scope, "switch")
	decision := exp.previous[0]
	codes := slices.Sorted(maps.Keys(step.Cases))
	for i, branch := range step.fork {
		child := scope
		child.refs = maps.Clone(scope.refs)
		child.branch = "default"
		if i < len(codes) {
			child.branch = codes[i]
		}
		child.path += fmt.Sprintf("c%d-", i)
		guard := "!" + strings.Join(codes, ",")
		if i < len(codes) {
			guard = codes[i]
		}
		child.guards += " " + decision + "=" + guard
		if err := exp.sequence(branch, child); err != nil {
			return err
		}
	}
	return nil
}

func (b *operatorBuilder) runtime(s Step, depth int) ([]Step, error) {
	switch s.Operator {
	case "approval", "webhook":
		return b.gate(s)
	case "wait":
		if s.Mode == "file" {
			return b.sensor(s)
		}
		return b.gate(s)
	case "quorum":
		if s.Mode != "" {
			if s.Minimum != 0 || s.MaxParallel != 0 {
				return nil, fmt.Errorf("first result modes do not accept minimum or maxParallel")
			}
			if b.isolated {
				return nil, fmt.Errorf("first-result joins share a container. Use quorum with minimum and separate activities")
			}
			return b.join(s)
		}
		return b.distributedJoin(s)
	case "try":
		return b.recoverStep(s)
	default:
		return nil, fmt.Errorf("unknown operator %q", s.Operator)
	}
}
func (b *operatorBuilder) fileItems(s Step) ([]Step, error) {
	if !fileName.MatchString(s.File) {
		return nil, fmt.Errorf("file required")
	}
	cmd, err := b.script(s.Activity)
	if err != nil {
		return nil, err
	}
	return b.synthetic(s, "set -eu\nn=0\nfor input in \"$AKOFLOW_ROOT\"/flow-files/*/"+s.File+"; do\nwhile IFS= read -r AKOFLOW_ITEM || [[ -n $AKOFLOW_ITEM ]];do\n"+
		"(( ++n<=10000 )) || exit 2\nexport AKOFLOW_ITEM AKOFLOW_ITERATION=$n\n"+cmd+" </dev/null\ndone < \"$input\"\ndone", "", 0)
}

func (b *operatorBuilder) commands(steps []Step) ([]string, error) {
	var commands []string
	for _, call := range steps {
		if call.Operator != "" || call.If != nil || call.Repeat != nil {
			return nil, fmt.Errorf("expected direct activity calls")
		}
		cmd, err := b.script(call.Activity)
		if err != nil {
			return nil, err
		}
		commands = append(commands, cmd)
	}
	return commands, nil
}

func (b *operatorBuilder) recoverStep(s Step) ([]Step, error) {
	body, err := b.commands(s.Steps)
	if err != nil || len(body) == 0 {
		return nil, fmt.Errorf("try body requires scripts")
	}
	handler, err := b.commands(s.Catch)
	if err != nil {
		return nil, err
	}
	cleanup, err := b.commands(s.Finally)
	if err != nil {
		return nil, err
	}
	if b.isolated {
		return isolatedTry(s), nil
	}
	script := "rc=0\n" + strings.Join(body, " && ") + " || rc=$?\n"
	if len(handler) > 0 {
		script += "if ((rc));then\nexport AKOFLOW_ERROR=$rc\n" + strings.Join(handler, " && ") + "\n"
		if s.Mode == "compensate" {
			script += "if (($?));then exit 1;fi\n"
		} else {
			script += "rc=$?\n"
		}
		script += "fi\n"
	}
	for _, cmd := range cleanup {
		script += cmd + " || rc=$?\n"
	}
	return b.synthetic(s, script+"exit $rc", "", 0)
}

func (b *operatorBuilder) join(s Step) ([]Step, error) {
	commands, err := b.commands(s.Steps)
	if err != nil || len(commands) == 0 || len(commands) > 64 {
		return nil, fmt.Errorf("join requires 1..64 scripts")
	}
	script := "set -u\nwork=$(mktemp -d) || exit 2\npids=()\n"
	script += "cleanup(){ set +u; for pid in \"${pids[@]}\"; do kill \"$pid\" 2>/dev/null || :; done; wait; rm -rf \"$work\"; }\ntrap cleanup EXIT\n"
	for i, cmd := range commands {
		script += fmt.Sprintf("( %s ) &\npids+=($!)\n", cmd)
		_ = i
	}
	script += fmt.Sprintf("ok=0\nleft=%d\nwhile ((left));do\n", len(commands))
	script += "for n in \"${!pids[@]}\";do pid=${pids[n]}; if kill -0 \"$pid\" 2>/dev/null;then continue;fi\n"
	if s.Mode == "race" {
		script += "wait \"$pid\";exit $?\n"
	}
	script += "if wait \"$pid\";then ((++ok));fi\nunset 'pids[n]'\n((left--))\n"
	script += "if ((ok>=1));then echo \"join $ok\";exit 0;fi\ndone\nsleep 0.05\ndone\nexit 1"
	return b.synthetic(s, script, "", 0)
}
func (b *operatorBuilder) sensor(s Step) ([]Step, error) {
	if !fileName.MatchString(s.File) {
		return nil, fmt.Errorf("file required")
	}
	d, err := seconds(s.Timeout)
	if err != nil {
		return nil, err
	}
	cmd := "until compgen -G \"$AKOFLOW_ROOT/flow-files/*/" + s.File + "\" >/dev/null;do sleep 0.1;done"
	return b.synthetic(s, "timeout "+d+" bash -c "+shellLiteral(cmd), "", 0)
}
func (b *operatorBuilder) gate(s Step) ([]Step, error) {
	duration := s.Timeout
	if s.Operator == "wait" {
		duration = s.Delay
	}
	d, err := seconds(duration)
	if err != nil {
		return nil, err
	}
	n, _ := strconv.ParseFloat(d, 64)
	if s.Operator == "webhook" && len(s.WebhookFields) > 0 {
		return b.webhook(s, n)
	}
	return b.synthetic(s, "echo "+s.Operator+" released", s.Operator, n)
}

func (b *operatorBuilder) webhook(s Step, seconds float64) ([]Step, error) {
	if len(s.WebhookFields) > 64 {
		return nil, fmt.Errorf("webhook accepts up to 64 fields")
	}
	for name, kind := range s.WebhookFields {
		if len(name) > 64 || !flowName.MatchString(name) {
			return nil, fmt.Errorf("invalid webhook field name %q", name)
		}
		switch kind {
		case "string", "integer", "number", "boolean":
		default:
			return nil, fmt.Errorf("invalid webhook type %q for %s", kind, name)
		}
	}
	script := "echo webhook released"
	if s.Activity != "" {
		cmd, err := b.script(s.Activity)
		if err != nil {
			return nil, err
		}
		script = cmd
	}
	steps, err := b.synthetic(s, script, "webhook", seconds)
	if err != nil {
		return nil, err
	}
	steps[0].WebhookFields = maps.Clone(s.WebhookFields)
	return steps, nil
}
