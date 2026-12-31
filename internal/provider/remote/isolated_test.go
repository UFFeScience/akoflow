package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/provider"
	"github.com/stretchr/testify/require"
)

func isolatedRemoteExecution() domain.ActivityExecutionContext {
	e := executionFixture()
	e.Run.ID = "run"
	e.Activity.ID = "consumer"
	e.Activity.Command.Environment = nil
	e.Activity.Metadata = map[string]any{"isolatedActivity": true}
	return e
}

func TestIsolatedRemoteDockerWorkspace(t *testing.T) {
	executor := &commandExecutorStub{responses: [][]byte{[]byte("1001:1002\n"), []byte("[]"), []byte("container-id\n")}}
	adapter := &Adapter{executor: executor}
	e := isolatedRemoteExecution()
	const workspace = "/akoflow/workspace/runs/run/consumer"
	e.Activity.Command.WorkingDirectory = workspace
	handle, err := adapter.Start(t.Context(), e)
	require.NoError(t, err)
	require.Equal(t, true, handle.Metadata["isolatedActivity"])
	require.Equal(t, workspace, handle.Metadata["artifactObservationRoot"])
	require.GreaterOrEqual(t, len(executor.calls), 3)
	prepare, snapshot, docker := executor.calls[0], executor.calls[1], executor.calls[2]
	require.Equal(t, "sh", prepare.name)
	require.Contains(t, prepare.args, workspace)
	require.Equal(t, "python3", snapshot.name)
	require.Equal(t, []string{workspace, "true"}, snapshot.args[len(snapshot.args)-2:])
	require.Equal(t, "docker", docker.name)
	for _, arg := range []string{
		"--user", "1001:1002", "--cap-drop=ALL", "--network=none", "--security-opt=no-new-privileges",
		"--mount", "type=bind,source=" + workspace + ",target=/workspace,bind-recursive=disabled",
		"--workdir", "/workspace", "--cpus", "2.5", "--memory", "1024", "--entrypoint", "sh",
	} {
		require.Contains(t, docker.args, arg)
	}
	require.NotContains(t, docker.args, "--volume")
	require.NotContains(t, docker.args, workspace)
	require.Equal(t, []string{"ubuntu:latest", "-c", "echo ok"}, docker.args[len(docker.args)-3:])
}

func TestIsolatedRemoteDockerRejectsHostInputs(t *testing.T) {
	executor := &commandExecutorStub{}
	adapter := &Adapter{executor: executor}
	for _, modify := range []func(*domain.Activity){
		func(a *domain.Activity) { a.ID = "../sibling" },
		func(a *domain.Activity) { a.Command.WorkingDirectory = "/tmp" },
		func(a *domain.Activity) { a.Metadata["workspaceSeedPath"] = "/data" },
		func(a *domain.Activity) { a.Command.Environment = map[string]string{"TOKEN": "value"} },
	} {
		e := isolatedRemoteExecution()
		modify(&e.Activity)
		_, err := adapter.Start(t.Context(), e)
		require.Error(t, err)
		require.Empty(t, executor.calls)
	}
	executor.responses = [][]byte{[]byte("unknown")}
	_, err := adapter.Start(t.Context(), isolatedRemoteExecution())
	require.ErrorContains(t, err, "workspace owner")
	require.Len(t, executor.calls, 1)
}

func TestIsolatedRemoteSnapshotSkipsLinksOutsideWorkspace(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("remote artifact collector requires python3")
	}
	sibling, own := t.TempDir(), t.TempDir()
	siblingOutput := filepath.Join(sibling, "private")
	require.NoError(t, os.WriteFile(siblingOutput, []byte("private"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(own, "result"), []byte("result"), 0o600))
	require.NoError(t, os.Symlink(siblingOutput, filepath.Join(own, "link")))
	require.NoError(t, os.Symlink(sibling, filepath.Join(own, "folder")))
	adapter := &Adapter{executor: provider.OSCommandExecutor{}}
	files, _, err := adapter.workspaceSnapshot(t.Context(), own, true)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "result", files[0].Path)
}
