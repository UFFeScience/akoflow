package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain"
	domainqueue "github.com/UFFeScience/akoflow/internal/domain/queue"
	domainworkflow "github.com/UFFeScience/akoflow/internal/domain/workflow"
)

const EventPlanningSessionRequested = "planning.session.requested"

var errPlanningCancelled = errors.New("planning session cancelled")

type SchedulerRegistry interface {
	Find(string) (ports.Scheduler, bool)
	List() []ports.SchedulerDescriptor
}

type HistoricalProfileSource func(context.Context, domain.WorkflowDefinition, []domain.Resource, []domain.EnvironmentDefinition) []domain.ActivityResourceProfile

type Coordinator struct {
	historyMu    sync.RWMutex
	history      HistoricalProfileSource
	Store        ports.PlanningStore
	Plans        ports.PlanStore
	Workflows    ports.WorkflowStore
	Environments ports.EnvironmentCatalog
	Resources    ports.ResourceInventory
	Scopes       ports.ExecutionScopeStore
	Topologies   ports.NetworkTopologyStore
	Validator    ports.PlanValidator
	Registry     SchedulerRegistry
	Events       ports.EventPublisher
	planningMu   sync.Mutex
	activeMu     sync.Mutex
	activeID     string
	activeCancel context.CancelFunc
}

func (s *Coordinator) SetHistoricalProfiles(source HistoricalProfileSource) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	s.history = source
}

func (s *Coordinator) historicalProfiles(ctx context.Context, workflow domain.WorkflowVersion, resources []domain.Resource, environments []domain.EnvironmentDefinition) []domain.ActivityResourceProfile {
	s.historyMu.RLock()
	source := s.history
	s.historyMu.RUnlock()
	if source == nil {
		return nil
	}
	definition, err := s.Workflows.Find(ctx, workflow.WorkflowID)
	if err != nil || definition == nil {
		return nil
	}
	copy := *definition
	copy.Version = workflow
	return source(ctx, copy, resources, environments)
}

func (s *Coordinator) Algorithms() []ports.SchedulerDescriptor { return s.Registry.List() }

