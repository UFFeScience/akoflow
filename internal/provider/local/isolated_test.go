package local

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func isolatedExecution() domain.ActivityExecutionContext {
	return domain.ActivityExecutionContext{
		Run: domain.ExecutionRun{ID: "run-" + uuid.NewString()},
		Activity: domain.Activity{
			ID: "consumer", Metadata: map[string]any{"isolatedActivity": true},
			Command: domain.ActivityCommand{
				Image: "alpine:3.20", Entrypoint: "sh", Environment: map[string]string{"AKOFLOW_HARNESS_OCCURRENCE": "2"},
				Arguments: []string{"-ec", `test "$PWD" = /workspace
test "$AKOFLOW_HARNESS_OCCURRENCE" = 2
test ! -e /sys/class/net/eth0
test ! -e /var/run/docker.sock
test ! -e /workspace/runs
test ! -e ../other
test -z "$AKOFLOW_TEST_SECRET"
test "$(cat input)" = approved
echo passed > output`},
			},
		},
	}
}

func TestIsolatedWorkspaceRejectsUntrustedPathsAndNativeFallback(t *testing.T) {
	base := t.TempDir()
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_ROOT", base)
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME", "")
	for _, modify := range []func(*domain.ActivityExecutionContext){
		func(e *domain.ActivityExecutionContext) { e.Activity.ID = "../sibling" },
		func(e *domain.ActivityExecutionContext) { e.Run.ID = "invalid/path" },
		func(e *domain.ActivityExecutionContext) { e.Activity.Command.Image = "" },
		func(e *domain.ActivityExecutionContext) { e.Activity.Command.Image = "--option" },
		func(e *domain.ActivityExecutionContext) { e.Activity.Command.WorkingDirectory = base },
		func(e *domain.ActivityExecutionContext) { e.Activity.Metadata["artifactObservationRoot"] = base },
		func(e *domain.ActivityExecutionContext) { e.Activity.Metadata["workspaceSeedPath"] = "/data" },
		func(e *domain.ActivityExecutionContext) { e.Activity.Command.Environment["TOKEN"] = "private" },
		func(e *domain.ActivityExecutionContext) {
			e.Activity.Command.Environment["AKOFLOW_HARNESS_OCCURRENCE"] = "bad"
		},
		func(e *domain.ActivityExecutionContext) {
			e.Activity.Command.Executable = &domain.ExecutableReference{
				Source: domain.ExecutableSource{Type: domain.ExecutableSourceOCI, Reference: "other:1"},
			}
		},
		func(e *domain.ActivityExecutionContext) {
			e.Activity.Command.Executable = e.Activity.Command.EffectiveExecutable()
			e.Activity.Command.Executable.Source.CredentialRef = "registry"
		},
		func(e *domain.ActivityExecutionContext) {
			e.Activity.Command.Executable = e.Activity.Command.EffectiveExecutable()
			e.Activity.Command.Executable.Source.Path = "/data"
		},
	} {
		e := isolatedExecution()
		modify(&e)
		_, err := prepareLocalWorkspace(e)
		require.Error(t, err)
	}
	require.NoDirExists(t, filepath.Join(base, "runs"))
	e := isolatedExecution()
	require.NoError(t, os.MkdirAll(filepath.Join(base, "other"), 0o700))
	require.NoError(t, os.Symlink("other", filepath.Join(base, "runs")))
	_, err := prepareLocalWorkspace(e)
	require.Error(t, err)
	require.NoDirExists(t, filepath.Join(base, "other", e.Run.ID))
}

