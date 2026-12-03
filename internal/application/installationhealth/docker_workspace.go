package installationhealth

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const workspaceMountAction = "Set AKOFLOW_LOCAL_WORKSPACE_ROOT and AKOFLOW_LOCAL_WORKSPACE_VOLUME, " +
	"and mount that named Docker volume at the workspace root in the daemon container. " +
	"Alternatively, use a bind mount with the same workspace path on the Docker host."

func DockerWorkspace(ctx context.Context) Observation {
	return dockerWorkspace(ctx, os.Getenv("AKOFLOW_LOCAL_WORKSPACE_ROOT"), os.Getenv("AKOFLOW_LOCAL_WORKSPACE_VOLUME"))
}

func dockerWorkspace(ctx context.Context, root, volume string) Observation {
	unavailable := func(detail string) Observation {
		return Observation{Status: "unavailable", Detail: detail, NextAction: workspaceMountAction}
	}
	if volume != "" && root == "" {
		return unavailable("A Docker workspace volume is configured without a workspace root.")
	}
	if root == "" {
		root = filepath.Join(os.TempDir(), "akoflow", "workspace")
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) == "/" || strings.ContainsAny(root+volume, ",\r\n") {
		return unavailable("The Docker workspace mount configuration is invalid.")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return Observation{Status: "unknown", Detail: "The Docker CLI is unavailable; the workspace mount was not verified."}
	}
	if volume != "" && exec.CommandContext(ctx, "docker", "volume", "inspect", volume).Run() != nil {
		return unavailable("Docker could not inspect the configured workspace volume.")
	}
	image := workspaceProbeImage(ctx)
	if image == "" {
		return Observation{Status: "unknown", Detail: "No local probe image is available; Docker workspace access was not verified.", NextAction: workspaceMountAction}
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return unavailable("The daemon could not initialize the local workspace root.")
	}
	marker, err := os.CreateTemp(root, ".akoflow-workspace-check-")
	if err != nil {
		return unavailable("The daemon could not write to the local workspace root.")
	}
	defer os.Remove(marker.Name())
	if err := marker.Close(); err != nil {
		return unavailable("The daemon could not close its workspace probe file.")
	}
	mount := "type=bind,source=" + root
	if volume != "" {
		mount = "type=volume,source=" + volume
	}
	probePath := "/akoflow-probe/" + filepath.Base(marker.Name())
	args := []string{"run", "--rm", "--pull=never", "--network=none", "--read-only", "--mount", mount + ",target=/akoflow-probe,readonly", "--entrypoint", "/bin/sh", image, "-c", "test -f \"$1\"", "workspace-check", probePath}
	if err := exec.CommandContext(ctx, "docker", args...).Run(); err != nil {
		return unavailable("Docker could not access the same workspace root as the AkôFlow daemon.")
	}
	return Observation{Status: "healthy", Detail: "Docker could access a file created by the AkôFlow daemon in its workspace."}
}

func workspaceProbeImage(ctx context.Context) string {
	for _, image := range []string{"busybox:1.36", "alpine:3.22"} {
		if exec.CommandContext(ctx, "docker", "image", "inspect", image).Run() == nil {
			return image
		}
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		output, err := exec.CommandContext(ctx, "docker", "container", "inspect", "--format", "{{.Image}}", host).Output()
		if image := strings.TrimSpace(string(output)); err == nil && strings.HasPrefix(image, "sha256:") {
			return image
		}
	}
	return ""
}
