package harness

import (
	"context"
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
	// Optional cumulative HEFT cost limit in environment cost units, excluding model use.
	MaxEstimatedCost *float64 `json:"maxEstimatedCost,omitempty"`
	// An optional required output activity. Completion requires this template to have succeeded.
	RequiredActivity string `json:"requiredActivity,omitempty"`
	// Maximum instances of any one template across all steps. Defaults to one.
	MaxPerTemplate int      `json:"maxPerTemplate,omitempty"`
	CatalogVersion string   `json:"catalogVersion,omitempty"`
	ProfileID      string   `json:"profileId"`
	Goal           string   `json:"goal"`
	Provider       string   `json:"provider"`
	Model          string   `json:"model,omitempty"`
	WorkflowID     string   `json:"workflowId"`
	Activities     []string `json:"activities"`
	EnvironmentID  string   `json:"environmentId,omitempty"`
	Mode           string   `json:"mode"`
	MaxSteps       int      `json:"maxSteps"`
	MaxActivities  int      `json:"maxActivities"`
	TimeoutMinutes int      `json:"timeoutMinutes"`
}

type Run struct {
	ID         string    `json:"id"`
	Request    Request   `json:"request"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
	Steps      []Step    `json:"steps"`
	WorkflowID string    `json:"workflowId,omitempty"`
	Error      string    `json:"error,omitempty"`
	Summary    string    `json:"summary,omitempty"`
}

type Step struct {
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

type Activity struct {
	ActivityCount int      `json:"activityCount,omitempty"`
	Name          string   `json:"name"`
	Template      string   `json:"template"`
	Image         string   `json:"image"`
	DependsOn     []string `json:"dependsOn"`
}

type Action struct {
	Template  string   `json:"template"`
	Repeat    int      `json:"repeat,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
}

type Decision struct {
	Reason  string   `json:"reason"`
	Actions []Action `json:"actions"`
	Done    bool     `json:"done"`
}

type History struct {
	Activities  []Activity `json:"activities"`
	Observation string     `json:"observation"`
}

type State struct {
	EstimatedCostLeft *float64   `json:"estimatedCostLeft,omitempty"`
	RequiredPath      []string   `json:"requiredPath,omitempty"`
	RequiredActivity  string     `json:"requiredActivity,omitempty"`
	MaxPerTemplate    int        `json:"maxPerTemplate"`
	Goal              string     `json:"goal"`
	Profile           Profile    `json:"profile"`
	Mode              string     `json:"mode"`
	Catalog           []Template `json:"catalog"`
	Capacity          []Capacity `json:"capacity"`
	History           []History  `json:"history"`
	StepsLeft         int        `json:"stepsLeft"`
	ActivitiesLeft    int        `json:"activitiesLeft"`
	SecondsLeft       int        `json:"secondsLeft"`
	Correction        string     `json:"correction,omitempty"`
}

type Journal interface {
	Save(context.Context, Run) error
	Load(context.Context, string) (Run, error)
	List(context.Context) ([]Run, error)
}

type Agent interface {
	Decide(State) (Decision, error)
	Close()
}
