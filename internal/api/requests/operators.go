package requests

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

type OperatorSpec struct {
	Mode          string            `json:"mode,omitempty"`
	WebhookFields map[string]string `json:"webhookFields,omitempty"`
	Operator      string            `json:"operator,omitempty"`
	Steps         []Step            `json:"steps,omitempty"`
	Items         []any             `json:"items,omitempty"`
	Parameters    map[string][]any  `json:"parameters,omitempty"`
	MaxParallel   int               `json:"maxParallel,omitempty"`
	MaxIterations int               `json:"maxIterations,omitempty"`
	Start         int               `json:"start,omitempty"`
	End           int               `json:"end,omitempty"`
	Stride        int               `json:"stride,omitempty"`
	Size          int               `json:"size,omitempty"`
	Cases         map[string][]Step `json:"cases,omitempty"`
	Default       []Step            `json:"default,omitempty"`
	Reference     string            `json:"reference,omitempty"`
	Condition     string            `json:"condition,omitempty"`

	Delay   string `json:"delay,omitempty"`
	Timeout string `json:"timeout,omitempty"`
	Minimum int    `json:"minimum,omitempty"`

	File    string `json:"file,omitempty"`
	Catch   []Step `json:"catch,omitempty"`
	Finally []Step `json:"finally,omitempty"`
}

type operatorBuilder struct {
	spec  WorkflowSpec
	used  map[string]bool
	calls int
}

func prepareOperators(spec WorkflowSpec) (WorkflowSpec, error) {
	flow := *spec.Flow
	spec.Flow = &flow
	spec.Activities = slices.Clone(spec.Activities)
	b := operatorBuilder{spec: spec, used: map[string]bool{}}
	steps, err := b.lower(flow.Steps, 0)
	if err != nil {
		return spec, err
	}
	flow.Steps = steps
	calls := map[string]bool{}
	if err = collectCalls(steps, calls, 0); err != nil {
		return spec, err
	}
	b.spec.Activities = slices.DeleteFunc(b.spec.Activities, func(a WorkflowActivity) bool { return b.used[a.Name] && !calls[a.Name] })
	return b.spec, nil
}

func (b *operatorBuilder) lower(steps []Step, depth int) ([]Step, error) {
	if depth > 12 {
		return nil, fmt.Errorf("operator nesting exceeds 12 levels")
	}
	var out []Step
	for _, s := range steps {
		b.calls++
		if b.calls > 10000 {
			return nil, fmt.Errorf("too many steps")
		}
		if s.OnSuccess != "" && (s.Operator != "" || s.Activity == "" || !slices.Contains([]string{"break", "continue", "stop"}, s.OnSuccess) || b.spec.Flow.Placement == "shared") {
			return nil, fmt.Errorf("invalid onSuccess control")
		}
		if len(s.WebhookFields) > 0 && s.Operator != "webhook" {
			return nil, fmt.Errorf("webhookFields requires webhook")
		}
		if s.Operator != "" {
			if b.spec.Flow.Placement == "shared" || s.If != nil || s.Repeat != nil {
				return nil, fmt.Errorf("operators require perActivity placement and one action per step")
			}
			nodes, err := b.operator(s, depth+1)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", s.Operator, err)
			}
			if len(nodes) == 0 {
				return nil, fmt.Errorf("empty %s", s.Operator)
			}
			for i := range nodes {
				if nodes[i].op == "" {
					nodes[i].op = s.Operator
				}
			}
			out = append(out, nodes...)
			continue
		}
		if stringData, _ := json.Marshal(s.OperatorSpec); string(stringData) != "{}" {
			return nil, fmt.Errorf("missing operator")
		}
		var err error
		if s.Repeat != nil {
			r := *s.Repeat
			r.Steps, err = b.lower(r.Steps, depth+1)
			if err != nil {
				return nil, err
			}
			s.Repeat = &r
		}
		if s.If != nil {
			s.Then, err = b.lower(s.Then, depth+1)
			if err != nil {
				return nil, err
			}
			s.Else, err = b.lower(s.Else, depth+1)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func (b *operatorBuilder) operator(s Step, depth int) ([]Step, error) {
	if s.Mode != "" && !slices.Contains(operatorModes[s.Operator], s.Mode) {
		return nil, fmt.Errorf("invalid mode %q", s.Mode)
	}
	switch s.Operator {
	case "subworkflow":
		return b.lower(b.spec.Flow.Blocks[s.Reference], depth)
	case "foreach", "matrix", "pipeline":
		if s.Mode == "file" {
			return b.fileItems(s)
		}
		return b.branches(s, depth)
	case "switch":
		return b.switchStep(s, depth)
	case "if":
		if s.Condition == "" {
			return nil, fmt.Errorf("missing condition")
		}
		yes, err := b.lower(s.Then, depth)
		if err != nil {
			return nil, err
		}
		no, err := b.lower(s.Else, depth)
		return []Step{{If: &Step{Activity: s.Condition}, Then: yes, Else: no}}, err
	case "repeat":
		if s.Mode == "" && s.Condition == "" {
			body, err := b.lower(s.Steps, depth)
			return []Step{{Repeat: &Repeat{Steps: body, MaxIterations: s.MaxIterations}}}, err
		}
		if s.Condition == "" || s.Mode == "" {
			return nil, fmt.Errorf("conditional repeat requires mode and condition")
		}
		if s.Mode == "before" {
			if _, err := b.script(s.Condition); err != nil {
				return nil, err
			}
			body, err := b.lower(s.Steps, depth)
			return []Step{{Repeat: &Repeat{Steps: body, MaxIterations: s.MaxIterations, before: s.Condition}}}, err
		}
		body, err := b.lower(s.Steps, depth)
		return []Step{{Repeat: &Repeat{Steps: body, MaxIterations: s.MaxIterations, Until: &Step{Activity: s.Condition}}}}, err
	default:
		return b.runtime(s, depth)
	}
}

func shellLiteral(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }

func scalar(value any) (string, error) {
	if text, ok := value.(string); ok {
		if strings.ContainsRune(text, 0) {
			return "", fmt.Errorf("NUL in item")
		}
		return text, nil
	}
	raw, err := json.Marshal(value)
	return string(raw), err
}

func collection(s Step) ([]map[string]string, error) {
	if s.Operator == "matrix" {
		return product(s.Parameters)
	}
	items := s.Items
	if s.Mode == "range" {
		if s.Stride == 0 {
			s.Stride = 1
		}
		items = nil
		for n := s.Start; (s.Stride > 0 && n < s.End) || (s.Stride < 0 && n > s.End); n += s.Stride {
			if len(items) >= 10000 {
				return nil, fmt.Errorf("range too large")
			}
			items = append(items, n)
		}
	}
	if s.Mode == "batch" {
		if s.Size < 1 {
			return nil, fmt.Errorf("positive size required")
		}
		var batches []any
		for chunk := range slices.Chunk(items, s.Size) {
			batches = append(batches, chunk)
		}
		items = batches
	}
	var result []map[string]string
	for _, item := range items {
		value, err := scalar(item)
		if err != nil {
			return nil, err
		}
		result = append(result, map[string]string{"AKOFLOW_ITEM": value})
	}
	return result, nil
}

func product(params map[string][]any) ([]map[string]string, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("matrix requires parameters")
	}
	rows := []map[string]string{{}}
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(params)) {
		key := "AKOFLOW_PARAM_" + strings.ToUpper(name)
		if !flowName.MatchString(name) || strings.Contains(name, "-") || seen[key] || len(params[name]) == 0 || len(params[name]) > 10000/len(rows) {
			return nil, fmt.Errorf("invalid matrix axis %q or product too large", name)
		}
		seen[key] = true
		var next []map[string]string
		for _, row := range rows {
			for _, v := range params[name] {
				text, err := scalar(v)
				if err != nil {
					return nil, err
				}
				copy := maps.Clone(row)
				copy[key] = text
				next = append(next, copy)
			}
		}
		rows = next
	}
	return rows, nil
}

