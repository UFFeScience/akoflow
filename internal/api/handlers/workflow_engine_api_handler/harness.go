package workflow_engine_api_handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/provider/harnessdocker"
)

func (h *Handler) CloseHarnesses() {
	if h.harnesses != nil {
		h.harnesses.Close()
	}
}

func (h *Handler) harnessReady(w http.ResponseWriter, r *http.Request) bool {
	if h.harnesses == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("harnesses unavailable"))
		return false
	}
	if h.readOnly && r.Method != http.MethodGet {
		writeError(w, http.StatusForbidden, errors.New("archived instance"))
		return false
	}
	return true
}

func (h *Handler) ListHarnesses(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	runs, err := h.harnesses.List(r.Context(), r.URL.Query().Get("workflowId"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	presets, err := h.harnesses.ListPresets(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profiles": harness.Profiles(), "presets": presets, "runs": runs,
		"supportsGoalLoop": true, "supportsIsolatedActivities": true,
		"supportsReviewSteps": true, "supportsContainers": true, "supportsCommandEdits": true, "supportsStepRevision": true,
	})
}

func (h *Handler) GetHarness(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	h.writeHarness(w, r, http.StatusOK)
}

func (h *Handler) writeHarness(w http.ResponseWriter, r *http.Request, status int) {
	run, err := h.harnesses.Load(r.Context(), r.PathValue("runId"))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, errors.New("harness not found"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, status, run)
}

func (h *Handler) CancelHarness(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	if err := h.harnesses.Cancel(r.PathValue("runId")); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	h.GetHarness(w, r)
}

func (h *Handler) ApproveHarnessStep(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	if normalizedContentType(r.Header.Get("Content-Type")) != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, errors.New("submit the proposal index as application/json"))
		return
	}
	var approval harness.Approval
	// Allow up to 100 command edits including JSON escapes.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 3<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&approval) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, errors.New("submit only the proposal index, revision and optional command edits"))
		return
	}
	if approval.Index < 1 || approval.Index > 32 {
		writeError(w, http.StatusUnprocessableEntity, errors.New("provide the pending proposal index from 1 to 32"))
		return
	}
	err := h.harnesses.ApproveStep(r.Context(), r.PathValue("runId"), approval)
	h.respondToProposal(w, r, http.StatusOK, err)
}

func (h *Handler) ReviseHarnessStep(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	if normalizedContentType(r.Header.Get("Content-Type")) != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, errors.New("submit the revision as application/json"))
		return
	}
	var revision harness.RevisionRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&revision) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, errors.New("submit only the proposal index, revision and feedback or finish"))
		return
	}
	err := h.harnesses.Revise(r.Context(), r.PathValue("runId"), revision)
	h.respondToProposal(w, r, http.StatusAccepted, err)
}

func (h *Handler) respondToProposal(w http.ResponseWriter, r *http.Request, status int, err error) {
	switch {
	case errors.Is(err, harness.ErrInvalidEdits), errors.Is(err, harness.ErrInvalidRevision):
		writeError(w, http.StatusUnprocessableEntity, err)
	case errors.Is(err, harness.ErrNoProposal), errors.Is(err, harness.ErrRevisionLimit), errors.Is(err, harness.ErrCannotRevise), errors.Is(err, harness.ErrCannotFinish):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
	default:
		h.writeHarness(w, r, status)
	}
}

