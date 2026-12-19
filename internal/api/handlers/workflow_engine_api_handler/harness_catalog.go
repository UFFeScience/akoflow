package workflow_engine_api_handler

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/google/go-containerregistry/pkg/name"
)

type harnessCatalog struct {
	flow       *harnessFlow
	Version    string         `json:"version"`
	Activities []harnessEntry `json:"activities"`
	source     requests.WorkflowSpec
}

type harnessEntry struct {
	harness.Template
	Command string `json:"command"`
}

func demoHarness() requests.WorkflowSpec {
	spec := requests.WorkflowSpec{Namespace: "harness", Image: "alpine:3.20"}
	add := func(name, command string, seconds float64, parents ...string) {
		spec.Activities = append(spec.Activities, requests.WorkflowActivity{
			Name: name, Run: command, DependsOn: parents, CPULimit: "0.1", MemoryLimit: "32Mi",
			Simulation: &domain.ActivitySimulation{Model: "deterministic", DurationSeconds: seconds},
		})
	}
	add("prepare", "echo 100 > sample && echo AKOFLOW_METRIC count=100", 1)
	add("baseline", `test "$(cat sample)" = 100 && echo 72 > baseline && echo AKOFLOW_METRIC score=0.72`, 3, "prepare")
	add("candidate", `test "$(cat sample)" = 100 && echo 86 > candidate && echo AKOFLOW_METRIC score=0.86`, 4, "prepare")
	add("compare", `set -eu
best=$(sort -nr baseline candidate | head -n 1)
test -s baseline && test -s candidate || exit 1
echo "AKOFLOW_METRIC score=0.$best"`, 1, "baseline", "candidate")
	return spec
}

func decisionHarness() requests.WorkflowSpec {
	return requests.WorkflowSpec{
		Namespace: "harness", Image: "alpine:3.20",
		Activities: []requests.WorkflowActivity{
			{Name: "evaluate", Run: "echo 72 > score && echo AKOFLOW_METRIC score=0.72"},
			{Name: "accept", DependsOn: []string{"evaluate"}, Run: "cp score accepted && echo AKOFLOW_METRIC score=0.72"},
			{Name: "improve", DependsOn: []string{"evaluate"}, Run: "test $(cat score) = 72 && echo 86 > revised && echo AKOFLOW_METRIC score=0.86"},
		},
	}
}

func (h *Handler) harnessCatalog(ctx context.Context, id string) (harnessCatalog, error) {
	var c harnessCatalog
	switch id {
	case "builtin.demo":
		c.source = demoHarness()
		c.Version = "demo-v1"
	case "builtin.decision":
		c.source = decisionHarness()
		c.Version = "decision-v1"
	default:
		wf, err := h.workflows.Find(ctx, id)
		if err != nil {
			return c, err
		}
		if wf == nil || wf.Archived || wf.Version.Archived {
			return c, fmt.Errorf("select an active workflow")
		}
		c.Version = wf.Version.ID
		c.source = requests.PortableWorkflow(*wf).Spec
	}
	if err := c.prepareFlow(); err != nil {
		return c, err
	}
	for _, a := range c.source.Activities {
		entry := harnessEntry{
			Template: harness.Template{Name: a.Name, Image: firstNonEmpty(a.Image, a.Command.Image, c.source.Image), DependsOn: append([]string{}, a.DependsOn...), CPU: a.CPULimit, Memory: a.MemoryLimit},
			Command:  a.Run,
		}
		if a.Command.Executable != nil {
			src := a.Command.Executable.Source
			entry.Image = string(src.Type)
			if _, err := name.ParseReference(src.Reference); src.Type == domain.ExecutableSourceOCI && err == nil {
				entry.Image = src.Reference
			}
		}
		if strings.ContainsAny(entry.Image, "@?#") {
			if _, err := name.ParseReference(entry.Image); err != nil {
				entry.Image = "oci"
			}
		}
		if a.Command.Entrypoint != "" {
			entry.Command = strings.Join(append([]string{a.Command.Entrypoint}, a.Command.Arguments...), " ")
		}
		if c.flow != nil && c.flow.name == a.Name {
			entry.ActivityCount = c.flow.count
			entry.Atomic = true
			entry.Command = c.flow.review
		}
		if a.Simulation != nil {
			entry.Duration = a.Simulation.DurationSeconds
		}
		for _, edge := range c.source.DataDependencies {
			if edge.ConsumerActivity == a.Name && !slices.Contains(entry.DependsOn, edge.ProducerActivity) {
				entry.DependsOn = append(entry.DependsOn, edge.ProducerActivity)
			}
		}
		c.Activities = append(c.Activities, entry)
	}
	return c, nil
}