func (s *Coordinator) Create(
	ctx context.Context,
	session domain.PlanningSession,
) (*domain.PlanningSession, error) {
	if err := validatePlanningSession(session); err != nil {
		return nil, err
	}
	runs, err := s.buildAlgorithmRuns(session)
	if err != nil {
		return nil, err
	}
	workflow, err := s.Workflows.FindVersion(ctx, session.WorkflowVersionID)
	if err != nil || workflow == nil {
		if err == nil {
			err = fmt.Errorf("workflow version not found")
		}
		return nil, err
	}
	if workflow.Archived {
		return nil, fmt.Errorf("this workflow is archived; restore it before creating a planning session")
	}
	if err := normalizeInterferenceConfiguration(&session, *workflow); err != nil {
		return nil, err
	}
	scope, err := s.Scopes.FindScope(ctx, session.ExecutionScopeID)
	if err != nil || scope == nil {
		if err == nil {
			err = fmt.Errorf("execution scope not found")
		}
		return nil, err
	}
	if topology, topologyErr := s.Topologies.Find(ctx, session.NetworkTopologyID); topologyErr != nil || topology == nil {
		err = topologyErr
		if err == nil {
			err = fmt.Errorf("network topology not found")
		}
		return nil, err
	}
	resources, err := s.sessionResources(ctx, session, *scope, nil)
	if err != nil {
		return nil, err
	}
	for index := range runs {
		runs[index].Estimate = estimateAlgorithmRun(
			runs[index].Algorithm,
			runs[index].Configuration,
			*workflow,
			*scope,
			resources,
		)
	}
	session.Status = domain.PlanningStatusQueued
	session.CreatedAt = time.Now().UTC()
	if err := s.Store.CreateSession(ctx, session, runs); err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(map[string]string{"planningSessionId": session.ID})
	job, err := domainqueue.New(domainqueue.CategoryPlanning, EventPlanningSessionRequested, payload, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	job.AggregateType = "planning_session"
	job.AggregateID = session.ID
	job.IdempotencyKey = "planning-session:" + session.ID
	if _, err := s.Events.Publish(ctx, job); err != nil {
		return nil, err
	}
	return &session, nil
}

func normalizeInterferenceConfiguration(session *domain.PlanningSession, workflow domain.WorkflowVersion) error {
	interference, err := decodeInterferenceMatrix(session.Configuration[interferenceConfigurationKey])
	if err != nil {
		return err
	}
	interference, err = normalizeInterferenceMatrix(interference, workflow)
	if err != nil {
		return err
	}
	knowledge, err := decodeInterferenceMatrix(session.Configuration[interferenceKnowledgeConfigurationKey])
	if err != nil {
		return fmt.Errorf("decode interference knowledge: %w", err)
	}
	knowledge, err = normalizeInterferenceMatrix(knowledge, workflow)
	if err != nil {
		return fmt.Errorf("normalize interference knowledge: %w", err)
	}
	if interference == nil && knowledge == nil {
		return nil
	}
	if session.Configuration == nil {
		session.Configuration = map[string]any{}
	}
	if interference != nil {
		session.Configuration[interferenceConfigurationKey] = interference
	}
	if knowledge != nil {
		if interference == nil {
			return fmt.Errorf("interference knowledge requires an execution interference matrix")
		}
		session.Configuration[interferenceKnowledgeConfigurationKey] = knowledge
	}
	return nil
}

func validatePlanningSession(session domain.PlanningSession) error {
	missingReference := session.ID == "" || session.WorkflowVersionID == "" ||
		session.ExecutionScopeID == "" || session.NetworkTopologyID == ""
	if missingReference {
		return fmt.Errorf("planning session id, workflow version, execution scope and topology are required")
	}
	if len(session.Algorithms) == 0 {
		return fmt.Errorf("select at least one planning algorithm")
	}
	return nil
}

func (s *Coordinator) buildAlgorithmRuns(
	session domain.PlanningSession,
) ([]domain.AlgorithmRun, error) {
	seen := map[string]bool{}
	runs := make([]domain.AlgorithmRun, 0, len(session.Algorithms))
	for _, selection := range session.Algorithms {
		scheduler, ok := s.Registry.Find(selection.ID)
		if !ok {
			return nil, fmt.Errorf("planning algorithm %q is not registered", selection.ID)
		}
		if seen[selection.ID] {
			return nil, fmt.Errorf("planning algorithm %q is duplicated", selection.ID)
		}
		seen[selection.ID] = true
		descriptor := scheduler.Descriptor()
		runs = append(runs, domain.AlgorithmRun{
			ID: session.ID + "-" + selection.ID, PlanningSessionID: session.ID,
			Algorithm: selection.ID, Objective: descriptor.Objective,
			Status: domain.PlanningStatusQueued, Configuration: selection.Configuration,
		})
	}
	return runs, nil
}

func (s *Coordinator) Execute(ctx context.Context, sessionID string) error {
	if err := s.Store.SetSessionQueued(ctx, sessionID); err != nil {
		return err
	}
	s.planningMu.Lock()
	defer s.planningMu.Unlock()

	session, err := s.Store.FindSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if session == nil {
		return fmt.Errorf("planning session %q not found", sessionID)
	}
	if session.Status == domain.PlanningStatusCompleted || session.Status == domain.PlanningStatusCancelled {
		return nil
	}
	executionContext, cancel := context.WithCancel(ctx)
	s.setActiveSession(sessionID, cancel)
	defer func() {
		cancel()
		s.clearActiveSession(sessionID)
	}()
	if err := s.Store.SetSessionRunning(executionContext, sessionID); err != nil {
		return err
	}
	if err := executionContext.Err(); err != nil {
		result := s.interruptionResult(context.WithoutCancel(ctx), sessionID)
		if errors.Is(result, errPlanningCancelled) {
			return nil
		}
		return result
	}
	request, err := s.buildRequest(executionContext, *session)
	if err != nil {
		_ = s.Store.SetSessionFailed(ctx, sessionID, err.Error())
		return err
	}
	runs, err := s.Store.ListAlgorithmRuns(executionContext, sessionID)
	if err != nil {
		return err
	}
	if err := s.ensureRunEstimates(ctx, runs, request); err != nil {
		return err
	}
	if err := s.runAlgorithms(executionContext, ctx, sessionID, runs, request); err != nil {
		if errors.Is(err, errPlanningCancelled) {
			return nil
		}
		return err
	}
	return s.completeSession(ctx, sessionID)
}

func (s *Coordinator) ensureRunEstimates(
	ctx context.Context,
	runs []domain.AlgorithmRun,
	request domain.PlanningRequest,
) error {
	for index := range runs {
		if runs[index].Estimate.DurationSeconds > 0 {
			continue
		}
		runs[index].Estimate = estimateAlgorithmRun(
			runs[index].Algorithm,
			runs[index].Configuration,
			request.Workflow,
			request.ExecutionScope,
			request.Resources,
		)
		if err := s.Store.SetAlgorithmRunEstimate(ctx, runs[index].ID, runs[index].Estimate); err != nil {
			return err
		}
	}
	return nil
}

func (s *Coordinator) runAlgorithms(
	executionContext context.Context,
	persistenceContext context.Context,
	sessionID string,
	runs []domain.AlgorithmRun,
	request domain.PlanningRequest,
) error {
	completed := 0
	for _, run := range runs {
		if executionContext.Err() != nil {
			return s.interruptionResult(context.WithoutCancel(persistenceContext), sessionID)
		}
		if run.Status == domain.PlanningStatusCompleted {
			completed++
			continue
		}
		scheduler, ok := s.Registry.Find(run.Algorithm)
		if !ok {
			_ = s.Store.SetAlgorithmRunFailed(persistenceContext, run.ID, "algorithm is no longer registered")
			continue
		}
		_ = s.Store.SetAlgorithmRunRunning(persistenceContext, run.ID)
		reporter := progressReporter{store: s.Store, sessionID: sessionID, runID: run.ID, completedRuns: completed, totalRuns: len(runs)}
		sink := &candidateSink{store: s.Store, validator: s.Validator, request: request, sessionID: sessionID, run: run}
		if err := scheduler.Schedule(executionContext, request, run.Configuration, reporter, sink); err != nil {
			if executionContext.Err() != nil {
				return s.interruptionResult(context.WithoutCancel(persistenceContext), sessionID)
			}
			_ = s.Store.SetAlgorithmRunFailed(persistenceContext, run.ID, err.Error())
			continue
		}
		_ = s.Store.SetAlgorithmRunCompleted(persistenceContext, run.ID)
		completed++
		_ = s.Store.UpdateSessionProgress(persistenceContext, sessionID, float64(completed)/float64(len(runs)))
	}
	return nil
}

func (s *Coordinator) interruptionResult(ctx context.Context, sessionID string) error {
	session, err := s.Store.FindSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if session != nil && session.Status == domain.PlanningStatusCancelled {
		return errPlanningCancelled
	}
	return context.Canceled
}

func (s *Coordinator) completeSession(ctx context.Context, sessionID string) error {
	candidates, err := s.Store.ListCandidates(ctx, sessionID)
	if err != nil {
		return err
	}
	if len(candidates) == 0 {
		err = fmt.Errorf("no planning algorithm produced a valid candidate")
		_ = s.Store.SetSessionFailed(ctx, sessionID, err.Error())
		return err
	}
	rankCandidates(candidates)
	if err := s.Store.UpdateCandidateRanks(ctx, candidates); err != nil {
		return err
	}
	return s.Store.SetSessionCompleted(ctx, sessionID)
}

func (s *Coordinator) Cancel(ctx context.Context, sessionID string) error {
	session, err := s.Store.FindSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if session == nil {
		return fmt.Errorf("planning session %q not found", sessionID)
	}
	if session.Status == domain.PlanningStatusCompleted || session.Status == domain.PlanningStatusFailed {
		return fmt.Errorf("planning session %q is already %s", sessionID, session.Status)
	}
	if session.Status == domain.PlanningStatusCancelled {
		return nil
	}
	if err := s.cancelSession(ctx, sessionID); err != nil {
		return err
	}
	s.activeMu.Lock()
	if s.activeID == sessionID && s.activeCancel != nil {
		s.activeCancel()
	}
	s.activeMu.Unlock()
	return nil
}

func (s *Coordinator) cancelSession(ctx context.Context, sessionID string) error {
	runs, err := s.Store.ListAlgorithmRuns(ctx, sessionID)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if err := s.Store.SetAlgorithmRunCancelled(ctx, run.ID); err != nil {
			return err
		}
	}
	return s.Store.SetSessionCancelled(ctx, sessionID)
}

