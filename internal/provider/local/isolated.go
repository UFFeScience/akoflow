package local

import (
	"context"
	"fmt"
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/provider"
)

func prepareLocalWorkspace(execution domain.ActivityExecutionContext) (string, error) {
	if !execution.Activity.Isolated() {
		return provider.PrepareArtifactRoot(execution.Activity, execution.Run.ID)
	}
	base := os.Getenv("AKOFLOW_LOCAL_WORKSPACE_ROOT")
	if base == "" {
		if os.Getenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME") != "" {
			return "", fmt.Errorf("isolated workspace volume requires a configured mount root")
		}
		base = filepath.Join(os.TempDir(), "akoflow", "workspace")
	}
	if !filepath.IsAbs(base) || strings.ContainsAny(base, ",\"\r\n") {
		return "", fmt.Errorf("invalid isolated workspace root")
	}
	root := filepath.Join(base, "runs", execution.Run.ID, execution.Activity.ID)
	if err := provider.ValidateIsolatedDocker(execution, root); err != nil {
		return "", err
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	dir, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	// A symlink to a sibling would still be inside base, so reject links
	// explicitly before Docker or the artifact observer sees this path.
	relative := ""
	for _, id := range []string{"runs", execution.Run.ID, execution.Activity.ID} {
		relative = filepath.Join(relative, id)
		if err := dir.Mkdir(relative, 0o700); err != nil && !os.IsExist(err) {
			return "", err
		}
		info, err := dir.Lstat(relative)
		if err != nil || !info.IsDir() {
			return "", fmt.Errorf("isolated workspace requires real directories")
		}
	}
	return root, nil
}

var volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func isolatedContainerArguments(ctx context.Context, args []string, cmd domain.ActivityCommand, root, volume, base string) ([]string, error) {
	mount := "type=bind,source=" + root + ",target=" + provider.IsolatedWorkdir + ",bind-recursive=disabled"
	if volume != "" {
		relative, err := filepath.Rel(base, root)
		if err != nil || !volumeName.MatchString(volume) || !filepath.IsLocal(relative) || relative == "." || base == "" {
			return nil, fmt.Errorf("invalid isolated workspace volume or subpath")
		}
		// Older Docker API versions can ignore unknown mount options. Never
		// retry by falling back to the shared workspace volume.
		out, err := exec.CommandContext(ctx, "docker", "version", "--format", "{{.Client.APIVersion}} {{.Server.APIVersion}}").Output()
		if err != nil || !supportsVolumeSubpath(string(out)) {
			return nil, fmt.Errorf("isolated workspace volumes require Docker API 1.45 or later on the client and server")
		}
		mount = "type=volume,source=" + volume + ",target=" + provider.IsolatedWorkdir + ",volume-nocopy,volume-subpath=" + filepath.ToSlash(relative)
	}
	user := fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	return provider.IsolatedDockerArguments(args, cmd, mount, user), nil
}

func supportsVolumeSubpath(versions string) bool {
	fields := strings.Fields(versions)
	return len(fields) == 2 && version.Compare("go"+fields[0], "go1.45") >= 0 && version.Compare("go"+fields[1], "go1.45") >= 0
}
