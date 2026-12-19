package harness

import (
	"context"
	"encoding/json"
	"time"
)

type Profile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func Profiles() []Profile {
	return []Profile{
		{"balanced", "Adaptive", "Start with a small batch, check its results and refine the next step."},
		{"cautious", "One at a time", "Inspect each individual result before choosing the next activity."},
		{"parallel", "Parallel exploration", "Group independent trials to explore alternatives within the remaining budget."},
	}
}

type Request struct {
	// In execute mode, send bounded log and generated file excerpts, durations and task status to the chosen model and check the goal after execution.
	GoalLoop bool `json:"goalLoop,omitempty"`
	// Explicit authorization for this run to execute generated commands in the selected environment without step approval. Requires goalLoop.
	Autonomous bool `json:"autonomous,omitempty"`
	// Allowed OCI images. Each generated activity has its own offline container and only direct parents' outputs. Omit workflowId and activities. Review steps or authorize autonomous execution.
	Containers []string `json:"containers,omitempty"`
	// Pause before adding each proposed step. Approve it with approve_harness_step or cancel the run.
	ReviewSteps bool `json:"reviewSteps,omitempty"`
	// Optional non-sensitive experimental context and result criteria sent to the selected model.
	Context string `json:"context,omitempty"`
	// Optional cumulative HEFT cost limit in environment cost units, excluding model use.
	MaxEstimatedCost *float64 `json:"maxEstimatedCost,omitempty"`
	// An optional required output activity. Completion requires this template to have succeeded.
	RequiredActivity string `json:"requiredActivity,omitempty"`
	// Maximum instances of any one template across all steps. Defaults to one.
	MaxPerTemplate int `json:"maxPerTemplate,omitempty"`
	// Version from get_harness_catalog. Review activity commands and supply this version before real execution.
	CatalogVersion string `json:"catalogVersion,omitempty"`
	// One of balanced, cautious (one logical activity per step) or parallel.
	ProfileID string `json:"profileId"`
	// Objective, up to 4096 bytes. Do not include secrets.
	Goal string `json:"goal"`
	// builtin, ollama, opencode, openrouter, or a codex or claude CLI installed on the daemon host.
	Provider string `json:"provider"`
	// Confirm an ID from list_harness_models. list_harness_providers includes the optional default. Omit for builtin.
	Model string `json:"model,omitempty"`
	// Active workflow ID or builtin.demo or builtin.decision.
	WorkflowID string `json:"workflowId,omitempty"`
	// Approved template names from get_harness_catalog, including all prerequisites.
	Activities []string `json:"activities,omitempty"`
	// Environment with a compatible runtime. Required for simulation or execution.
	EnvironmentID string `json:"environmentId,omitempty"`
	// compose saves workflow versions, simulate estimates performance, execute starts real activities.
	Mode string `json:"mode"`
	// Decision limit from 1 to 32.
	MaxSteps int `json:"maxSteps"`
	// Total activity limit from 1 to 100, including expanded Flow work.
	MaxActivities int `json:"maxActivities"`
	// Wall time limit from 1 to 1440 minutes.
	TimeoutMinutes int `json:"timeoutMinutes"`
}

type Run struct {
	IsolatedActivities   bool      `json:"isolatedActivities,omitempty"`
	BlockedReason        string    `json:"blockedReason,omitempty"`
	EnvironmentVersionID string    `json:"environmentVersionId,omitempty"`
	ID                   string    `json:"id"`
	Request              Request   `json:"request"`
	Status               string    `json:"status"`
	CreatedAt            time.Time `json:"createdAt"`
	UpdatedAt            time.Time `json:"updatedAt"`
	Steps                []Step    `json:"steps"`
	Proposal             *Step     `json:"proposal,omitempty"`
	WorkflowID           string    `json:"workflowId,omitempty"`
	Error                string    `json:"error,omitempty"`
	Summary              string    `json:"summary,omitempty"`
}

