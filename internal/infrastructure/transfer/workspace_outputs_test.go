package transfer

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/stretchr/testify/require"
)

func directOutput(name, data string) domain.WorkspaceEntry {
	return domain.WorkspaceEntry{Path: name, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(data))), SizeBytes: int64(len(data))}
}

func outputPlan(source, destination string, outputs ...domain.WorkspaceEntry) domain.DataTransferPlan {
	return domain.DataTransferPlan{
		ID: "transfer", SyncWorkspace: true, ProducerActivityID: "parent", ConsumerActivityID: "consumer",
		Source: domain.TransferLocation{URI: workspaceURL(source)}, Destination: domain.TransferLocation{URI: workspaceURL(destination)},
		OutputsOnly: true, ExpectedWorkspaceEntries: outputs,
	}
}

func TestIsolatedRsyncPublishesOnlyVerifiedOutputs(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync not installed")
	}
	parent, other, dest := t.TempDir(), t.TempDir(), t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(parent, "nested"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "nested", "created data.csv"), []byte("own"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "nested", "raw.csv"), []byte("upstream"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "summary.txt"), []byte("modified"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "inherited"), []byte("hidden"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(other, "inherited"), []byte("independent"), 0600))
	plans := []domain.DataTransferPlan{
		outputPlan(parent, dest, directOutput("nested/created data.csv", "own"), directOutput("summary.txt", "modified")),
		outputPlan(other, dest, directOutput("inherited", "independent")),
	}
	plans[1].ID, plans[1].ProducerActivityID = "other", "sibling"
	runs, err := (WorkspaceRsync{Resolver: workspaceEndpointResolver{}}).Sync(t.Context(), plans)
	require.NoError(t, err)
	require.Len(t, runs, 2)
	require.Contains(t, runs[0].Route.Reason, "outputs only")
	for name, expected := range map[string]string{"nested/created data.csv": "own", "summary.txt": "modified", "inherited": "independent"} {
		content, err := os.ReadFile(filepath.Join(dest, name))
		require.NoError(t, err)
		require.Equal(t, expected, string(content))
	}
	require.NoFileExists(t, filepath.Join(dest, "nested", "raw.csv"))
}

func TestIsolatedRsyncRejectsInvalidSelectionsBeforePublishing(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync not installed")
	}
	parent, dest := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(parent, "result"), []byte("correct"), 0600))
	real := directOutput("result", "correct")
	s := WorkspaceRsync{Resolver: workspaceEndpointResolver{}}
	for name, outputs := range map[string][]domain.WorkspaceEntry{
		"empty": nil, "duplicate": {real, real}, "bad-digest": {{Path: "result"}},
		"tampered": {directOutput("result", "wrong")}, "missing": {directOutput("missing", "wrong")},
		"traversal": {directOutput("../other", "")}, "absolute": {directOutput("/other", "")},
		"separator": {directOutput("other\x00result", "")}, "directory": {directOutput(".", "")},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := s.Sync(t.Context(), []domain.DataTransferPlan{outputPlan(parent, dest, outputs...)})
			require.Error(t, err)
			entries, err := os.ReadDir(dest)
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
	require.NoError(t, os.Symlink(parent, filepath.Join(parent, "link")))
	_, err := s.Sync(t.Context(), []domain.DataTransferPlan{outputPlan(parent, dest, directOutput("link/result", "correct"))})
	require.ErrorContains(t, err, "symlink")
}

func TestIsolatedRsyncDisablesDirectPathsAndRecursion(t *testing.T) {
	plan := outputPlan("", "", directOutput("selected", ""))
	plan.Destination.URI = "ssh://lab/path/to/target"
	plan.Source.URI = "ssh://lab/path/to/source"
	s := WorkspaceRsync{Resolver: directWorkspaceEndpointResolver{}}
	_, _, direct, err := s.directRemoteEndpoints(t.Context(), []domain.DataTransferPlan{plan})
	require.NoError(t, err)
	require.False(t, direct)
	args, err := directoryRsyncArgs(domain.TransferEndpoint{URI: plan.Source.URI}, domain.TransferEndpoint{URI: workspaceURL(t.TempDir())}, true)
	require.NoError(t, err)
	require.Contains(t, args, "--files-from=-")
	require.Contains(t, args, "--from0")
	require.Contains(t, args, "--secluded-args")
	require.NotContains(t, args, "-r")
	require.NotContains(t, strings.Join(args, " "), "selected")
}
