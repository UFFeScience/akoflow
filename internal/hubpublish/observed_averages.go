package hubpublish

import (
	"context"
	"fmt"
	"net/http"
)

type observedAverage struct {
	Seconds float64 `json:"seconds"`
	Runs    int     `json:"runs"`
}

func (m *Manager) observedAverages(ctx context.Context, definition WorkflowDefinition) map[string]observedAverage {
	if definition.PublicationID == "" || definition.Version < 1 {
		return nil
	}
	path := fmt.Sprintf("/publications/%s/versions/%d/observed-activity-averages", definition.PublicationID, definition.Version)
	var result struct{ Activities map[string]observedAverage }
	if m.historyRequest(ctx, definition.origin, http.MethodGet, path, nil, &result) != nil {
		return nil
	}
	return result.Activities
}
