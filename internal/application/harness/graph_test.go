package harness

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func exampleRequest() Request {
	return Request{Provider: "builtin", WorkflowID: "demo", ProfileID: "balanced", Goal: "compare scores", Mode: "compose", Activities: []string{"load", "train", "compare"}, MaxSteps: 4, MaxActivities: 6, TimeoutMinutes: 1}
}

func exampleCatalog() []Template {
	return []Template{{Name: "load"}, {Name: "train", DependsOn: []string{"load"}}, {Name: "compare", DependsOn: []string{"train"}}}
}

func TestRemainingCostRespectsDecimalBudgetBoundaries(t *testing.T) {
	request := exampleRequest()
	require.Nil(t, request.RemainingCost(nil))
	limit := 0.3
	request.MaxEstimatedCost = &limit
	steps := []Step{{EstimatedCost: 0.1}, {EstimatedCost: 0.1}, {EstimatedCost: 0.1}}
	require.Equal(t, 0.1, *request.RemainingCost(steps[:2]))
	require.Zero(t, *request.RemainingCost(steps))
	steps[2].EstimatedCost = 0.100000000000001
	require.Negative(t, *request.RemainingCost(steps))
	require.Equal(t, 0.3, limit)
}

func TestRequest(t *testing.T) {
	r := exampleRequest()
	p, err := r.Validate()
	require.NoError(t, err)
	require.Equal(t, "balanced", p.ID)
	for _, change := range []func(*Request){
		func(r *Request) { r.ProfileID = "unknown" },
		func(r *Request) { r.Goal = " " },
		func(r *Request) { r.Context = strings.Repeat("ê", 2049) },
		func(r *Request) { r.Mode = "unsupported" },
		func(r *Request) { r.Mode = "execute" },
		func(r *Request) { r.Provider = "unknown" },
		func(r *Request) { r.Provider = "opencode" },
		func(r *Request) { r.WorkflowID = "" },
		func(r *Request) { r.MaxActivities = 101 },
		func(r *Request) { r.MaxSteps = 33 },
		func(r *Request) { r.TimeoutMinutes = 0 },
		func(r *Request) { r.MaxPerTemplate = -1 },
		func(r *Request) { r.Activities = nil },
		func(r *Request) { r.RequiredActivity = "missing" },
	} {
		invalid := r
		change(&invalid)
		_, err = invalid.Validate()
		require.Error(t, err)
	}
}

func TestCatalogBoundaries(t *testing.T) {
	r := exampleRequest()
	r.RequiredActivity = "compare"
	catalog := exampleCatalog()
	selected, err := r.Select(catalog)
	require.NoError(t, err)
	require.Equal(t, catalog, selected)
	r.MaxActivities = 2
	_, err = r.Select(catalog)
	require.ErrorContains(t, err, "budget")
	r.MaxActivities = 4
	r.ProfileID = "cautious"
	r.MaxSteps = 1
	_, err = r.Select(catalog)
	require.ErrorContains(t, err, "budget")
	r.Activities = []string{"train", "compare"}
	_, err = r.Select(catalog)
	require.ErrorContains(t, err, "requires load")
	r.Activities = []string{"load", "train", "compare", "missing"}
	_, err = r.Select(catalog)
	require.ErrorContains(t, err, "unique")
}

func TestExpansionRepetitionsAndJoin(t *testing.T) {
	s := State{Catalog: append(exampleCatalog(), Template{Name: "train-2"}), ActivitiesLeft: 6, MaxPerTemplate: 2, RequiredActivity: "compare"}
	nodes, err := s.Expand(Decision{Reason: "start", Actions: []Action{{Template: "load"}, {Template: "train", Repeat: 2}}})
	require.NoError(t, err)
	require.Len(t, nodes, 3)
	require.Equal(t, "train-3", nodes[2].Name)
	require.Equal(t, []string{"load"}, nodes[1].DependsOn)
	s.History = []History{{Activities: nodes}}
	d := Decision{Reason: "compare", Done: true, Actions: []Action{{Template: "compare", DependsOn: []string{"load", "train"}}}}
	joined, err := s.Expand(d)
	require.NoError(t, err)
	require.Equal(t, []string{"train", "train-3", "load"}, joined[0].DependsOn)
	_, err = s.Expand(Decision{Reason: "repeat", Actions: []Action{{Template: "train"}}})
	require.ErrorContains(t, err, "maxPerTemplate")
}