type Step struct {
	Assessment       string     `json:"assessment,omitempty"`
	GoalMet          bool       `json:"goalMet,omitempty"`
	Evidence         []Evidence `json:"evidence,omitempty"`
	Flow             *FlowPlan  `json:"flow,omitempty"`
	RevisionError    string     `json:"revisionError,omitempty"`
	Revision         int        `json:"revision,omitempty"`
	Feedback         string     `json:"feedback,omitempty"`
	Editable         bool       `json:"editable,omitempty"`
	ApprovedAt       *time.Time `json:"approvedAt,omitempty"`
	EstimatedCost    float64    `json:"estimatedCost"`
	EstimatedSeconds float64    `json:"estimatedSeconds"`
	VersionID        string     `json:"versionId,omitempty"`
	SecondsLeft      int        `json:"secondsLeft"`
	Index            int        `json:"index"`
	Status           string     `json:"status"`
	Reason           string     `json:"reason"`
	Activities       []Activity `json:"activities"`
	WorkflowID       string     `json:"workflowId,omitempty"`
	ExecutionID      string     `json:"executionId,omitempty"`
	PlanID           string     `json:"planId,omitempty"`
	Observation      string     `json:"observation,omitempty"`
	Capacity         []Capacity `json:"capacity,omitempty"`
}

type Template struct {
	Atomic        bool     `json:"atomic,omitempty"`
	ActivityCount int      `json:"activityCount,omitempty"`
	Name          string   `json:"name"`
	Image         string   `json:"image"`
	DependsOn     []string `json:"dependsOn"`
	CPU           string   `json:"cpu,omitempty"`
	Memory        string   `json:"memory,omitempty"`
	Duration      float64  `json:"durationSeconds,omitempty"`
}

type Capacity struct {
	CPU            float64 `json:"cpu"`
	MemoryBytes    int64   `json:"memoryBytes"`
	PricePerSecond float64 `json:"pricePerSecond,omitempty"`
	Count          int     `json:"count"`
}

type Tool struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Image string `json:"image"`
}

type Activity struct {
	Tool            string   `json:"tool,omitempty"`
	OutputFiles     []string `json:"outputFiles,omitempty"`
	ProposedCommand string   `json:"proposedCommand,omitempty"`
	Command         string   `json:"command,omitempty"`
	ActivityCount   int      `json:"activityCount,omitempty"`
	Name            string   `json:"name"`
	Template        string   `json:"template"`
	Image           string   `json:"image"`
	DependsOn       []string `json:"dependsOn"`
}

type Action struct {
	Tool      string   `json:"tool,omitempty"`
	Name      string   `json:"name,omitempty"`
	Image     string   `json:"image,omitempty"`
	Command   string   `json:"command,omitempty"`
	Template  string   `json:"template,omitempty"`
	Repeat    int      `json:"repeat,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
}

type Decision struct {
	BlockedReason string          `json:"blockedReason,omitempty"`
	Flow          json.RawMessage `json:"flow,omitempty"`
	Reason        string          `json:"reason"`
	Actions       []Action        `json:"actions"`
	Done          bool            `json:"done"`
}

type History struct {
	Assessment  string     `json:"assessment,omitempty"`
	Failed      bool       `json:"failed,omitempty"`
	Evidence    []Evidence `json:"evidence,omitempty"`
	Activities  []Activity `json:"activities"`
	Observation string     `json:"observation"`
}

type State struct {
	IsolatedActivities bool `json:"isolatedActivities,omitempty"`
	flowNames          map[string]bool
	GoalLoop           bool            `json:"goalLoop,omitempty"`
	CheckOnly          bool            `json:"checkOnly,omitempty"`
	Tools              []Tool          `json:"tools,omitempty"`
	Operators          bool            `json:"operators,omitempty"`
	PreviousFlow       json.RawMessage `json:"previousFlow,omitempty"`
	Feedback           string          `json:"feedback,omitempty"`
	PreviousProposal   []Action        `json:"previousProposal,omitempty"`
	Containers         []string        `json:"containers,omitempty"`
	Context            string          `json:"context,omitempty"`
	EstimatedCostLeft  *float64        `json:"estimatedCostLeft,omitempty"`
	RequiredPath       []string        `json:"requiredPath,omitempty"`
	RequiredActivity   string          `json:"requiredActivity,omitempty"`
	MaxPerTemplate     int             `json:"maxPerTemplate"`
	Goal               string          `json:"goal"`
	Profile            Profile         `json:"profile"`
	Mode               string          `json:"mode"`
	Catalog            []Template      `json:"catalog"`
	Capacity           []Capacity      `json:"capacity"`
	History            []History       `json:"history"`
	StepsLeft          int             `json:"stepsLeft"`
	ActivitiesLeft     int             `json:"activitiesLeft"`
	SecondsLeft        int             `json:"secondsLeft"`
	Correction         string          `json:"correction,omitempty"`
}

type Journal interface {
	Presets
	Save(context.Context, Run) error
	Load(context.Context, string) (Run, error)
	List(ctx context.Context, generatedWorkflowID string) ([]Run, error)
}

type Agent interface {
	Decide(State) (Decision, error)
	Close()
}
