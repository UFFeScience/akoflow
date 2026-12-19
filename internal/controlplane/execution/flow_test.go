package execution

import (
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestFlowDecisionAdmission(t *testing.T) {
	ids := map[string]string{"check": "id"}
	activity := domain.Activity{Metadata: map[string]any{"flowGuards": "check=1"}}
	completed := map[string]domain.TaskExecution{}
	_, err := flowSkipReason(activity, completed, ids)
	require.Error(t, err)
	for _, value := range []string{"0", "1", "256"} {
		task := domain.TaskExecution{}
		recordDecision(&task, domain.ActivityHandle{Log: "script output\nAKOFLOW_DECISION=" + value + "\n"})
		completed["id"] = task
		reason, err := flowSkipReason(activity, completed, ids)
		if value == "256" {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, value == "0", reason != "")
	}
	completed["id"] = domain.TaskExecution{Status: domain.TaskSkipped}
	reason, err := flowSkipReason(activity, completed, ids)
	require.NoError(t, err)
	require.Contains(t, reason, "skipped")
}
