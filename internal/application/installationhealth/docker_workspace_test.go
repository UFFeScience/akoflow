package installationhealth

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceProbeRequiresRootForNamedVolume(t *testing.T) {
	result := dockerWorkspace(context.Background(), "", "akoflow-workspaces")
	if result.Status != "unavailable" || !strings.Contains(result.NextAction, "AKOFLOW_LOCAL_WORKSPACE_ROOT") {
		t.Fatalf("unexpected workspace observation: %+v", result)
	}
}

func TestDockerWorkspaceMountVisibility(t *testing.T) {
	root := os.Getenv("AKOFLOW_TEST_MIRRORED_WORKSPACE")
	volume := os.Getenv("AKOFLOW_TEST_WORKSPACE_VOLUME")
	if root == "" || volume == "" {
		t.Skip("requires a workspace mounted at the same path in the test container and Docker host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, tc := range []struct{ root, volume, status string }{
		{filepath.Join(root, "bind"), "", "healthy"},
		{t.TempDir(), "", "unavailable"},
		{t.TempDir(), "akoflow-workspace-volume-does-not-exist", "unavailable"},
		{filepath.Join(root, "bind"), volume, "unavailable"},
		{"/tmp/akoflow-test-volume", volume, "healthy"},
	} {
		result := dockerWorkspace(ctx, tc.root, tc.volume)
		t.Logf("expected %s: %s (%s)", tc.status, result.Status, result.Detail)
		if result.Status != tc.status {
			t.Errorf("unexpected workspace observation: %+v", result)
		}
	}
}
