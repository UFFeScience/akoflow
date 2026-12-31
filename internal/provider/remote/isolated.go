package remote

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/UFFeScience/akoflow/internal/provider"
)

var workspaceOwner = regexp.MustCompile(`^[0-9]+:[0-9]+$`)

func (a *Adapter) prepareRemoteWorkspace(ctx context.Context, execution domain.ActivityExecutionContext) (string, string, error) {
	const base = "/akoflow/workspace/runs/"
	activity := execution.Activity
	if !activity.Isolated() {
		dir := strings.TrimSpace(activity.Command.WorkingDirectory)
		if dir == "" {
			dir = base + safeName(execution.Run.ID) + "/" + safeName(activity.ID)
		}
		_, err := a.executor.Run(ctx, "mkdir", []string{"-p", dir}, nil)
		return dir, "", err
	}
	dir := base + execution.Run.ID + "/" + activity.ID
	if err := provider.ValidateIsolatedDocker(execution, dir); err != nil {
		return "", "", err
	}
	// Reject parent links before creation and bind the container to the
	// account that owns the workspace, never to an arbitrary image user.
	const prepare = `set -eu
umask 077
for d in /akoflow /akoflow/workspace /akoflow/workspace/runs "$1" "$2"; do
  test ! -L "$d"
  test -d "$d" || mkdir -p "$d"
done
stat -c '%u:%g' "$2"`
	out, err := a.executor.Run(ctx, "sh", []string{"-c", prepare, "akoflow-workspace", base + execution.Run.ID, dir}, nil)
	if err != nil {
		return "", "", err
	}
	user := strings.TrimSpace(string(out))
	if !workspaceOwner.MatchString(user) {
		return "", "", fmt.Errorf("invalid isolated workspace owner")
	}
	return dir, user, nil
}
