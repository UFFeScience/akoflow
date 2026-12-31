package requests

import (
	"fmt"
	"maps"
	"strings"
)

func (b *operatorBuilder) distributedJoin(s Step) ([]Step, error) {
	if len(s.Steps) < 1 || len(s.Steps) > 64 || s.MaxParallel < 0 {
		return nil, fmt.Errorf("expected 1..64 participants and nonnegative maxParallel")
	}
	node := Step{op: s.Operator, limit: s.MaxParallel}
	for _, call := range s.Steps {
		if call.Operator != "" || call.If != nil || call.Repeat != nil || len(call.Inputs) > 0 || len(call.Then)+len(call.Else) > 0 {
			return nil, fmt.Errorf("expected direct participant")
		}
		if _, err := b.script(call.Activity); err != nil {
			return nil, err
		}
		node.fork = append(node.fork, []Step{call})
	}
	{
		if s.Minimum < 1 || s.Minimum > len(node.fork) {
			return nil, fmt.Errorf("invalid quorum")
		}
		node.Minimum = s.Minimum
	}
	final, err := b.synthetic(s, fmt.Sprintf("echo 'join %d'", len(node.fork)), "", 0)
	if err != nil {
		return nil, err
	}
	node.Activity = final[0].Activity
	return []Step{node}, nil
}

func (exp *flowExpansion) votes(step Step, scope flowScope) error {
	width := step.limit
	if width == 0 || width > len(step.fork) {
		width = len(step.fork)
	}
	start := exp.previous
	isolated := exp.definitions[step.Activity].Metadata["isolatedActivity"] == true
	tails := make([]string, width)
	var votes []string
	var tally strings.Builder
	tally.WriteString("set -eu\nok=0\n")
	for i, branch := range step.fork {
		child := scope
		child.path += fmt.Sprintf("v%d-", i)
		child.refs = maps.Clone(scope.refs)
		exp.previous = start
		if i >= width && !isolated {
			exp.previous = []string{tails[i%width]}
		}
		exp.add(branch[0], child, "vote")
		if i >= width && isolated {
			orderBranch(exp.nodes[len(exp.nodes)-1:], []string{tails[i%width]})
		}
		tails[i%width] = exp.previous[0]
		votes = append(votes, exp.previous[0])
		fmt.Fprintf(&tally, "read -r vote < \"$AKOFLOW_ROOT/flow-files/%s/.ako-vote\"\nif [[ $vote == 0 ]];then ((++ok));fi\n", child.path)
	}
	fmt.Fprintf(&tally, "echo \"join $ok\"\n((ok >= %d))", step.Minimum)
	result := exp.definitions[step.Activity]
	result.Run = tally.String()
	exp.definitions[step.Activity] = result
	exp.previous = tails
	// An isolated voter cannot pass along an earlier voter's ballot. The
	// tally must receive every ballot directly, even with bounded parallelism.
	if isolated {
		exp.previous = votes
	}
	exp.add(Step{Activity: step.Activity}, scope, "script")
	return nil
}