func TestNoInvalidProposalCanGrowDAG(t *testing.T) {
	s := State{Catalog: exampleCatalog(), ActivitiesLeft: 2, RequiredActivity: "compare"}
	for _, proposal := range []Decision{
		{}, {Done: true, Reason: "premature"},
		{Reason: "unknown", Actions: []Action{{Template: "shell"}}},
		{Reason: "too many", Actions: []Action{{Template: "load", Repeat: 3}}},
		{Reason: "negative", Actions: []Action{{Template: "load", Repeat: -1}}},
		{Reason: "future", Actions: []Action{{Template: "load", DependsOn: []string{"train"}}}},
		{Reason: "missing", Actions: []Action{{Template: "compare"}}},
		{Reason: "premature", Done: true, Actions: []Action{{Template: "load"}}},
		{Reason: strings.Repeat("x", 1501)},
	} {
		nodes, err := s.Expand(proposal)
		require.Error(t, err)
		require.Empty(t, nodes)
	}
	s.Profile.ID = "cautious"
	_, err := s.Expand(Decision{Reason: "too fast", Actions: []Action{{Template: "load"}, {Template: "train"}}})
	require.ErrorContains(t, err, "one activity")
}

func TestRequiredPathReservesAtomicWorkBeforeAcceptingOptionalTrials(t *testing.T) {
	catalog := append(exampleCatalog(), Template{Name: "optional"})
	catalog[1].Atomic = true
	catalog[1].ActivityCount = 3
	s := State{Catalog: catalog, RequiredActivity: "compare", ActivitiesLeft: 5, StepsLeft: 2, MaxPerTemplate: 3}
	_, err := s.Expand(Decision{Reason: "optional", Actions: []Action{{Template: "optional"}}})
	require.ErrorContains(t, err, "enough budget")
	first, err := s.Expand(Decision{Reason: "needed", Actions: []Action{{Template: "load"}}})
	require.NoError(t, err)
	s.History, s.ActivitiesLeft, s.StepsLeft = []History{{Activities: first}}, 4, 1
	_, err = s.Expand(Decision{Reason: "insufficient", Actions: []Action{{Template: "train"}}})
	require.ErrorContains(t, err, "required path")
	nodes, err := s.Expand(Decision{Reason: "finish", Actions: []Action{{Template: "train"}, {Template: "compare"}}, Done: true})
	require.NoError(t, err)
	require.Equal(t, 3, nodes[0].ActivityCount)
	s.ActivitiesLeft = 10
	_, err = s.Expand(Decision{Reason: "repeat", Actions: []Action{{Template: "train", Repeat: 2}}})
	require.ErrorContains(t, err, "only once")
	catalog[0].DependsOn = []string{"compare"}
	_, err = requiredPath(catalog, "compare", nil)
	require.ErrorContains(t, err, "invalid dependency")
}

func TestRepeatedNameAvoidsCanonicalIdentifierCollisions(t *testing.T) {
	s := State{Catalog: []Template{{Name: "train"}, {Name: "Train 2"}, {Name: "TRAIN-3"}}, ActivitiesLeft: 4, MaxPerTemplate: 2}
	nodes, err := s.Expand(Decision{Reason: "repeat", Actions: []Action{{Template: "train", Repeat: 2}, {Template: "Train 2"}, {Template: "TRAIN-3"}}})
	require.NoError(t, err)
	require.Equal(t, "train-4", nodes[1].Name)
}
