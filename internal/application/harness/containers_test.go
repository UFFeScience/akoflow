package harness

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func imageRequest() Request {
	return Request{Containers: []string{"alpine:3.20", "registry.example.org:5000/team/tool:v3"},
		Goal: "Compute a sum", ProfileID: "balanced", Provider: "ollama", Model: "local", Mode: "compose",
		MaxSteps: 8, MaxActivities: 10, MaxPerTemplate: 2, TimeoutMinutes: 1}
}

func TestImagePermissionsAreIndependentOfWorkflowTemplates(t *testing.T) {
	r := imageRequest()
	_, err := r.Validate()
	require.NoError(t, err)
	for _, change := range []func(*Request){
		func(r *Request) { r.Mode = "execute"; r.EnvironmentID = "real" },
		func(r *Request) { r.WorkflowID = "source" },
		func(r *Request) { r.Activities = []string{"prepare"} },
		func(r *Request) { r.CatalogVersion = "v1" },
		func(r *Request) { r.RequiredActivity = "train" },
		func(r *Request) { r.Containers = make([]string, 101) },
		func(r *Request) { r.Containers = []string{"alpine", "docker.io/library/alpine:latest"} },
	} {
		v := r
		change(&v)
		_, err = v.Validate()
		require.Error(t, err, "%+v", v)
	}
	for _, bad := range []string{"", " ", "-v", "alpine && ls", "https://example.org/image", "bad:tag@@registry", "username:pass@docker.io/project/tool:v1", strings.Repeat("a", 513)} {
		r.Containers = []string{bad}
		_, err = r.Validate()
		require.Error(t, err, bad)
	}
}

func TestGeneratedGraphActivitiesAndNativeRepeats(t *testing.T) {
	s := State{Containers: imageRequest().Containers, ActivitiesLeft: 4, MaxPerTemplate: 2}
	first := Action{Name: "make_data", Image: s.Containers[0], Command: "echo 3 > n"}
	next := Action{Name: "test", Image: s.Containers[1], Command: "cat n", DependsOn: []string{"make_data"}, Repeat: 2}
	nodes, err := s.Expand(Decision{Reason: "test", Actions: []Action{first, next}})
	require.NoError(t, err)
	require.Len(t, nodes, 3)
	require.Equal(t, "make-data", nodes[0].Name)
	require.Equal(t, "test-2", nodes[2].Name)
	require.Equal(t, "test", nodes[2].Template)
	require.Equal(t, []string{"make-data"}, nodes[2].DependsOn)
	s.History = []History{{Activities: nodes}}
	s.ActivitiesLeft = 1
	_, err = s.Expand(Decision{Reason: "join", Actions: []Action{{Name: "join", Image: first.Image, Command: "echo ok", DependsOn: []string{"test", "test-2"}}}, Done: true})
	require.NoError(t, err)
	_, err = s.Expand(Decision{Reason: "again", Actions: []Action{first}})
	require.Error(t, err)
	s.History = nil
	s.ActivitiesLeft = 8
	for _, change := range []func(*Action){
		func(a *Action) { a.Image = "alpine:latest" },
		func(a *Action) { a.Image = "alpine:3.20 " },
		func(a *Action) { a.Name = "../file" },
		func(a *Action) { a.Template = "other" },
		func(a *Action) { a.Repeat = 3 },
		func(a *Action) { a.Repeat = -1 },
		func(a *Action) { a.DependsOn = []string{"unknown"} },
		func(a *Action) { a.DependsOn = []string{"make-data", "make_data"} },
		func(a *Action) { a.Name = "make-data" },
		func(a *Action) { a.Command = "" },
		func(a *Action) { a.Command = "# only a comment" },
		func(a *Action) { a.Command = "if true; then echo 'unfinished'" },
		func(a *Action) { a.Command = "echo \u202eecho" },
		func(a *Action) { a.Command = "echo \000" },
		func(a *Action) { a.Command = strings.Repeat("á", 2049) },
	} {
		a := next
		change(&a)
		_, err = s.Expand(Decision{Reason: "test", Actions: []Action{first, a}})
		require.Error(t, err, "%+v", a)
	}
	s.Profile.ID = "cautious"
	_, err = s.Expand(Decision{Reason: "test", Actions: []Action{first, next}})
	require.Error(t, err)
	s.Containers = nil
	s.Catalog = exampleCatalog()
	first.Template = "load"
	_, err = s.Expand(Decision{Reason: "override", Actions: []Action{first}})
	require.Error(t, err)
}

