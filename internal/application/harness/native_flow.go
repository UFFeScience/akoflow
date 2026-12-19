package harness

import (
	"encoding/json"
	"errors"
	"regexp"
)

// Only the native compiler may fill Nodes. The model supplies the same
// operator tree as the editor, with commands confined to reviewed actions.
type FlowPlan struct {
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition"`
	Nodes      []FlowNode      `json:"nodes"`
}

type FlowNode struct {
	OrderOnly []string `json:"orderOnly,omitempty"`
	Calls     []string `json:"calls,omitempty"`
	Name      string   `json:"name"`
	Script    string   `json:"script"`
	Image     string   `json:"image"`
	Operator  string   `json:"operator,omitempty"`
	Role      string   `json:"role,omitempty"`
	Branch    string   `json:"branch,omitempty"`
	Iteration int      `json:"iteration,omitempty"`
	DependsOn []string `json:"dependsOn"`
}

type CompileFlow func(run *Run, scripts []Activity, definition json.RawMessage) (*FlowPlan, error)

var operatorWords = regexp.MustCompile(`(?i)\b(if|else|branch|condition|conditional|switch|repeat|foreach|for each|matrix|pipeline|quorum|try|catch|wait|webhook|approval|sub[- ]?workflow|` +
	`condiç[aã]o|condicional|sen[aã]o|repita|repetir|para cada|matriz|qu[oó]rum|aguarde|espera|aprovaç[aã]o|operador(es)?)\b`)

func mentionsOperator(text string) bool {
	return operatorWords.MatchString(text)
}

func wantsOperators(r Request) bool {
	if len(r.Containers) == 0 || r.Provider == "builtin" {
		return false
	}
	// Keep constrained DAG decoding for small local models on ordinary goals.
	return r.Provider != "ollama" || mentionsOperator(r.Goal) || mentionsOperator(r.Context)
}

func (s State) prepareFlow(run *Run, d Decision, nodes []Activity, compile CompileFlow) (*FlowPlan, error) {
	if compile == nil || len(s.Containers) == 0 || len(nodes) == 0 || !d.Done && !s.GoalLoop {
		return nil, errors.New("use flow only with container scripts and set done=true for the final batch")
	}
	if len(d.Flow) > 16<<10 || len(nodes) != len(d.Actions) {
		return nil, errors.New("use a compact flow and express repetition inside flow.steps")
	}
	for _, node := range nodes {
		if len(node.DependsOn) > 0 {
			return nil, errors.New("for flow scripts leave dependsOn empty and use flow.dependsOn for earlier batches")
		}
	}
	plan, err := compile(run, nodes, d.Flow)
	if err != nil {
		return nil, err
	}
	if plan == nil || len(plan.Nodes) == 0 || len(plan.Nodes) > s.ActivitiesLeft {
		return nil, errors.New("the expanded flow must fit the remaining activity budget")
	}
	if s.Profile.ID == "cautious" && len(plan.Nodes) > 1 {
		return nil, errors.New("one at a time permits only one physical activity per step. Use individual actions")
	}
	calls := map[string]int{}
	for _, node := range plan.Nodes {
		scripts := node.Calls
		if len(scripts) == 0 {
			scripts = []string{node.Script}
		}
		for _, script := range scripts {
			calls[script]++
			if calls[script] > max(1, s.MaxPerTemplate) {
				return nil, errors.New("flow iterations must respect maxPerTemplate")
			}
		}
	}
	return plan, nil
}
