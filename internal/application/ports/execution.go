package ports

import (
	"context"

	"github.com/UFFeScience/akoflow/internal/domain"
	domainexecution "github.com/UFFeScience/akoflow/internal/domain/execution"
)

type ExecutionRequest struct {
	HarnessInputs                     map[string][]RecordedWorkspaceInput      `json:"harnessInputs,omitempty"`
	FileRetention                     *domainexecution.FileRetention           `json:"fileRetention,omitempty"`
	ActivityFileRetention             map[string]domainexecution.FileRetention `json:"activityFileRetention,omitempty"`
	PreflightID                       string                                   `json:"preflightId,omitempty"`
	AcknowledgeWarnings               bool                                     `json:"acknowledgeWarnings,omitempty"`
	Run                               domain.ExecutionRun
	Plan                              domain.SchedulePlan
	Workflow                          domain.WorkflowVersion
	Resources                         []domain.Resource
	ExecutionScope                    domain.ExecutionScope
	Runtimes                          []domain.EnvironmentRuntime
	RuntimeBindings                   []domain.ResourceRuntimeBinding
	NetworkTopology                   domain.NetworkTopology
	ActivityProfiles                  []domain.ActivityResourceProfile
	PreparationRequirementsByActivity map[string]domain.PreparationRequirement
	RuntimeAllocations                map[string]domain.RuntimeAllocation
	Recovery                          *ExecutionRecovery  `json:"recovery,omitempty"`
	ActivityTest                      *ActivityTestSource `json:"activityTest,omitempty"`
}

type ActivityTestSource struct {
	RunID      string                              `json:"runId"`
	ActivityID string                              `json:"activityId"`
	Attempt    int                                 `json:"attempt"`
	Inputs     map[string][]RecordedWorkspaceInput `json:"inputs,omitempty"`
}

type RecordedWorkspaceInput struct {
	RunID              string                  `json:"runId,omitempty"`
	ProducerActivityID string                  `json:"producerActivityId"`
	OutputsOnly        bool                    `json:"outputsOnly,omitempty"`
	Entries            []domain.WorkspaceEntry `json:"entries"`
}

type ExecutionRecovery struct {
	Mode             string   `json:"mode"`
	ReuseActivityIDs []string `json:"reuseActivityIds,omitempty"`
	RetryActivityIDs []string `json:"retryActivityIds,omitempty"`
}

type PreparationCoordinator interface {
	Prepare(context.Context, string, domain.PreparationRequirement) (*domain.PreparationGate, error)
}

type PlanExecutor interface {
	Execute(context.Context, ExecutionRequest) (domain.ExecutionTrace, error)
}

type RuntimeAdapter interface {
	Modes() []domain.ExecutionMode
	Start(context.Context, domain.ActivityExecutionContext) (domain.ActivityHandle, error)
	Inspect(context.Context, domain.ActivityHandle) (domain.ActivityHandle, error)
	Stop(context.Context, domain.ActivityHandle) error
}

// RuntimeResolver selects an adapter from execution mode and runtime identity.
// It is the only point where application code knows that multiple execution
// technologies exist.
type RuntimeResolver interface {
	Resolve(domain.ExecutionMode, string) (RuntimeAdapter, error)
}

type ActivityExecutionStore interface {
	Save(context.Context, domain.ActivityHandle) error
	Find(context.Context, string) (*domain.ActivityHandle, error)
}

type ExecutionStore interface {
	ActivityExecutionStore
	CreateRun(context.Context, domain.ExecutionRun) error
	FindRun(context.Context, string) (*domain.ExecutionRun, error)
	SaveTask(context.Context, domain.TaskExecution) error
	CompleteRun(context.Context, domain.ExecutionTrace) error
	FailRun(context.Context, string, string) error
}

type WorkspaceStore interface {
	SaveWorkspace(context.Context, domain.ActivityWorkspace) error
	FindWorkspace(context.Context, string) (*domain.ActivityWorkspace, error)
	ListWorkspaces(context.Context, string) ([]domain.ActivityWorkspace, error)
	ListWorkspaceCandidates(context.Context) ([]domain.ActivityWorkspace, error)
	SaveWorkspaceLease(context.Context, domain.WorkspaceLease) error
	ListWorkspaceLeases(context.Context, string) ([]domain.WorkspaceLease, error)
}