func (h *Handler) GetHarnessCatalog(w http.ResponseWriter, r *http.Request) {
	catalog, err := h.harnessCatalog(r.Context(), r.PathValue("workflowId"))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, catalog)
}

func (c harnessCatalog) selectTemplates(r harness.Request) ([]harness.Template, error) {
	if (r.Mode == "execute" || r.CatalogVersion != "") && r.CatalogVersion != c.Version {
		return nil, fmt.Errorf("review the current catalog version before starting")
	}
	var templates []harness.Template
	for _, entry := range c.Activities {
		if !slices.Contains(r.Activities, entry.Name) {
			continue
		}
		if r.Mode == "execute" && (entry.Command == "" || entry.Image == "") {
			return nil, fmt.Errorf("%s needs a real command and image", entry.Name)
		}
		templates = append(templates, entry.Template)
	}
	return r.Select(templates)
}

func (h *Handler) resolveHarnessSource(ctx context.Context, request harness.Request) (harnessCatalog, []harness.Template, error) {
	if len(request.Containers) > 0 {
		return harnessCatalog{source: requests.WorkflowSpec{Namespace: "harness"}}, nil, nil
	}
	catalog, err := h.harnessCatalog(ctx, request.WorkflowID)
	if err != nil {
		return catalog, nil, err
	}
	selected, err := catalog.selectTemplates(request)
	return catalog, selected, err
}

// Reuse the same native workflow builder for approved templates and
// generated activities. Never inherit triggers or resources from the agent.
func (c harnessCatalog) workflow(run *harness.Run) requests.Workflow {
	spec := c.source
	spec.Triggers = nil
	spec.Activities = nil
	spec.DataDependencies = nil
	templates := map[string]requests.WorkflowActivity{}
	for _, a := range c.source.Activities {
		templates[a.Name] = a
	}
	origins := map[string]string{}
	occurrences := map[string]int{}
	for _, step := range run.Steps {
		for _, node := range step.Activities {
			a := templates[node.Template]
			if len(run.Request.Containers) > 0 {
				a = requests.WorkflowActivity{
					Image: node.Image, Run: node.Command,
					CPULimit: "1", MemoryLimit: "256Mi",
				}
				if run.Request.Mode == "simulate" {
					a.Simulation = &domain.ActivitySimulation{Model: "deterministic", DurationSeconds: 1}
				}
			}
			a.Name = node.Name
			occurrences[node.Template]++
			a.Metadata = maps.Clone(a.Metadata)
			if a.Metadata == nil {
				a.Metadata = map[string]any{}
			}
			a.Metadata["harnessTemplate"] = node.Template
			a.Metadata["harnessStep"] = step.Index
			a.Metadata["harnessOccurrence"] = occurrences[node.Template]
			if run.Request.MaxPerTemplate > 1 {
				a.Command.Environment = maps.Clone(a.Command.Environment)
				if a.Command.Environment == nil {
					a.Command.Environment = map[string]string{}
				}
				a.Command.Environment["AKOFLOW_HARNESS_OCCURRENCE"] = strconv.Itoa(occurrences[node.Template])
			}
			a.DependsOn = node.DependsOn
			origins[node.Name] = node.Template
			spec.Activities = append(spec.Activities, a)
			for _, edge := range c.source.DataDependencies {
				if edge.ConsumerActivity != node.Template {
					continue
				}
				for _, dep := range node.DependsOn {
					if origins[dep] != edge.ProducerActivity {
						continue
					}
					copy := edge
					copy.ProducerActivity, copy.ConsumerActivity = dep, node.Name
					spec.DataDependencies = append(spec.DataDependencies, copy)
				}
			}
		}
	}
	return c.restoreFlow(requests.Workflow{Name: "Harness " + run.ID[:12], Spec: spec})
}
