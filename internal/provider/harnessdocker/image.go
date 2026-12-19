package harnessdocker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

//go:embed worker/main.go
var program []byte

// Build a scratch image from the embedded worker with the daemon's own
// toolchain. No registry credentials, base image or host bind mount required.
func image(ctx context.Context) (string, error) {
	target, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.Architecture}}").Output()
	if err != nil {
		return "", fmt.Errorf("the Harness needs Docker on the daemon: %w", err)
	}
	arch := strings.TrimSpace(string(target))
	switch arch {
	case "x86_64", "amd64":
		arch = "amd64"
	case "aarch64", "arm64":
		arch = "arm64"
	default:
		return "", fmt.Errorf("unsupported Docker architecture: %s", arch)
	}
	tag := fmt.Sprintf("akoflow/harness:%x-%s", sha256.Sum256(program), arch)
	if id, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", tag).Output(); err == nil {
		return strings.TrimSpace(string(id)), nil
	}
	archive, err := build(ctx, arch)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "docker", "image", "import", "-", tag)
	cmd.Stdin = archive
	id, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("install harness image: %w", err)
	}
	return strings.TrimSpace(string(id)), nil
}

func build(ctx context.Context, arch string) (*bytes.Buffer, error) {
	dir, err := os.MkdirTemp("", "akoflow-harness-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = os.WriteFile(filepath.Join(dir, "main.go"), program, 0600); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags=-s -w", "-o", "harness", "main.go")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch, "GOTOOLCHAIN=local")
	if err = cmd.Run(); err != nil {
		return nil, fmt.Errorf("build harness worker with the local Go toolchain: %w", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "harness"))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err = tw.WriteHeader(&tar.Header{Name: "harness", Mode: 0555, Size: int64(len(data))}); err != nil {
		return nil, err
	}
	if _, err = tw.Write(data); err != nil {
		return nil, err
	}
	return &buf, tw.Close()
}
