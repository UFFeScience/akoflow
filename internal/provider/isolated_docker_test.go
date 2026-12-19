package provider_test

import (
	"testing"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/provider/kubernetes"
	"github.com/UFFeScience/akoflow/internal/provider/slurm"
	"github.com/stretchr/testify/require"
)

func TestIsolatedActivityRequiresRuntimeIsolationSupport(t *testing.T) {
	e := domain.ActivityExecutionContext{
		Activity: domain.Activity{Metadata: map[string]any{"isolatedActivity": true}},
	}
	_, err := kubernetes.New(nil, "").Start(t.Context(), e)
	require.ErrorContains(t, err, "isolated activities")
	_, err = slurm.New(nil, "").Start(t.Context(), e)
	require.ErrorContains(t, err, "isolated activities")
}
