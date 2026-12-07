package hubpublish

import (
	"math"
	"strings"

	"github.com/UFFeScience/akoflow/internal/domain"
)

type importedActivityTiming struct {
	Observed     map[string]observedAverage `json:"observedByActivity,omitempty"`
	Author       string                     `json:"author,omitempty"`
	MachineLabel string                     `json:"machineLabel,omitempty"`
	Architecture string                     `json:"architecture"`
	Runtime      string                     `json:"runtime"`
	Seconds      map[string]float64         `json:"secondsByActivity"`
}

func importedTiming(version domain.WorkflowVersion, reference executionReferenceChoice) *importedActivityTiming {
	if len(reference.Resources) == 0 {
		return nil
	}
	resource := reference.Resources[0]
	architecture, runtime := historyArchitecture(resource.Architecture), strings.TrimSpace(resource.Runtime)
	if architecture == "" || runtime == "" {
		return nil
	}
	for _, other := range reference.Resources[1:] {
		if historyArchitecture(other.Architecture) != architecture || !strings.EqualFold(strings.TrimSpace(other.Runtime), runtime) {
			return nil
		}
	}
	names := make(map[string]int)
	for _, activity := range version.Activities {
		names[activity.Name]++
	}
	measured := make(map[string]float64)
	for _, item := range reference.Activities {
		if _, duplicate := measured[item.Name]; duplicate {
			measured[item.Name] = 0
		} else if item.Seconds > 0 && !math.IsInf(item.Seconds, 0) {
			measured[item.Name] = item.Seconds
		}
	}
	timing := &importedActivityTiming{
		Author: strings.TrimSpace(reference.Author), MachineLabel: strings.TrimSpace(reference.MachineLabel),
		Architecture: architecture, Runtime: runtime, Seconds: make(map[string]float64),
	}
	for _, activity := range version.Activities {
		if seconds := measured[activity.Name]; names[activity.Name] == 1 && seconds > 0 {
			timing.Seconds[activity.ID] = seconds
		}
	}
	if len(timing.Seconds) == 0 {
		return nil
	}
	return timing
}

func (timing *importedActivityTiming) estimate(activityID string, profile ActivityHistoryProfile) (ActivityHistoryEstimate, bool) {
	if timing != nil {
		if average := timing.Observed[activityID]; average.Runs > 0 && average.Seconds > 0 && !math.IsInf(average.Seconds, 0) {
			return ActivityHistoryEstimate{MedianSeconds: average.Seconds, MinSeconds: average.Seconds, MaxSeconds: average.Seconds, SampleCount: average.Runs}, true
		}
	}
	if timing == nil || timing.Architecture != profile.Architecture || !strings.EqualFold(timing.Runtime, profile.Runtime) {
		return ActivityHistoryEstimate{}, false
	}
	seconds := timing.Seconds[activityID]
	return ActivityHistoryEstimate{
		SelectedReference: true,
		MedianSeconds:     seconds,
		MinSeconds:        seconds,
		MaxSeconds:        seconds,
		SampleCount:       1,
	}, seconds > 0
}

func withObservedAverages(timing *importedActivityTiming, version domain.WorkflowVersion, averages map[string]observedAverage) *importedActivityTiming {
	if len(averages) == 0 {
		return timing
	}
	names := make(map[string]int)
	for _, activity := range version.Activities {
		names[activity.Name]++
	}
	if timing == nil {
		timing = &importedActivityTiming{}
	}
	timing.Observed = make(map[string]observedAverage)
	for _, activity := range version.Activities {
		average := averages[activity.Name]
		if names[activity.Name] == 1 && average.Seconds > 0 && average.Runs > 0 {
			timing.Observed[activity.ID] = average
		}
	}
	return timing
}
