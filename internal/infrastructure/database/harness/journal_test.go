package harness

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/UFFeScience/akoflow/internal/infrastructure/database"
	"github.com/stretchr/testify/require"
)

func TestInterruptKeepsCompletedWorkAndDoesNotReplay(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "instance.db"))
	require.NoError(t, err)
	defer db.Close()
	ctx := context.Background()
	require.NoError(t, database.Bootstrap(ctx, db))
	j := Journal{DB: db}
	_, err = j.Load(ctx, "missing")
	require.ErrorIs(t, err, sql.ErrNoRows)
	r := harness.Run{ID: "original", UpdatedAt: time.Now().UTC(), Status: "completed", Steps: []harness.Step{{Index: 1, Status: "completed", ExecutionID: "one"}}}
	require.NoError(t, j.Save(ctx, r))
	r.ID = "interrupted"
	r.Status = "running"
	r.Steps = append(r.Steps, harness.Step{Index: 2, Status: "running", ExecutionID: "two"})
	require.NoError(t, j.Save(ctx, r))
	require.NoError(t, j.Interrupt(ctx))
	require.NoError(t, j.Interrupt(ctx))
	runs, err := j.List(ctx)
	require.NoError(t, err)
	require.Len(t, runs, 2)
	require.Equal(t, "failed", runs[0].Status)
	require.Equal(t, "completed", runs[1].Status)
	interrupted, err := j.Load(ctx, r.ID)
	require.NoError(t, err)
	require.Equal(t, "interrupted", interrupted.Steps[1].Status)
	require.Equal(t, "two", interrupted.Steps[1].ExecutionID)
	require.Equal(t, r.Steps[0], interrupted.Steps[0])
}

func TestInterruptDiscardsPendingProposal(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "instance.db"))
	require.NoError(t, err)
	defer db.Close()
	ctx := t.Context()
	require.NoError(t, database.Bootstrap(ctx, db))
	j := Journal{DB: db}
	approved := time.Now().UTC()
	r := harness.Run{
		ID: "paused", Status: "running", Request: harness.Request{ReviewSteps: true}, UpdatedAt: approved,
		Steps:    []harness.Step{{Index: 1, Status: "completed", ApprovedAt: &approved, VersionID: "original-v1"}},
		Proposal: &harness.Step{Index: 2, Status: "pending"},
	}
	require.NoError(t, j.Save(ctx, r))
	saved, err := j.Load(ctx, r.ID)
	require.NoError(t, err)
	require.Equal(t, r, saved)
	require.NoError(t, j.Interrupt(ctx))
	final, err := j.Load(ctx, r.ID)
	require.NoError(t, err)
	require.Equal(t, "failed", final.Status)
	require.Nil(t, final.Proposal)
	require.Equal(t, r.Steps, final.Steps)
	require.ErrorIs(t, harness.New(ctx, j).Approve(ctx, r.ID, 2), harness.ErrNoProposal)
}
