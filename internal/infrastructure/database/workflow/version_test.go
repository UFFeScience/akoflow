package workflow

import (
	"context"
	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestNewVersionRetainsOriginal(t *testing.T) {
	r := setupRepository(t)
	ctx := context.Background()
	d := Definition{ID: "analysis", Name: "analysis", Namespace: "science", ExternalID: "analysis"}
	d.Version = domain.WorkflowVersion{ID: "analysis-v1", WorkflowID: d.ID, Version: 1, DefinitionHash: "first"}
	require.NoError(t, r.Create(ctx, d))
	d.Version = domain.WorkflowVersion{ID: "analysis-v2", WorkflowID: d.ID, Version: 2, DefinitionHash: "second"}
	require.NoError(t, r.Create(ctx, d))
	require.Error(t, r.Create(ctx, d))
	old, err := r.FindVersion(ctx, "analysis-v1")
	require.NoError(t, err)
	require.Equal(t, "first", old.DefinitionHash)
	latest, err := r.Find(ctx, d.ID)
	require.NoError(t, err)
	require.Equal(t, "second", latest.Version.DefinitionHash)
}
