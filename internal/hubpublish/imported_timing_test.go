package hubpublish

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/planning/algorithms"
)

type offlinePlanSink struct {
	plan domain.SchedulePlan
}

func (s *offlinePlanSink) Emit(_ context.Context, plan domain.SchedulePlan) error {
	s.plan = plan
	return nil
}

func TestFirstPlanUsesImportedTimingAfterRestartWithHubOffline(t *testing.T) {
	t.Run("single execution", func(t *testing.T) { testFirstPlanWithImportedTiming(t, false) })
	t.Run("observed average", func(t *testing.T) { testFirstPlanWithImportedTiming(t, true) })
}

func testFirstPlanWithImportedTiming(t *testing.T, useAverage bool) {
	const publication = "35746b14-7dc2-454c-a74f-902d58b50c94"
	const yaml = "name: study\nspec:\n  activities:\n  - name: task\n"
	const uri = "akoflow::o/research/study:latest"
	counts := &referenceRequestCounts{}
	versionPath := "/api/v1/publications/" + publication + "/versions/2"
	handler := referenceHubHandler(t, "eligible reference", publication, yaml, versionPath, "/o/research/study", counts)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if useAverage && r.URL.Path == versionPath+"/observed-activity-averages" {
			fmt.Fprint(w, `{"activities":{"task":{"seconds":7.25,"runs":3}}}`)
			return
		}
		handler(w, r)
	}))
	defer hub.Close()
	workflow := domain.WorkflowDefinition{Name: "imported", Version: domain.WorkflowVersion{
		ID: "imported-version",
		Activities: []domain.Activity{{
			ID: "local-task", ExternalID: "task", Name: "task",
			Capabilities: []domain.ActivityCapability{domain.ActivityCapabilityReal},
			Command:      domain.ActivityCommand{Image: "alpine"},
		}},
	}}
	options := Options{Directory: t.TempDir(), HubURL: hub.URL, Source: referenceImportSource(t, yaml, "", workflow)}
	manager, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := manager.SaveSettings(ctx, true, hub.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ImportWorkflow(ctx, uri, "imported"); err != nil {
		t.Fatal(err)
	}
	hub.Close()
	manager, err = New(options)
	if err != nil {
		t.Fatal(err)
	}
	statusRequest := httptest.NewRequest(http.MethodGet, "/akoflow-api/hub/status/?localOnly=true&workflowVersionId="+workflow.Version.ID, nil)
	statusResponse := httptest.NewRecorder()
	manager.Handler().ServeHTTP(statusResponse, statusRequest)
	var status Status
	if err := json.Unmarshal(statusResponse.Body.Bytes(), &status); err != nil || status.WorkflowSource == nil ||
		status.WorkflowSource.Timing == nil || status.WorkflowSource.Timing.Seconds["local-task"] != 12 ||
		status.WorkflowSource.Timing.Author != "researcher" || status.WorkflowSource.Timing.MachineLabel != "Lab CPU" {
		t.Fatalf("local status did not expose the saved estimate: status %d, %v", statusResponse.Code, err)
	}
	expectedSeconds := 12.0
	metadataKey := "executionReference"
	if useAverage {
		expectedSeconds = 7.25
		metadataKey = "estimateSource"
		if average := status.WorkflowSource.Timing.Observed["local-task"]; average != (observedAverage{Seconds: expectedSeconds, Runs: 3}) {
			t.Fatalf("observed average missing from local status: %+v", average)
		}
	}
	profiles := referencePlanningProfiles(ctx, manager, workflow)
	if len(profiles) != 1 || profiles[0].RuntimeSeconds != expectedSeconds || profiles[0].Metadata[metadataKey] == nil {
		t.Fatalf("persisted timing missing: %+v", profiles)
	}
	otherVersion := workflow
	otherVersion.Version.ID = "other-version"
	if profiles := referencePlanningProfiles(ctx, manager, otherVersion); len(profiles) != 0 {
		t.Fatalf("timing leaked into a different version: %+v", profiles)
	}
	source := manager.state.WorkflowSources[workflow.Version.ID]
	if _, ok := source.Timing.estimate("local-task", ActivityHistoryProfile{Architecture: "arm64", Runtime: "Docker"}); ok && !useAverage {
		t.Fatal("amd64 measurements must not be used for an arm64 resource")
	}
	request := domain.PlanningRequest{
		Workflow: workflow.Version, ActivityProfiles: profiles,
		ExecutionScope: domain.ExecutionScope{ID: "scope", EnvironmentVersionIDs: []string{"env"}},
		Resources:      []domain.Resource{{ID: "node", EnvironmentVersionID: "env", CPUCores: 1, CPUCapacity: 1, Schedulable: true}},
	}
	sink := &offlinePlanSink{}
	if err := (algorithms.HEFT{}).Schedule(ctx, request, nil, nil, sink); err != nil {
		t.Fatal(err)
	}
	if len(sink.plan.Assignments) != 1 || sink.plan.Assignments[0].PredictedRuntimeSeconds != expectedSeconds {
		t.Fatalf("first offline plan did not use imported timing: %+v", sink.plan.Assignments)
	}
}

func TestActivityEstimatesSplitRequestsIntoBatches(t *testing.T) {
	var sizes []int
	manager := testManager(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Activities map[string]ActivityHistoryProfile
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		sizes = append(sizes, len(body.Activities))
		response := make(map[string]ActivityHistoryEstimate)
		for id := range body.Activities {
			response[id] = ActivityHistoryEstimate{MinSeconds: 2, MedianSeconds: 2, MaxSeconds: 2, SampleCount: 3}
		}
		_ = json.NewEncoder(w).Encode(response)
	})
	request := make(map[string]ActivityHistoryProfile)
	for index := range 513 {
		request[fmt.Sprint(index)] = ActivityHistoryProfile{Architecture: "amd64", Runtime: "Docker"}
	}
	result, err := manager.ActivityEstimates(context.Background(), historySourceURI("35746b14-7dc2-454c-a74f-902d58b50c94", 2), request)
	if err != nil || len(result) != 513 || fmt.Sprint(sizes) != "[256 256 1]" {
		t.Fatalf("got %d estimates in batches %v: %v", len(result), sizes, err)
	}
}