func TestGeneratedRootAcceptsEmptyModelPlaceholderOnlyBeforeAnyActivity(t *testing.T) {
	s := State{Containers: imageRequest().Containers, ActivitiesLeft: 4, MaxPerTemplate: 2}
	root := Action{Name: "read_data", Image: s.Containers[0], Command: "test -s data.csv", DependsOn: []string{""}}
	next := Action{Name: "report", Image: s.Containers[1], Command: "wc -l data.csv", DependsOn: []string{"read_data"}}
	nodes, err := s.Expand(Decision{Reason: "read then count", Actions: []Action{root, next}})
	require.NoError(t, err)
	require.Equal(t, []string{}, nodes[0].DependsOn)
	require.Equal(t, []string{"read-data"}, nodes[1].DependsOn)
	require.Equal(t, []string{""}, root.DependsOn)
	for _, deps := range [][]string{{""}, {"", "read-data"}, {"read-data", ""}, {"report"}, {"read_data", "read-data"}, {"missing"}} {
		child := next
		child.DependsOn = deps
		_, err = s.Expand(Decision{Reason: "invalid", Actions: []Action{root, child}})
		require.ErrorContains(t, err, "dependsOn")
	}
	for _, deps := range [][]string{{"read_data"}, {"report"}, {"missing"}, {"", ""}, {" "}} {
		first := root
		first.DependsOn = deps
		_, err = s.Expand(Decision{Reason: "invalid", Actions: []Action{first, next}})
		require.ErrorContains(t, err, "dependsOn")
	}
	s.History = []History{{Activities: nodes[:1]}}
	next.DependsOn = []string{""}
	_, err = s.Expand(Decision{Reason: "invalid", Actions: []Action{next}})
	require.ErrorContains(t, err, "dependsOn")
}

func TestReviewedCommandReplacesOnlyItsPendingActivity(t *testing.T) {
	j := newReviewJournal()
	c := New(t.Context(), j)
	defer c.Close()
	r := imageRequest()
	r.ReviewSteps = true
	task := sampleTask(&scripted{output: func(s State) (Decision, error) {
		return Decision{Reason: "write", Actions: []Action{{Name: "write", Image: s.Containers[0], Command: "echo incorrect"}}, Done: true}, nil
	}})
	task.Catalog = nil
	start, err := c.Start(t.Context(), r, task)
	require.NoError(t, err)
	pending := j.next(t)
	require.True(t, pending.Proposal.Editable)
	edit := CommandEdit{Name: "write", Command: "echo correct"}
	for _, edits := range [][]CommandEdit{
		{{Name: "not-in-proposal", Command: "echo ok"}}, {{Name: "write", Command: " "}}, {edit, edit},
		{{Name: "write", Command: "# no script"}},
		{{Name: "write", Command: "echo \"unfinished"}},
	} {
		require.ErrorIs(t, c.Approve(t.Context(), start.ID, 1, edits...), ErrInvalidEdits)
	}
	require.NoError(t, c.Approve(t.Context(), start.ID, 1, edit))
	final := await(t, j.journal)
	require.Equal(t, "completed", final.Status, final.Error)
	require.False(t, final.Steps[0].Editable)
	node := final.Steps[0].Activities[0]
	require.Equal(t, "echo correct", node.Command)
	require.Equal(t, "echo incorrect", node.ProposedCommand)
	require.Equal(t, "echo incorrect", pending.Proposal.Activities[0].Command)
	require.ErrorIs(t, c.Approve(t.Context(), start.ID, 1, edit), ErrNoProposal)
	_, err = applyEdits([]Activity{{Name: "x"}, {Name: "y"}}, []CommandEdit{{Name: "x", Command: "a"}, {Name: "x", Command: "b"}})
	require.ErrorIs(t, err, ErrInvalidEdits)
}

func TestRepeatedComposeBatchRequiresAnExplicitPlanAssessment(t *testing.T) {
	for _, complete := range []bool{false, true} {
		t.Run(map[bool]string{true: "confirmed", false: "missing"}[complete], func(t *testing.T) {
			state := State{IsolatedActivities: true, Mode: "compose", Containers: []string{"alpine"}, StepsLeft: 4, ActivitiesLeft: 4,
				History: []History{{Activities: []Activity{{Name: "write", Image: "alpine", Template: "write"}}}},
			}
			a := &scripted{}
			a.output = func(s State) (Decision, error) {
				if s.CheckOnly {
					return Decision{Reason: "Inspected the planned outputs", Done: complete}, nil
				}
				name := "write"
				if a.calls > 2 {
					name = "verify"
				}
				return Decision{Reason: "Continue", Actions: []Action{{Name: name, Image: "alpine", Command: "true"}}, Done: true}, nil
			}
			step, done, err := state.choose(a, &Run{}, nil)
			require.NoError(t, err)
			require.True(t, done)
			if complete {
				require.Empty(t, step.Activities)
				require.Equal(t, 2, a.calls)
			} else {
				require.Len(t, step.Activities, 1)
				require.Equal(t, "verify", step.Activities[0].Name)
			}
		})
	}
}
