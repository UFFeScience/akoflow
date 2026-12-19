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
