package provider

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/UFFeScience/akoflow/internal/domain"
	"github.com/google/go-containerregistry/pkg/name"
)

var workspaceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// ValidateIsolatedDocker enforces the same restrictions on a saved workflow
// replayed independently from the Harness.
func ValidateIsolatedDocker(execution domain.ActivityExecutionContext, workspace string) error {
	a := execution.Activity
	if !workspaceID.MatchString(execution.Run.ID) || !workspaceID.MatchString(a.ID) {
		return fmt.Errorf("invalid isolated workspace identity")
	}
	cmd := a.Command
	image := cmd.Image
	exe := cmd.EffectiveExecutable()
	if exe == nil || exe.Source.Type != domain.ExecutableSourceOCI || exe.Source.Reference != image ||
		exe.Source.CredentialRef != "" || exe.Source.Path != "" || exe.Source.URI != "" ||
		image == "" || strings.HasPrefix(image, "-") {
		return fmt.Errorf("an isolated activity requires its declared OCI image")
	}
	if _, err := name.ParseReference(image); err != nil {
		return fmt.Errorf("invalid isolated OCI image")
	}
	if cmd.Entrypoint == "" || cmd.WorkingDirectory != "" && cmd.WorkingDirectory != workspace {
		return fmt.Errorf("an isolated activity requires an entrypoint and its own workspace")
	}
	for _, key := range []string{"workspaceSeedPath", "artifactObservationRoot", "mountPath", "storage"} {
		if value := a.Metadata[key]; value != nil && value != "" {
			return fmt.Errorf("isolated activities do not accept %s", key)
		}
	}
	for key, value := range cmd.Environment {
		n, err := strconv.Atoi(value)
		if key != "AKOFLOW_HARNESS_OCCURRENCE" || err != nil || n < 1 || n > 100 {
			return fmt.Errorf("isolated activities only accept the workflow occurrence number")
		}
	}
	return nil
}

const IsolatedWorkdir = "/workspace"

// IsolatedDockerArguments hides host paths from the process and runs the
// authored command directly, independently of the image entrypoint.
func IsolatedDockerArguments(args []string, cmd domain.ActivityCommand, mount, user string) []string {
	args = append(args, "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--pids-limit=256", "--user", user, "--mount", mount, "--workdir", IsolatedWorkdir,
		"--env", "HOME=/tmp", "--entrypoint", cmd.Entrypoint)
	// Docker can add proxy credentials from the CLI user's configuration.
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "FTP_PROXY", "ALL_PROXY", "NO_PROXY"} {
		args = append(args, "--env", key+"=", "--env", strings.ToLower(key)+"=")
	}
	if value := cmd.Environment["AKOFLOW_HARNESS_OCCURRENCE"]; value != "" {
		args = append(args, "--env", "AKOFLOW_HARNESS_OCCURRENCE="+value)
	}
	args = append(args, cmd.Image)
	return append(args, cmd.Arguments...)
}
