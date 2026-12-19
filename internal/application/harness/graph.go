package harness

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/UFFeScience/akoflow/internal/domain/workflow"
)

// RemainingCost subtracts the decimal values recorded in the journal. Rounding
// after each step could reject a final 0.1 estimate on a 0.3 budget.
func (r Request) RemainingCost(completed []Step) *float64 {
	if r.MaxEstimatedCost == nil {
		return nil
	}
	decimal := func(value float64) *big.Rat {
		// Request validation and plan admission reject non-finite estimates.
		n, _ := new(big.Rat).SetString(strconv.FormatFloat(value, 'g', -1, 64))
		return n
	}
	left := decimal(*r.MaxEstimatedCost)
	for _, step := range completed {
		left.Sub(left, decimal(step.EstimatedCost))
	}
	value, _ := left.Float64()
	return &value
}

func (r Request) Validate() (Profile, error) {
	var selected Profile
	for _, profile := range Profiles() {
		if profile.ID == r.ProfileID {
			selected = profile
		}
	}
	switch {
	case selected.ID == "":
		return selected, fmt.Errorf("unknown harness profile")
	case strings.TrimSpace(r.Goal) == "" || len(r.Goal) > 4096:
		return selected, fmt.Errorf("enter a goal of up to 4096 bytes")
	case len(r.Context) > 4096:
		return selected, fmt.Errorf("enter up to 4096 bytes of context")
	case !slices.Contains([]string{"compose", "execute", "simulate"}, r.Mode):
		return selected, fmt.Errorf("choose compose, execute or simulate")
	case r.Mode != "compose" && r.EnvironmentID == "":
		return selected, fmt.Errorf("select an environment for execution")
	case r.GoalLoop && (r.Mode != "execute" || len(r.Containers) == 0 || r.Provider == "builtin"):
		return selected, fmt.Errorf("goal monitoring needs real execution, allowed containers and a model")
	case r.Autonomous && (!r.GoalLoop || r.ReviewSteps):
		return selected, fmt.Errorf("authorize automatic execution only for a monitored run without step review")
	case !slices.Contains([]string{"builtin", "ollama", "opencode", "openrouter", "codex", "claude"}, r.Provider):
		return selected, fmt.Errorf("unknown provider")
	case r.Provider != "builtin" && strings.TrimSpace(r.Model) == "":
		return selected, fmt.Errorf("choose a model")
	case len(r.Model) > 256 || len(r.EnvironmentID) > 512 || len(r.WorkflowID) > 512 || (r.WorkflowID == "" && len(r.Containers) == 0):
		return selected, fmt.Errorf("invalid model, environment or workflow ID")
	case r.MaxSteps < 1 || r.MaxSteps > 32 || r.MaxActivities < 1 || r.MaxActivities > 100 || r.TimeoutMinutes < 1 || r.TimeoutMinutes > 1440:
		return selected, fmt.Errorf("choose 1–32 steps, 1–100 activities and 1–1440 minutes")
	case r.MaxEstimatedCost != nil && (*r.MaxEstimatedCost < 0 || math.IsInf(*r.MaxEstimatedCost, 0) || math.IsNaN(*r.MaxEstimatedCost) || r.Mode == "compose"):
		return selected, fmt.Errorf("a nonnegative estimated compute budget requires execution or simulation")
	case r.MaxPerTemplate < 0 || r.MaxPerTemplate > 100:
		return selected, fmt.Errorf("choose a maximum of 1–100 instances per template")
	case len(r.Containers) > 0:
		return selected, r.validateContainers()
	case r.RequiredActivity != "" && !slices.Contains(r.Activities, r.RequiredActivity):
		return selected, fmt.Errorf("required result must belong to the allowed catalog")
	case len(r.Activities) == 0 || len(r.Activities) > 100:
		return selected, fmt.Errorf("choose between 1 and 100 templates")
	}
	return selected, nil
}

func (r Request) Select(catalog []Template) ([]Template, error) {
	selected := make([]Template, 0, len(r.Activities))
	for _, t := range catalog {
		if !slices.Contains(r.Activities, t.Name) {
			continue
		}
		for _, dep := range t.DependsOn {
			if !slices.Contains(r.Activities, dep) {
				return nil, fmt.Errorf("%s requires %s in the allowed catalog", t.Name, dep)
			}
		}
		selected = append(selected, t)
	}
	if len(selected) != len(r.Activities) {
		return nil, fmt.Errorf("select unique, existing template names")
	}
	required, err := requiredPath(selected, r.RequiredActivity, nil)
	if err != nil {
		return nil, err
	}
	if pathWeight(selected, required) > r.MaxActivities || (r.ProfileID == "cautious" && len(required) > r.MaxSteps) {
		return nil, fmt.Errorf("budget cannot fit the required result and its dependencies")
	}
	if !canStart(selected, nil, r.MaxActivities, 1) {
		return nil, fmt.Errorf("no starting activity fits the configured budget")
	}
	return selected, nil
}

func canStart(catalog []Template, counts map[string]int, budget, limit int) bool {
	for _, a := range catalog {
		if counts[a.Name] >= max(1, limit) || (a.Atomic && counts[a.Name] > 0) || max(1, a.ActivityCount) > budget {
			continue
		}
		if !slices.ContainsFunc(a.DependsOn, func(dep string) bool { return counts[dep] == 0 }) {
			return true
		}
	}
	return false
}