func TestIsolatedWorkspaceMountPolicy(t *testing.T) {
	for _, versions := range []string{"", "invalid", "1.45", "1.50 1.44", "1.44 1.47"} {
		require.False(t, supportsVolumeSubpath(versions))
	}
	require.True(t, supportsVolumeSubpath("1.45 1.45"))
	e := isolatedExecution()
	base := t.TempDir()
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_ROOT", base)
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME", "")
	root, err := prepareLocalWorkspace(e)
	require.NoError(t, err)
	args, err := localContainerArguments(t.Context(), []string{"run"}, e.Activity, root, e.Activity.Command.Image)
	require.NoError(t, err)
	for _, required := range []string{
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--network=none", "--user", "--entrypoint",
		"type=bind,source=" + root + ",target=/workspace,bind-recursive=disabled",
		"HTTP_PROXY=", "https_proxy=", "AKOFLOW_HARNESS_OCCURRENCE=2",
	} {
		require.Contains(t, args, required)
	}
	require.Equal(t, "sh", args[slices.Index(args, "--entrypoint")+1])
	require.NotContains(t, args, root)
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME", "workspaces,invalid")
	_, err = localContainerArguments(t.Context(), nil, e.Activity, root, e.Activity.Command.Image)
	require.Error(t, err)
}

func TestIsolatedDockerBindMount(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") != "alpine:3.20" || os.Getenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME") != "" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE=alpine:3.20 on the Docker host")
	}
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("AKOFLOW_TEST_SECRET", "daemon-only")
	e := isolatedExecution()
	root, err := prepareLocalWorkspace(e)
	require.NoError(t, err)
	e.Activity.Command.WorkingDirectory = root
	require.NoError(t, os.WriteFile(filepath.Join(root, "input"), []byte("approved"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "..", "other"), 0o700))
	adapter := New()
	handle, err := adapter.Start(t.Context(), e)
	require.NoError(t, err)
	defer adapter.Release(t.Context(), handle)
	require.Equal(t, true, handle.Metadata["isolatedActivity"])
	require.Eventually(t, func() bool {
		handle, err = adapter.Inspect(t.Context(), handle)
		return err != nil || handle.Status != domain.HandleRunning
	}, 10*time.Second, 100*time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, domain.HandleCompleted, handle.Status, handle.Log)
	result, err := os.ReadFile(filepath.Join(root, "output"))
	require.NoError(t, err)
	require.Equal(t, "passed\n", string(result))
}

func TestIsolatedDockerVolumeMount(t *testing.T) {
	if os.Getenv("AKOFLOW_TEST_HARNESS_IMAGE") != "alpine:3.20" {
		t.Skip("set AKOFLOW_TEST_HARNESS_IMAGE=alpine:3.20 for the Docker volume test")
	}
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "docker", args...).CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	volume := "akoflow-isolation-test-" + uuid.NewString()
	require.Equal(t, volume, docker("volume", "create", volume))
	defer docker("volume", "rm", volume)
	e := isolatedExecution()
	base := t.TempDir()
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME", volume)
	t.Setenv("AKOFLOW_LOCAL_WORKSPACE_ROOT", base)
	root, err := prepareLocalWorkspace(e)
	require.NoError(t, err)
	dir := "/seed/runs/" + e.Run.ID
	docker("run", "--rm", "--network=none", "--pull=never", "--mount", "type=volume,source="+volume+",target=/seed",
		e.Activity.Command.Image, "sh", "-ec", `mkdir -p "$1/consumer" "$1/other"; echo approved > "$1/consumer/input"; chown -R "$2" "$1"`,
		"setup", dir, fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()))
	args, err := localContainerArguments(t.Context(), []string{"run", "--rm", "--pull=never"}, e.Activity, root, e.Activity.Command.Image)
	require.NoError(t, err)
	require.Contains(t, args, "type=volume,source="+volume+",target=/workspace,volume-nocopy,volume-subpath=runs/"+e.Run.ID+"/consumer")
	docker(args...)
	require.Equal(t, "passed", docker("run", "--rm", "--network=none", "--pull=never", "--mount",
		"type=volume,source="+volume+",target=/seed", e.Activity.Command.Image, "cat", dir+"/consumer/output"))
}