func (s *Coordinator) setActiveSession(sessionID string, cancel context.CancelFunc) {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	s.activeID = sessionID
	s.activeCancel = cancel
}

func (s *Coordinator) clearActiveSession(sessionID string) {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if s.activeID == sessionID {
		s.activeID = ""
		s.activeCancel = nil
	}
}

func (s *Coordinator) buildRequest(
	ctx context.Context,
	session domain.PlanningSession,
) (domain.PlanningRequest, error) {
	workflow, err := s.Workflows.FindVersion(ctx, session.WorkflowVersionID)
	if err != nil || workflow == nil {
		return domain.PlanningRequest{}, fmt.Errorf("load workflow version: %w", err)
	}
	scope, err := s.Scopes.FindScope(ctx, session.ExecutionScopeID)
	if err != nil || scope == nil {
		return domain.PlanningRequest{}, fmt.Errorf("load execution scope: %w", err)
	}
	topology, err := s.Topologies.Find(ctx, session.NetworkTopologyID)
	if err != nil || topology == nil {
		return domain.PlanningRequest{}, fmt.Errorf("load network topology: %w", err)
	}
	definitions, err := s.Environments.List(ctx)
	if err != nil {
		return domain.PlanningRequest{}, err
	}
	allResources, err := s.sessionResources(ctx, session, *scope, definitions)
	if err != nil {
		return domain.PlanningRequest{}, err
	}
	allowed := map[string]bool{}
	for _, id := range scope.EnvironmentVersionIDs {
		allowed[id] = true
	}
	resources := []domain.Resource{}
	for _, resource := range allResources {
		if allowed[resource.EnvironmentVersionID] {
			resources = append(resources, resource)
		}
	}
	if err := applyWorkspaceBudgetSnapshot(resources, session.Configuration["workspaceStorageBudgetSnapshot"]); err != nil {
		return domain.PlanningRequest{}, err
	}
	environments := []domain.EnvironmentVersion{}
	profiles := []domain.ActivityResourceProfile{}
	for _, definition := range definitions {
		if allowed[definition.Version.ID] {
			environments = append(environments, definition.Version)
			profiles = append(profiles, definition.Profiles...)
		}
	}
	interference, err := decodeInterferenceMatrix(session.Configuration[interferenceConfigurationKey])
	if err != nil {
		return domain.PlanningRequest{}, err
	}
	knowledge, err := decodeInterferenceMatrix(session.Configuration[interferenceKnowledgeConfigurationKey])
	if err != nil {
		return domain.PlanningRequest{}, fmt.Errorf("decode interference knowledge: %w", err)
	}
	projectedWorkflow, err := domainworkflow.ProjectWorkspaceDependencies(*workflow)
	if err != nil {
		return domain.PlanningRequest{}, fmt.Errorf("project workspace dependencies: %w", err)
	}
	if snapshot, snapshotErr := calibratedProfileSnapshot(session.Configuration["activityProfileSnapshot"], projectedWorkflow, resources); snapshotErr != nil {
		return domain.PlanningRequest{}, snapshotErr
	} else if snapshot != nil {
		profiles = snapshot
	} else {
		profiles = append(profiles, s.historicalProfiles(ctx, *workflow, resources, definitions)...)
	}
	return domain.PlanningRequest{
		Workflow:              projectedWorkflow,
		ExecutionScope:        *scope,
		Environments:          environments,
		Resources:             resources,
		NetworkTopology:       *topology,
		ActivityProfiles:      profiles,
		DeadlineSeconds:       session.DeadlineSeconds,
		Budget:                session.Budget,
		Interference:          interference,
		InterferenceKnowledge: knowledge,
	}, nil
}

