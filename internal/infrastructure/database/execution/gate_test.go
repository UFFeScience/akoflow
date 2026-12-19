package execution

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/infrastructure/database"
	"github.com/UFFeScience/akoflow/internal/infrastructure/database/schema"
	"github.com/stretchr/testify/require"
)

func TestGateRestartAndConcurrentRelease(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/gate.db"
	db, err := database.Open(path)
	require.NoError(t, err)
	_, ddl, ok := strings.Cut(schema.SQL, "-- Durable activity gates\n")
	require.True(t, ok)
	_, err = db.Exec("CREATE TABLE execution_runs(id TEXT PRIMARY KEY,status TEXT); INSERT INTO execution_runs VALUES('run','running'),('other','failed');" + ddl)
	require.NoError(t, err)
	now := time.Now()
	deadline := now.Add(time.Minute)
	repo := New(db)
	for _, kind := range []string{"approval", "webhook", "event", "signal", "wait"} {
		_, released, err := repo.GateState(ctx, "run", kind, kind, deadline)
		require.NoError(t, err)
		require.False(t, released)
	}
	_, _, err = repo.GateState(ctx, "other", "approval", "approval", deadline)
	require.NoError(t, err)
	require.Error(t, repo.ReleaseGate(ctx, "other", "approval", now))
	require.Error(t, repo.ReleaseGate(ctx, "run", "wait", now))
	require.Error(t, repo.ReleaseGate(ctx, "run", "signal", deadline))
	require.Error(t, repo.ReleaseGate(ctx, "run", "unknown", now))
	require.NoError(t, db.Close())
	db, err = database.Open(path)
	require.NoError(t, err)
	repo = New(db)
	stored, released, err := repo.GateState(ctx, "run", "approval", "approval", now.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, deadline.Equal(stored))
	require.False(t, released)
	results := make(chan error, 8)
	for range 8 {
		go func() { results <- repo.ReleaseGate(ctx, "run", "approval", now) }()
	}
	success := 0
	for range 8 {
		if <-results == nil {
			success++
		}
	}
	require.Equal(t, 1, success)
	require.NoError(t, db.Close())
	db, err = database.Open(path)
	require.NoError(t, err)
	defer db.Close()
	repo = New(db)
	stored, released, err = repo.GateState(ctx, "run", "approval", "approval", now.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, deadline.Equal(stored))
	require.True(t, released)
	gates, err := repo.ListGates(ctx, "run")
	require.NoError(t, err)
	require.Len(t, gates, 5)
	require.NotNil(t, gates["approval"]["releasedAt"])
	require.Nil(t, gates["wait"]["releasedAt"])
	_, _, err = repo.GateState(ctx, "run", "approval", "event", deadline)
	require.Error(t, err)
	require.Error(t, repo.ReleaseGate(ctx, "run", "approval", now))
}

func TestTypedGatePersistence(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/typed.db"
	db, err := database.Open(path)
	require.NoError(t, err)
	_, ddl, _ := strings.Cut(schema.SQL, "-- Durable activity gates\n")
	_, err = db.Exec("CREATE TABLE execution_runs(id TEXT PRIMARY KEY,status TEXT); INSERT INTO execution_runs VALUES('run','running');" + ddl)
	require.NoError(t, err)
	repo := New(db)
	fields := `{"batch":"string"}`
	payload := `{"batch":"north"}`
	now := time.Now()
	_, _, err = repo.GateState(ctx, "run", "gate", "webhook", now.Add(time.Minute), fields)
	require.NoError(t, err)
	schema, err := repo.GateFields(ctx, "run", "gate")
	require.NoError(t, err)
	require.Equal(t, fields, schema)
	require.Error(t, repo.ReleaseGate(ctx, "run", "gate", now))
	require.NoError(t, repo.ReleaseGate(ctx, "run", "gate", now, fields, payload))
	require.Error(t, repo.ReleaseGate(ctx, "run", "gate", now, fields, "{}"))
	require.NoError(t, db.Close())
	db, err = database.Open(path)
	require.NoError(t, err)
	defer db.Close()
	value, err := New(db).WebhookPayload(ctx, "run", "gate")
	require.NoError(t, err)
	require.Equal(t, payload, value)
}