func (h *Handler) StartHarness(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	var request harness.Request
	if !decode(w, r, &request) {
		return
	}
	task, err := h.prepareHarness(r.Context(), request)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	run, err := h.harnesses.Start(r.Context(), request, task)
	if errors.Is(err, harness.ErrClosed) {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if errors.Is(err, harness.ErrBusy) {
		writeError(w, http.StatusTooManyRequests, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (h *Handler) prepareHarness(ctx context.Context, r harness.Request) (harness.Task, error) {
	var t harness.Task
	if _, err := r.Validate(); err != nil {
		return t, err
	}
	catalog, templates, err := h.resolveHarnessSource(ctx, r)
	if err != nil {
		return t, err
	}
	t.Catalog = templates
	if len(r.Containers) > 0 {
		t.CompileFlow = catalog.compileDecision
		t.Tools = harnessTools(r.Containers)
	}
	t.CatalogVersion = catalog.Version
	var target harnessEnvironmentPin
	t.Inventory = func(ctx context.Context) ([]harness.Capacity, error) { return h.harnessCapacity(ctx, r, &target) }
	if _, err = t.Inventory(ctx); err != nil {
		return t, err
	}
	t.EnvironmentVersionID = target.version
	var complete harnessdocker.Complete
	if r.Provider != "builtin" {
		if h.harnessProviders == nil {
			return t, fmt.Errorf("model providers unavailable")
		}
		complete, err = h.harnessProviders.BindModel(ctx, r.Provider, r.Model)
		if err != nil {
			return t, err
		}
	}
	t.Open = func(ctx context.Context, id string) (harness.Agent, error) {
		return harnessdocker.Open(ctx, id, complete)
	}
	t.Apply = func(ctx context.Context, run *harness.Run, save func() error) error {
		return h.applyHarness(ctx, catalog, target, run, save)
	}
	return t, nil
}

// Hold the reviewed environment identity stable, while allowing the live
// inventory to change between steps.
type harnessEnvironmentPin struct{ version, configuration string }

func (p *harnessEnvironmentPin) check(version domain.EnvironmentVersion) error {
	if version.ID == "" {
		return errors.New("environment has no active version")
	}
	if p.version == "" {
		p.version, p.configuration = version.ID, version.ConfigurationHash
		return nil
	}
	if p.version != version.ID || p.configuration != version.ConfigurationHash {
		return errors.New("the selected environment changed. Review the new version before running again")
	}
	return nil
}

func (h *Handler) harnessCapacity(ctx context.Context, r harness.Request, target *harnessEnvironmentPin) ([]harness.Capacity, error) {
	groups := []harness.Capacity{}
	if r.EnvironmentID == "" {
		return groups, nil
	}
	env, err := h.environments.Find(ctx, r.EnvironmentID)
	if err != nil {
		return nil, err
	}
	if env == nil {
		return nil, errors.New("environment not found")
	}
	if err := target.check(env.Version); err != nil {
		return nil, err
	}
	modes := map[string]bool{}
	isolated := r.Mode == "execute" && len(r.Containers) > 0
	for _, runtime := range env.Runtimes {
		if isolated && !runtime.Driver.SupportsIsolatedActivities() {
			continue
		}
		if r.Mode == "compose" || r.Mode == "execute" && runtime.Mode == domain.RuntimeModeExecution || r.Mode == "simulate" && runtime.Mode == domain.RuntimeModeSimulation {
			modes[runtime.ID] = true
		}
	}
	if len(modes) == 0 {
		if isolated {
			return nil, errors.New("generated activities need an environment with local, SSH or cloud Docker execution")
		}
		return nil, errors.New("choose an environment compatible with the requested mode")
	}
	enabled := map[string]bool{}
	for _, binding := range env.RuntimeBindings {
		if binding.Enabled && modes[binding.RuntimeID] {
			enabled[binding.ResourceID] = true
		}
	}
	for _, res := range env.Resources {
		if !res.Schedulable || !enabled[res.ID] {
			continue
		}
		cpu := res.CPUCapacity
		item := harness.Capacity{CPU: cpu, MemoryBytes: res.MemoryBytes, PricePerSecond: res.PricePerSecond, Count: 1}
		found := false
		for i, g := range groups {
			if g.CPU == cpu && g.MemoryBytes == item.MemoryBytes && g.PricePerSecond == item.PricePerSecond {
				groups[i].Count++
				found = true
				break
			}
		}
		if !found {
			groups = append(groups, item)
		}
	}
	if len(groups) == 0 && r.Mode != "compose" {
		return nil, errors.New("environment has no schedulable resources")
	}
	return groups, nil
}

func (h *Handler) applyHarness(ctx context.Context, catalog harnessCatalog, target harnessEnvironmentPin, run *harness.Run, save func() error) error {
	step := &run.Steps[len(run.Steps)-1]
	wf, err := catalog.decisionWorkflow(run)
	if err != nil {
		return err
	}
	if run.Request.Mode == "compose" {
		def, err := h.harnessDefinition(ctx, wf, run.WorkflowID, step.Index)
		if err != nil {
			return err
		}
		if err = h.workflows.Create(ctx, def); err != nil {
			return err
		}
		step.WorkflowID = def.ID
		step.VersionID = def.Version.ID
		step.Observation = fmt.Sprintf("Saved DAG with %d activities. No execution requested.", len(def.Version.Activities))
		return nil
	}
	prior := map[string]string{}
	for _, s := range run.Steps[:len(run.Steps)-1] {
		if s.Status == "failed" {
			continue
		}
		if s.Flow != nil {
			for _, node := range s.Flow.Nodes {
				prior[node.Name] = s.ExecutionID
			}
			continue
		}
		for _, node := range s.Activities {
			for _, name := range catalog.priorNames(node) {
				prior[name] = s.ExecutionID
			}
		}
	}
	batch := HarnessBatch{Workflow: wf, WorkflowID: run.WorkflowID, Step: step.Index, EnvironmentID: run.Request.EnvironmentID, PriorRuns: prior, Mode: run.Request.Mode}
	batch.target = target
	batch.metricOrdinals = catalog.metricOrdinals(*step)
	batch.CostLeft = run.Request.RemainingCost(run.Steps[:len(run.Steps)-1])
	record := func(result HarnessBatchResult) {
		step.WorkflowID, step.PlanID = result.WorkflowID, result.PlanID
		if step.WorkflowID != "" {
			run.WorkflowID = result.WorkflowID
			step.VersionID = fmt.Sprintf("%s-v%d", step.WorkflowID, step.Index)
		}
		step.EstimatedCost = result.Estimate.Cost
		step.EstimatedSeconds = result.Estimate.MakespanSeconds
	}
	batch.onPrepared = func(result HarnessBatchResult) error {
		record(result)
		if _, err := h.harnessCapacity(ctx, run.Request, &target); err != nil {
			return err
		}
		return save()
	}
	var checkpointErr error
	result, err := h.ExecuteHarnessBatch(ctx, batch, func(id string) {
		step.ExecutionID = id
		checkpointErr = save()
	})
	record(result)
	step.Observation = result.Observation
	if run.Request.GoalLoop && result.RunID != "" && ctx.Err() == nil && (err == nil || errors.Is(err, harness.ErrBatchFailed)) {
		step.Evidence = h.harnessEvidence(ctx, result, step)
	}
	if checkpointErr != nil {
		return fmt.Errorf("could not record execution: %w", checkpointErr)
	}
	return err
}