func applyWorkspaceBudgetSnapshot(resources []domain.Resource, raw any) error {
	if raw == nil {
		return nil
	}
	payload, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var snapshots map[string]any
	if err := json.Unmarshal(payload, &snapshots); err != nil {
		return fmt.Errorf("decode workspace storage budgets: %w", err)
	}
	for i := range resources {
		if budget, exists := snapshots[resources[i].ID]; exists {
			metadata := map[string]any{}
			for key, value := range resources[i].Metadata {
				metadata[key] = value
			}
			metadata["workspaceStorageBudget"] = budget
			resources[i].Metadata = metadata
		}
	}
	return nil
}

func (s *Coordinator) Select(
	ctx context.Context,
	sessionID string,
	candidateID string,
) (*domain.SchedulePlan, error) {
	candidate, err := s.Store.FindCandidate(ctx, candidateID)
	if err != nil {
		return nil, err
	}
	if candidate == nil {
		return nil, fmt.Errorf("planning candidate not found")
	}
	if candidate.PlanningSessionID != sessionID {
		return nil, fmt.Errorf("candidate does not belong to planning session")
	}
	if !candidate.Feasible {
		return nil, fmt.Errorf("an infeasible candidate cannot be selected")
	}
	// Candidates persisted before lifecycle identity normalization may still
	// carry scheduler-temporary action IDs. Normalize again at promotion time
	// so historical candidates can coexist as independent schedule plans.
	reidentifyCandidatePlan(&candidate.Plan, candidate.Plan.ID)
	if err := s.Store.SelectCandidate(ctx, sessionID, *candidate); err != nil {
		return nil, err
	}
	return &candidate.Plan, nil
}

