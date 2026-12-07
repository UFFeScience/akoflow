package execution

import (
	"context"
	"github.com/UFFeScience/akoflow/internal/application/ports"
	domainexecution "github.com/UFFeScience/akoflow/internal/domain/execution"
	"net/url"
	"testing"

	"github.com/UFFeScience/akoflow/internal/domain"
)

func TestBindWorkspaceAllocationPersistsConcreteCloudInstance(t *testing.T) {
	workspace := &domain.ActivityWorkspace{
		URI:       "ssh://cloud-connection/akoflow/workspace/runs/run-1/activity-1",
		RuntimeID: "planned-runtime", ConnectionID: "planned-connection",
	}
	allocation := domain.RuntimeAllocation{
		RuntimeID: "cloud-runtime", ConnectionID: "cloud-connection", CloudInstanceID: "instance-1",
	}
	if err := bindWorkspaceAllocation(workspace, allocation); err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(workspace.URI)
	if err != nil {
		t.Fatal(err)
	}
	if workspace.RuntimeID != "cloud-runtime" || workspace.ConnectionID != "cloud-connection" || parsed.Query().Get("cloudInstanceId") != "instance-1" {
		t.Fatalf("workspace was not bound to allocation: %+v", workspace)
	}
}

func TestApplyArtifactManifestClassifiesWorkspaceSnapshots(t *testing.T) {
	workspace := &domain.ActivityWorkspace{}
	manifest := &domain.ArtifactManifest{
		InitialSnapshot: []domain.ArtifactSnapshotEntry{
			{Path: "unchanged.fits", SizeBytes: 10, Checksum: "sha256:same"},
			{Path: "modified.fits", SizeBytes: 20, Checksum: "sha256:old"},
			{Path: "removed.fits", SizeBytes: 30, Checksum: "sha256:removed"},
		},
		FinalSnapshot: []domain.ArtifactSnapshotEntry{
			{Path: "unchanged.fits", SizeBytes: 10, Checksum: "sha256:same"},
			{Path: "modified.fits", SizeBytes: 21, Checksum: "sha256:new"},
			{Path: "created.fits", SizeBytes: 40, Checksum: "sha256:created"},
		},
		Summary: domain.ArtifactSummary{FinalFiles: 3, OutputBytes: 61},
	}
	applyArtifactManifest(workspace, manifest)
	if len(workspace.Manifest.Initial) != 3 || len(workspace.Manifest.Final) != 3 ||
		len(workspace.Manifest.Inputs) != 1 || workspace.Manifest.Inputs[0].Path != "unchanged.fits" ||
		len(workspace.Manifest.Outputs) != 2 || len(workspace.Manifest.Removed) != 1 {
		t.Fatalf("workspace manifest=%+v", workspace.Manifest)
	}
	if workspace.InputBytes != 10 || workspace.OutputBytes != 61 || workspace.FileCount != 3 {
		t.Fatalf("workspace counters=%+v", workspace)
	}
}

func TestApplyArtifactManifestPreservesIdenticalReplacedOutput(t *testing.T) {
	entries := []domain.ArtifactSnapshotEntry{
		{Path: "input.csv", SizeBytes: 10, Checksum: "sha256:input"},
		{Path: "result.csv", SizeBytes: 20, Checksum: "sha256:result"},
	}
	manifest := &domain.ArtifactManifest{
		InitialSnapshot: entries,
		FinalSnapshot:   entries,
		Files: []domain.ArtifactObservation{
			{Path: "result.csv", Change: domain.ArtifactModified, SizeBytes: 20, Checksum: "sha256:result"},
		},
		Summary: domain.ArtifactSummary{FinalFiles: 2, OutputBytes: 20},
	}
	workspace := &domain.ActivityWorkspace{}
	applyArtifactManifest(workspace, manifest)
	if len(workspace.Manifest.Outputs) != 1 || workspace.Manifest.Outputs[0].Path != "result.csv" ||
		len(workspace.Manifest.Inputs) != 1 || workspace.Manifest.Inputs[0].Path != "input.csv" {
		t.Fatalf("workspace manifest=%+v", workspace.Manifest)
	}
	if workspace.InputBytes != 10 || workspace.OutputBytes != 20 {
		t.Fatalf("workspace byte counters=%+v", workspace)
	}
}

type retentionWorkspaceStore struct {
	ports.ExecutionStore
	ports.WorkspaceStore
	workspace domain.ActivityWorkspace
	leases    []domain.WorkspaceLease
}

func (s *retentionWorkspaceStore) FindWorkspace(context.Context, string) (*domain.ActivityWorkspace, error) {
	return &s.workspace, nil
}

func (s *retentionWorkspaceStore) ListWorkspaceLeases(context.Context, string) ([]domain.WorkspaceLease, error) {
	return s.leases, nil
}

func (s *retentionWorkspaceStore) SaveWorkspace(_ context.Context, value domain.ActivityWorkspace) error {
	s.workspace = value
	return nil
}

type retentionWorkspaceManager struct {
	WorkspaceManager
	pruned []domain.WorkspaceEntry
}

func (m *retentionWorkspaceManager) PruneInputs(_ context.Context, workspace domain.ActivityWorkspace) (domain.WorkspaceReleaseResult, error) {
	m.pruned = append(m.pruned, workspace.Manifest.Inputs...)
	return domain.WorkspaceReleaseResult{}, nil
}

func (*retentionWorkspaceManager) Inspect(context.Context, domain.ActivityWorkspace) (domain.WorkspaceUsage, error) {
	return domain.WorkspaceUsage{}, nil
}

func TestCustomRetentionWaitsForInputsAndPreservesExplicitKeep(t *testing.T) {
	store := &retentionWorkspaceStore{
		workspace: domain.ActivityWorkspace{State: domain.WorkspaceSealed, Manifest: domain.WorkspaceManifest{
			FileRetention: &domainexecution.FileRetention{Mode: "custom", Keep: []string{"results.csv"}, Exclude: []string{"*.csv"}},
			Final: []domain.WorkspaceEntry{
				{Path: "results.csv", Digest: "sha256:results"},
				{Path: "intermediate.csv", Digest: "sha256:intermediate"},
				{Path: "unverified.csv"},
			},
		}},
		leases: []domain.WorkspaceLease{{}},
	}
	manager := &retentionWorkspaceManager{}
	supervisor := &Supervisor{executions: store, config: Config{Workspaces: manager}}
	if err := supervisor.reconcileWorkspace(context.Background(), "workspace"); err != nil || len(manager.pruned) > 0 {
		t.Fatalf("files changed while a lease was active: %v, %+v", err, manager.pruned)
	}
	store.leases[0].Released = true
	if err := supervisor.reconcileWorkspace(context.Background(), "workspace"); err != nil {
		t.Fatal(err)
	}
	if len(manager.pruned) != 1 || manager.pruned[0].Path != "intermediate.csv" {
		t.Fatalf("unexpected prune targets: %+v", manager.pruned)
	}
}