// requiredPath lists the minimum outstanding work in dependency order.
func requiredPath(catalog []Template, target string, done map[string][]string) ([]string, error) {
	templates := map[string]Template{}
	for _, t := range catalog {
		templates[t.Name] = t
	}
	seen := map[string]bool{}
	visiting := map[string]bool{}
	var path []string
	var visit func(string) error
	visit = func(name string) error {
		if name == "" || len(done[name]) > 0 || seen[name] {
			return nil
		}
		item, ok := templates[name]
		if !ok || visiting[name] {
			return fmt.Errorf("invalid dependency path to %s", name)
		}
		visiting[name] = true
		for _, dep := range item.DependsOn {
			if err := visit(dep); err != nil {
				return err
			}
		}
		delete(visiting, name)
		seen[name] = true
		path = append(path, name)
		return nil
	}
	err := visit(target)
	return path, err
}

// Expand resolves a model's choices into an append-only DAG. Existing
// templates are immutable. Container permissions enable new authored steps.
func (s State) Expand(d Decision) ([]Activity, error) {
	if strings.TrimSpace(d.Reason) == "" || len(d.Reason) > 1500 {
		return nil, fmt.Errorf("provide a short reason")
	}
	if len(d.Actions) == 0 && (!d.Done && !s.CheckOnly || len(s.History) == 0) {
		return nil, fmt.Errorf("provide at least one new activity before finishing")
	}
	if len(s.Containers) > 0 {
		return s.generate(d.Actions)
	}
	reserved := map[string]bool{}
	templates := map[string]Template{}
	for _, t := range s.Catalog {
		reserved[workflow.Identifier(t.Name)] = true
		templates[t.Name] = t
	}
	used := map[string]bool{}
	byTemplate := map[string][]string{}
	for _, past := range s.History {
		for _, node := range past.Activities {
			used[node.Name] = true
			reserved[workflow.Identifier(node.Name)] = true
			byTemplate[node.Template] = append(byTemplate[node.Template], node.Name)
		}
	}
	nodes := []Activity{}
	available := s.ActivitiesLeft
	for _, action := range d.Actions {
		if action.Name != "" || action.Image != "" || action.Command != "" {
			return nil, fmt.Errorf("approved templates cannot be modified")
		}
		t, ok := templates[action.Template]
		if !ok {
			return nil, fmt.Errorf("choose an exact template name from catalog")
		}
		count := action.Repeat
		if count == 0 {
			count = 1
		}
		if count < 1 || count > available/max(1, t.ActivityCount) {
			return nil, fmt.Errorf("stay within the remaining activity budget")
		}
		available -= count * max(1, t.ActivityCount)
		if t.Atomic && len(byTemplate[t.Name])+count > 1 {
			return nil, fmt.Errorf("structured blocks may be added only once")
		}
		if len(byTemplate[t.Name])+count > max(1, s.MaxPerTemplate) {
			return nil, fmt.Errorf("template %s would exceed maxPerTemplate; choose another ready template or finish", t.Name)
		}
		if s.Profile.ID == "cautious" && len(nodes)+count > 1 {
			return nil, fmt.Errorf("this profile allows only one activity per step")
		}
		parents, err := resolveParents(t, action, byTemplate, used)
		if err != nil {
			return nil, err
		}
		for range count {
			name := t.Name
			for n := 2; used[name] || (name != t.Name && reserved[workflow.Identifier(name)]); n++ {
				name = fmt.Sprintf("%s-%d", t.Name, n)
			}
			used[name] = true
			reserved[workflow.Identifier(name)] = true
			byTemplate[t.Name] = append(byTemplate[t.Name], name)
			nodes = append(nodes, Activity{Name: name, Template: t.Name, Image: t.Image, DependsOn: parents, ActivityCount: t.ActivityCount})
		}
	}
	if d.Done && s.RequiredActivity != "" && len(byTemplate[s.RequiredActivity]) == 0 {
		return nil, fmt.Errorf("the required activity %s has not run yet; plan it or its prerequisites before finishing", s.RequiredActivity)
	}
	remaining, err := requiredPath(s.Catalog, s.RequiredActivity, byTemplate)
	if err != nil {
		return nil, err
	}
	if pathWeight(s.Catalog, remaining) > available || (s.Profile.ID == "cautious" && len(remaining) >= s.StepsLeft && s.StepsLeft > 0) || (s.StepsLeft == 1 && len(remaining) > 0) {
		return nil, fmt.Errorf("leave enough budget for the required path %v", remaining)
	}
	return nodes, nil
}

func pathWeight(catalog []Template, path []string) int {
	count := 0
	for _, t := range catalog {
		if slices.Contains(path, t.Name) {
			count += max(1, t.ActivityCount)
		}
	}
	return count
}

func resolveParents(t Template, action Action, byTemplate map[string][]string, used map[string]bool) ([]string, error) {
	parents := []string{}
	for _, dep := range t.DependsOn {
		if len(byTemplate[dep]) == 0 {
			return nil, fmt.Errorf("%s requires %s first", t.Name, dep)
		}
		parents = append(parents, byTemplate[dep]...)
	}
	for _, name := range action.DependsOn {
		if !used[name] {
			return nil, fmt.Errorf("additional dependencies must reference earlier activity names")
		}
		if !slices.Contains(parents, name) {
			parents = append(parents, name)
		}
	}

	return parents, nil
}