type progressReporter struct {
	store                    ports.PlanningStore
	sessionID, runID         string
	completedRuns, totalRuns int
}

func (r progressReporter) Report(ctx context.Context, progress float64, _ string) error {
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}
	if err := r.store.UpdateAlgorithmRunProgress(ctx, r.runID, progress); err != nil {
		return err
	}
	return r.store.UpdateSessionProgress(ctx, r.sessionID, (float64(r.completedRuns)+progress)/float64(r.totalRuns))
}

type candidateSink struct {
	store     ports.PlanningStore
	validator ports.PlanValidator
	request   domain.PlanningRequest
	sessionID string
	run       domain.AlgorithmRun
	count     int
}

func (s *candidateSink) Emit(ctx context.Context, plan domain.SchedulePlan) error {
	if s.request.Interference != nil {
		if plan.Metadata == nil {
			plan.Metadata = map[string]any{}
		}
		plan.Metadata[interferenceConfigurationKey] = s.request.Interference
	}
	if err := s.validator.Validate(
		plan,
		s.request.Workflow,
		s.request.Resources,
		s.request.ExecutionScope,
		s.request.NetworkTopology,
	); err != nil {
		return fmt.Errorf("validate %s candidate: %w", s.run.Algorithm, err)
	}
	recordPlanPricing(&plan, s.request)
	recordExecutionReferences(&plan, s.request.ActivityProfiles)
	planHash, err := planFingerprint(plan)
	if err != nil {
		return err
	}
	fingerprint := candidateFingerprint(s.run.ID, planHash)
	s.count++
	reidentifyCandidatePlan(&plan, fmt.Sprintf("%s-%s", s.sessionID, fingerprint[:12]))
	candidate := domain.PlanCandidate{
		ID:                "candidate-" + fingerprint[:20],
		PlanningSessionID: s.sessionID,
		AlgorithmRunID:    s.run.ID,
		Algorithm:         s.run.Algorithm,
		Objective:         s.run.Objective,
		Feasible:          plan.Predicted.Feasible,
		Predicted:         plan.Predicted,
		Plan:              plan,
		Fingerprint:       fingerprint,
		CreatedAt:         time.Now().UTC(),
	}
	return s.store.SaveCandidate(ctx, candidate)
}

