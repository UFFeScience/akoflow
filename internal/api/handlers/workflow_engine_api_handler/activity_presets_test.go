package workflow_engine_api_handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/requests"
)

func TestActivityPresetsRoundTripAsActivitiesAndSteps(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Handler{}).ListActivityPresets(rec, httptest.NewRequest(http.MethodGet, "/akoflow-api/activity-presets/", nil))
	var items []struct {
		Title    string                    `json:"title"`
		Activity requests.WorkflowActivity `json:"activity"`
	}
	decoder := json.NewDecoder(rec.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&items); err != nil {
		t.Fatal(err)
	}
	titles := []string{"Ubuntu", "Debian", "Python", "Java", "R", "PyTorch", "MLflow", "scikit-learn", "NumPy"}
	if len(items) != len(titles) {
		t.Fatalf("got %d presets", len(items))
	}
	for i, item := range items {
		a := item.Activity
		if item.Title != titles[i] || a.Image == "" || a.Run == "" || a.CPULimit == "" || a.MemoryLimit == "" || len(a.DependsOn) != 0 {
			t.Fatalf("incomplete preset: %+v", item)
		}
		for _, asStep := range []bool{false, true} {
			request := requests.Workflow{Name: "sample", Spec: requests.WorkflowSpec{Namespace: "science", Activities: []requests.WorkflowActivity{a}}}
			if asStep {
				request.Spec.Image = "bash:5.2"
				request.Spec.Flow = &requests.Flow{Name: "block", Steps: []requests.Step{{Activity: a.Name}}}
			}
			def, err := request.Domain()
			if err != nil {
				t.Fatalf("%s step=%t: %v", item.Title, asStep, err)
			}
			roundTrip, err := requests.FromDomain(def).Domain()
			if err != nil {
				t.Fatal(err)
			}
			got := roundTrip.Version.Activities[0]
			if preset := a.Metadata["activityPreset"]; preset != nil && (preset != a.Name || got.Metadata["activityPreset"] != preset) {
				t.Fatalf("%s lost its tool identity for shared images", item.Title)
			}
			if got.Command.Executable.Source.Reference != a.Image || got.Resources.CPU == 0 || got.Resources.MemoryBytes == 0 {
				t.Fatalf("%s lost image or limits: %+v", item.Title, got)
			}
			if asStep && got.Metadata["flowScript"] != a.Run || !asStep && got.Command.Arguments[1] != a.Run {
				t.Fatalf("%s lost its authored command", item.Title)
			}
		}
	}
}