func (b *operatorBuilder) branches(s Step, depth int) ([]Step, error) {
	steps, err := b.lower(s.Steps, depth)
	if err != nil {
		return nil, err
	}
	if len(steps) == 0 || s.MaxParallel < 0 {
		return nil, fmt.Errorf("steps and nonnegative maxParallel required")
	}
	node := Step{limit: s.MaxParallel, op: s.Operator}
	{
		rows, err := collection(s)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 || len(rows) > 10000/len(steps) {
			return nil, fmt.Errorf("empty or oversized collection")
		}
		if s.Operator == "foreach" && s.Mode != "parallel" {
			if node.limit == 0 {
				node.limit = 1
			}
		}
		for i, row := range rows {
			branch := slices.Clone(steps)
			branch[0].env = row
			branch[0].lane = i + 1
			node.fork = append(node.fork, branch)
		}
	}
	return []Step{node}, nil
}

func (exp *flowExpansion) fanout(step Step, scope flowScope) error {
	start := exp.previous
	width := step.limit
	if width == 0 || width > len(step.fork) {
		width = len(step.fork)
	}
	ends := make([][]string, width)
	var upstream [][]string
	for i, branch := range step.fork {
		inner := scope
		inner.path += fmt.Sprintf("p%d-", i)
		inner.refs = maps.Clone(scope.refs)
		if branch[0].lane > 0 {
			inner.iteration = branch[0].lane
			inner.env = map[string]string{}
			maps.Copy(inner.env, scope.env)
			maps.Copy(inner.env, branch[0].env)
		}
		exp.previous = start
		if i >= width {
			exp.previous = ends[i%width]
		}
		var stages [][]string
		for j, call := range branch {
			if step.op == "pipeline" && i > 0 && width > 1 {
				exp.previous = uniqueParents(exp.previous, upstream[j])
			}
			stage := inner
			stage.path += fmt.Sprintf("t%d-", j)
			if err := exp.sequence([]Step{call}, stage); err != nil {
				return err
			}
			stages = append(stages, exp.previous)
		}
		upstream = stages
		ends[i%width] = exp.previous
	}
	exp.previous = slices.Concat(ends...)
	return nil
}

func uniqueParents(a, b []string) []string {
	out := slices.Clone(a)
	for _, name := range b {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func seconds(v string) (string, error) {
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 || d > 7*24*time.Hour {
		return "", fmt.Errorf("invalid duration %q", v)
	}
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64), nil
}

var operatorModes = map[string][]string{
	"repeat": {"before", "after"}, "foreach": {"range", "batch", "file", "parallel"},
	"quorum": {"any", "race"}, "try": {"compensate"}, "wait": {"file"},
}