func recordExecutionReferences(plan *domain.SchedulePlan, profiles []domain.ActivityResourceProfile) {
	type placement struct{ activityID, resourceID string }
	references := make(map[placement]any)
	for _, profile := range profiles {
		if value := profile.Metadata["executionReference"]; profile.Source == "hub-history" && value != nil {
			references[placement{profile.ActivityID, profile.ResourceID}] = value
		}
	}
	for index := range plan.Assignments {
		assignment := &plan.Assignments[index]
		if value := references[placement{assignment.ActivityID, assignment.ResourceID}]; value != nil {
			if assignment.Metadata == nil {
				assignment.Metadata = map[string]any{}
			}
			assignment.Metadata["executionReference"] = value
		}
	}
}

func reidentifyCandidatePlan(plan *domain.SchedulePlan, planID string) {
	plan.ID = planID
	assignmentIDs := make(map[string]string, len(plan.Assignments))
	for index := range plan.Assignments {
		oldID := plan.Assignments[index].ID
		plan.Assignments[index].PlanID = plan.ID
		plan.Assignments[index].ID = plan.ID + "-" + plan.Assignments[index].ActivityID
		assignmentIDs[oldID] = plan.Assignments[index].ID
	}
	lifecycleIDs := make(map[string]string, len(plan.LifecycleActions))
	for index := range plan.LifecycleActions {
		oldID := plan.LifecycleActions[index].ID
		newID := fmt.Sprintf("%s-lifecycle-%d", plan.ID, index+1)
		lifecycleIDs[oldID] = newID
		plan.LifecycleActions[index].ID = newID
		plan.LifecycleActions[index].SchedulePlanID = plan.ID
	}
	for index := range plan.LifecycleActions {
		for dependencyIndex, dependencyID := range plan.LifecycleActions[index].DependsOn {
			if rewritten, exists := lifecycleIDs[dependencyID]; exists {
				plan.LifecycleActions[index].DependsOn[dependencyIndex] = rewritten
				continue
			}
			if rewritten, exists := assignmentIDs[dependencyID]; exists {
				plan.LifecycleActions[index].DependsOn[dependencyIndex] = rewritten
			}
		}
	}
}

func planFingerprint(plan domain.SchedulePlan) (string, error) {
	copy := plan
	copy.ID = ""
	for index := range copy.Assignments {
		copy.Assignments[index].ID = ""
		copy.Assignments[index].PlanID = ""
	}
	data, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func candidateFingerprint(runID, planHash string) string {
	hash := sha256.Sum256([]byte(runID + ":" + planHash))
	return hex.EncodeToString(hash[:])
}

func rankCandidates(items []domain.PlanCandidate) {
	for index := range items {
		items[index].Dominated = false
		items[index].ParetoOptimal = false
	}
	for i := range items {
		for j := range items {
			if i == j {
				continue
			}
			if dominates(items[j], items[i]) {
				items[i].Dominated = true
				break
			}
		}
		items[i].ParetoOptimal = items[i].Feasible && !items[i].Dominated
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Feasible != items[j].Feasible {
			return items[i].Feasible
		}
		if items[i].ParetoOptimal != items[j].ParetoOptimal {
			return items[i].ParetoOptimal
		}
		if items[i].Predicted.MakespanSeconds != items[j].Predicted.MakespanSeconds {
			return items[i].Predicted.MakespanSeconds < items[j].Predicted.MakespanSeconds
		}
		return items[i].Predicted.Cost < items[j].Predicted.Cost
	})
	for index := range items {
		items[index].Rank = index + 1
	}
}
func dominates(left, right domain.PlanCandidate) bool {
	if !left.Feasible {
		return false
	}
	if !right.Feasible {
		return true
	}
	noWorse := left.Predicted.MakespanSeconds <= right.Predicted.MakespanSeconds && left.Predicted.Cost <= right.Predicted.Cost
	strict := left.Predicted.MakespanSeconds < right.Predicted.MakespanSeconds || left.Predicted.Cost < right.Predicted.Cost
	return noWorse && strict
}

func NormalizeAlgorithmID(value string) string { return strings.ToLower(strings.TrimSpace(value)) }
