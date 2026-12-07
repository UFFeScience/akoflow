package hubpublish

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/UFFeScience/akoflow/internal/domain"
)

func TestImportPinsDefaultTimingReferenceForPlanning(t *testing.T) {
	const publicationID = "35746b14-7dc2-454c-a74f-902d58b50c94"
	const uri = "akoflow::o/research/study:latest"
	const sourceYAML = "name: study\nspec:\n  activities:\n  - name: task\n"
	const referencePath = "/o/research/study/results/2/executions/capture/runs/observed/workflow"
	versionPath := "/api/v1/publications/" + publicationID + "/versions/2"
	for _, scenario := range []string{"eligible reference", "empty history", "unavailable history", "edited definition"} {
		t.Run(scenario, func(t *testing.T) {
			workflow := domain.WorkflowDefinition{Name: "imported", Version: domain.WorkflowVersion{
				ID: "imported-version",
				Activities: []domain.Activity{{
					ID: "local-task", ExternalID: "task", Name: "task",
					Capabilities: []domain.ActivityCapability{domain.ActivityCapabilityReal},
					Command: domain.ActivityCommand{
						Entrypoint: "true",
						Executable: &domain.ExecutableReference{Source: domain.ExecutableSource{
							Type: domain.ExecutableSourceBuild,
						}},
					},
				}},
			}}
			counts := &referenceRequestCounts{}
			manager := testManager(t, referenceHubHandler(t, scenario, publicationID, sourceYAML, versionPath, referencePath, counts))
			editedYAML := ""
			if scenario == "edited definition" {
				editedYAML = "name: edited\n"
			}
			manager.options.Source = referenceImportSource(t, sourceYAML, editedYAML, workflow)
			ctx := context.Background()
			if _, err := manager.importWorkflow(ctx, uri, "imported", digest([]byte(sourceYAML)), editedYAML, nil); err != nil {
				t.Fatal(err)
			}
			source := manager.state.WorkflowSources[workflow.Version.ID]
			if source.Version != 2 || source.PublicationID != publicationID || source.URI != "akoflow::o/research/study:v2" {
				t.Fatalf("latest did not pin version 2: %+v", source)
			}
			profiles := referencePlanningProfiles(ctx, manager, workflow)
			if scenario == "eligible reference" {
				if counts.lookups != 1 || source.Reference == nil || source.Reference.RunID != "observed" || source.ReferencePath != referencePath ||
					len(profiles) != 1 || profiles[0].RuntimeSeconds != 12 || profiles[0].Metadata["executionReference"] == nil {
					t.Fatalf("imported timing not applied: %+v, profiles: %+v", source, profiles)
				}
			} else if source.Reference != nil || len(profiles) != 0 {
				t.Fatalf("unexpected reference or timings: %+v, profiles: %+v", source, profiles)
			}
			if scenario == "edited definition" && (counts.lookups != 0 || counts.estimates != 0) {
				t.Fatal("an edited workflow must not reuse the original timing")
			}
		})
	}
}

func referenceImportSource(t *testing.T, sourceYAML, editedYAML string, workflow domain.WorkflowDefinition) http.Handler {
	t.Helper()
	expectedYAML := sourceYAML
	if editedYAML != "" {
		expectedYAML = editedYAML
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || string(data) != expectedYAML {
			t.Errorf("unexpected import source: %s (%v)", data, err)
		}
		if err := json.NewEncoder(w).Encode(workflow); err != nil {
			t.Error(err)
		}
	})
}

func referencePlanningProfiles(ctx context.Context, manager *Manager, workflow domain.WorkflowDefinition) []domain.ActivityResourceProfile {
	resources := []domain.Resource{{ID: "node", Architecture: "amd64"}}
	environments := []domain.EnvironmentDefinition{{
		Runtimes:        []domain.EnvironmentRuntime{{ID: "local", Driver: domain.RuntimeDriverLocal, Mode: domain.RuntimeModeExecution}},
		RuntimeBindings: []domain.ResourceRuntimeBinding{{ResourceID: "node", RuntimeID: "local", Enabled: true}},
	}}
	return manager.HistoricalProfiles(ctx, workflow, resources, environments)
}

type referenceRequestCounts struct {
	lookups   int
	estimates int
}

func referenceHubHandler(t *testing.T, scenario, publicationID, sourceYAML, versionPath, referencePath string, counts *referenceRequestCounts) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/workflow-definitions/resolve":
			if r.URL.Query().Get("reference") != "/o/research/study:latest" && r.URL.Query().Get("reference") != "/o/research/study:v2" {
				t.Error(r.URL.RawQuery)
			}
			w.Header().Set("X-Akoflow-Workflow-Version", "2")
			w.Header().Set("X-Akoflow-Publication-ID", publicationID)
			fmt.Fprint(w, sourceYAML)
		case versionPath + "/observed-activity-averages":
			fmt.Fprint(w, `{"activities":{}}`)
		case versionPath + "/execution-references":
			counts.lookups++
			switch scenario {
			case "eligible reference":
				fmt.Fprintf(w, `[
					{"experimentId":"incomplete","runId":"empty"},
					{
						"experimentId":"capture","runId":"observed","author":"researcher","machineLabel":"Lab CPU",
						"path":%q,"activities":[{"name":"task","seconds":12}],
						"resources":[{"architecture":"amd64","runtime":"Docker"}]
					}
				]`, referencePath)
			case "unavailable history":
				http.Error(w, "temporarily unavailable", 503)
			default:
				fmt.Fprint(w, "[]")
			}
		case versionPath + "/activity-estimates":
			counts.estimates++
			var input struct {
				Reference  *ExecutionReference               `json:"reference"`
				Activities map[string]ActivityHistoryProfile `json:"activities"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if input.Activities["task"].Runtime != "Docker" {
				t.Fatalf("build timing must use the Docker profile: %+v", input.Activities)
			}
			if scenario == "eligible reference" {
				if input.Reference == nil || *input.Reference != (ExecutionReference{ExperimentID: "capture", RunID: "observed"}) {
					t.Errorf("planning request lost the reference: %+v", input.Reference)
				}
				fmt.Fprint(w, `{"task":{"selectedReference":true,"medianSeconds":12,"minSeconds":12,"maxSeconds":12,"sampleCount":1}}`)
				return
			}
			if input.Reference != nil {
				t.Error("fallback must request aggregate estimates")
			}
			fmt.Fprint(w, "{}")
		default:
			t.Errorf("unexpected Hub request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}
}
