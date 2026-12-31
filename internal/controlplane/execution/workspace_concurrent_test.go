package execution

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

// Like SQLite, return detached snapshots. Stall the first reader so the two
// consumers would each see a sealed producer without per-workspace ordering.
type concurrentLeaseStore struct {
	*retentionWorkspaceStore
	mu      sync.Mutex
	read    chan struct{}
	readers int
}

func (s *concurrentLeaseStore) FindWorkspace(context.Context, string) (*domain.ActivityWorkspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := s.workspace
	return &snapshot, nil
}

func (s *concurrentLeaseStore) SaveWorkspace(_ context.Context, workspace domain.ActivityWorkspace) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspace = workspace
	return nil
}

func (s *concurrentLeaseStore) ListWorkspaceLeases(context.Context, string) ([]domain.WorkspaceLease, error) {
	s.mu.Lock()
	leases := slices.Clone(s.leases)
	s.readers++
	first := s.readers == 1
	s.mu.Unlock()
	if first {
		<-s.read
	}
	return leases, nil
}

type countingReleaser struct {
	WorkspaceManager
	calls atomic.Int32
}

func (m *countingReleaser) Release(context.Context, domain.ActivityWorkspace) (domain.WorkspaceReleaseResult, error) {
	if m.calls.Add(1) == 1 {
		return domain.WorkspaceReleaseResult{ReclaimedBytes: 100}, nil
	}
	return domain.WorkspaceReleaseResult{}, nil
}

func TestParallelConsumersReconcileProducerExactlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name     string
		released bool
	}{
		{"simultaneous release", true}, {"last lease released during first read", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := &concurrentLeaseStore{read: make(chan struct{}), retentionWorkspaceStore: &retentionWorkspaceStore{
					workspace: domain.ActivityWorkspace{ID: "producer", RunID: "run", State: domain.WorkspaceSealed},
					leases:    []domain.WorkspaceLease{{WorkspaceID: "producer", Released: tc.released}},
				}}
				manager := &countingReleaser{}
				s := &Supervisor{executions: store, config: Config{Workspaces: manager}}
				done := make(chan error, 2)
				go func() { done <- s.reconcileWorkspace(t.Context(), "producer") }()
				synctest.Wait()
				store.mu.Lock()
				store.leases[0].Released = true
				store.mu.Unlock()
				go func() { done <- s.reconcileWorkspace(t.Context(), "producer") }()
				synctest.Wait()
				close(store.read)
				synctest.Wait()
				require.NoError(t, <-done)
				require.NoError(t, <-done)
				require.Equal(t, int32(1), manager.calls.Load())
				require.Equal(t, domain.WorkspaceReleased, store.workspace.State)
				require.Equal(t, int64(100), store.workspace.ReclaimedBytes)
			})
		})
	}
}

func TestOnlyConsumersOfTheSameWorkspaceWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Supervisor{}
		release, err := s.lockWorkspace(t.Context(), "busy")
		require.NoError(t, err)
		other, err := s.lockWorkspace(t.Context(), "free")
		require.NoError(t, err)
		other()
		ctx, cancel := context.WithCancel(t.Context())
		waiter := make(chan error, 1)
		go func() { _, err := s.lockWorkspace(ctx, "busy"); waiter <- err }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		require.ErrorIs(t, <-waiter, context.Canceled)
		release()
		_, locked := s.reconciling.Load("busy")
		require.False(t, locked)
	})
}
