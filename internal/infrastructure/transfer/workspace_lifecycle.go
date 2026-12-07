package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/domain"
)

type ActivityWorkspaceManager struct {
	Resolver interface {
		ResolveTransferEndpoint(context.Context, domain.TransferLocation) (domain.TransferEndpoint, error)
	}
	Kubernetes interface {
		RunWorkspaceScript(context.Context, domain.TransferEndpoint, string, io.Reader) ([]byte, error)
	}
}

func (m ActivityWorkspaceManager) Ensure(ctx context.Context, workspace domain.ActivityWorkspace) error {
	endpoint, path, err := m.endpoint(ctx, workspace)
	if err != nil {
		return err
	}
	marker := workspaceMarkerFor(workspace, path)
	if strings.HasPrefix(endpoint.URI, "file://") {
		if err := validateWorkspaceIdentity(workspace, path); err != nil {
			return err
		}
		if err := os.MkdirAll(path, 0o750); err != nil {
			return err
		}
		return os.WriteFile(marker, markerContents(workspace), 0o600)
	}
	if isKubernetesEndpoint(endpoint) {
		if m.Kubernetes == nil {
			return fmt.Errorf("Kubernetes workspace lifecycle runner is unavailable")
		}
		command := "set -eu; mkdir -p -- " + shell(path) + "; printf '%s\\n%s\\n%s\\n' " +
			shell(workspace.RunID) + " " + shell(workspace.ActivityID) + " " + shell(workspace.ID) +
			" > " + shell(marker) + "; chmod 600 -- " + shell(marker)
		_, err := m.Kubernetes.RunWorkspaceScript(ctx, endpoint, command, nil)
		return err
	}
	host, _, err := sshTarget(endpoint, "")
	if err != nil {
		return err
	}
	command := "set -eu; mkdir -p -- " + shell(path) + "; printf '%s\\n%s\\n%s\\n' " +
		shell(workspace.RunID) + " " + shell(workspace.ActivityID) + " " + shell(workspace.ID) +
		" > " + shell(marker) + "; chmod 600 -- " + shell(marker)
	output, err := runSSHCombinedOutput(ctx, endpoint, append(sshArgs(endpoint), host, command), nil)
	if err != nil {
		return fmt.Errorf("create remote workspace marker: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (m ActivityWorkspaceManager) Inspect(ctx context.Context, workspace domain.ActivityWorkspace) (domain.WorkspaceUsage, error) {
	endpoint, path, err := m.endpoint(ctx, workspace)
	if err != nil {
		return domain.WorkspaceUsage{}, err
	}
	if strings.HasPrefix(endpoint.URI, "file://") {
		return inspectLocalWorkspace(path)
	}
	if isKubernetesEndpoint(endpoint) {
		if m.Kubernetes == nil {
			return domain.WorkspaceUsage{}, fmt.Errorf("Kubernetes workspace lifecycle runner is unavailable")
		}
		command := "test -d " + shell(path) + " || exit 0; find " + shell(path) +
			" -type f ! -name .akoflow-owner -exec wc -c {} \\; | awk '{bytes += $1; files += 1} END {printf \"%d %d\\n\", files, bytes}'"
		output, err := m.Kubernetes.RunWorkspaceScript(ctx, endpoint, command, nil)
		return parseWorkspaceUsage(output, err)
	}
	host, _, err := sshTarget(endpoint, "")
	if err != nil {
		return domain.WorkspaceUsage{}, err
	}
	command := "test -d " + shell(path) + " || exit 0; find " + shell(path) +
		" -type f ! -name .akoflow-owner -exec wc -c {} \\; | awk '{bytes += $1; files += 1} END {printf \"%d %d\\n\", files, bytes}'"
	output, err := retrySSHRead(ctx, time.Second, func() ([]byte, error) {
		return runSSHStdout(ctx, endpoint, append(sshArgs(endpoint), host, command), nil)
	})
	if err != nil {
		return domain.WorkspaceUsage{}, fmt.Errorf("inspect remote workspace: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return parseWorkspaceUsage(output, err)
}

func parseWorkspaceUsage(output []byte, runErr error) (domain.WorkspaceUsage, error) {
	if runErr != nil {
		return domain.WorkspaceUsage{}, runErr
	}
	fields := strings.Fields(string(output))
	if len(fields) == 0 {
		return domain.WorkspaceUsage{}, nil
	}
	if len(fields) != 2 {
		return domain.WorkspaceUsage{}, fmt.Errorf("unexpected remote workspace usage %q", strings.TrimSpace(string(output)))
	}
	files, filesErr := strconv.ParseInt(fields[0], 10, 64)
	bytes, bytesErr := strconv.ParseInt(fields[1], 10, 64)
	if filesErr != nil || bytesErr != nil {
		return domain.WorkspaceUsage{}, fmt.Errorf("parse remote workspace usage %q", strings.TrimSpace(string(output)))
	}
	return domain.WorkspaceUsage{FileCount: files, SizeBytes: bytes}, nil
}

func (m ActivityWorkspaceManager) PruneInputs(ctx context.Context, workspace domain.ActivityWorkspace) (domain.WorkspaceReleaseResult, error) {
	endpoint, path, err := m.endpoint(ctx, workspace)
	if err != nil {
		return domain.WorkspaceReleaseResult{}, err
	}
	if strings.HasPrefix(endpoint.URI, "file://") {
		return pruneLocalWorkspaceInputs(workspace, path)
	}
	payload := workspacePrunePayload(workspace.Manifest.Inputs)
	command := workspacePruneCommand(path, workspace)
	if isKubernetesEndpoint(endpoint) {
		if m.Kubernetes == nil {
			return domain.WorkspaceReleaseResult{}, fmt.Errorf("Kubernetes workspace lifecycle runner is unavailable")
		}
		output, runErr := m.Kubernetes.RunWorkspaceScript(ctx, endpoint,
			command, strings.NewReader(payload))
		return decodeWorkspacePruneResult(output, runErr)
	}
	host, _, err := sshTarget(endpoint, "")
	if err != nil {
		return domain.WorkspaceReleaseResult{}, err
	}
	output, err := runSSHStdout(ctx, endpoint, append(sshArgs(endpoint), host, command), strings.NewReader(payload))
	if err != nil {
		return domain.WorkspaceReleaseResult{}, fmt.Errorf("prune remote workspace inputs: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return decodeWorkspacePruneResult(output, nil)
}

func decodeWorkspacePruneResult(output []byte, runErr error) (domain.WorkspaceReleaseResult, error) {
	if runErr != nil {
		return domain.WorkspaceReleaseResult{}, runErr
	}
	var result domain.WorkspaceReleaseResult
	if err := json.Unmarshal(output, &result); err != nil {
		return domain.WorkspaceReleaseResult{}, fmt.Errorf("decode workspace prune result %q: %w", strings.TrimSpace(string(output)), err)
	}
	return result, nil
}

func (m ActivityWorkspaceManager) Release(ctx context.Context, workspace domain.ActivityWorkspace) (domain.WorkspaceReleaseResult, error) {
	endpoint, path, err := m.endpoint(ctx, workspace)
	if err != nil {
		return domain.WorkspaceReleaseResult{}, err
	}
	usage, err := m.Inspect(ctx, workspace)
	if err != nil {
		return domain.WorkspaceReleaseResult{}, err
	}
	if strings.HasPrefix(endpoint.URI, "file://") {
		if err := releaseLocalWorkspace(workspace, path); err != nil {
			return domain.WorkspaceReleaseResult{}, err
		}
		return domain.WorkspaceReleaseResult{ReclaimedBytes: usage.SizeBytes}, nil
	}
	marker := workspaceMarkerFor(workspace, path)
	expected := strings.TrimSpace(string(markerContents(workspace)))
	removeCommand := workspaceRemovalCommand(workspace)
	command := "set -eu; if test ! -e " + shell(path) + "; then rm -f -- " + shell(marker) + "; exit 0; fi; " +
		"test ! -L " + shell(path) + "; canonical=$(realpath -- " + shell(path) + "); " +
		"test \"$canonical\" = " + shell(filepath.Clean(path)) + "; test -f " + shell(marker) + "; " +
		"test \"$(cat -- " + shell(marker) + ")\" = " + shell(expected) + "; " +
		removeCommand + " -rf --one-file-system -- \"$canonical\"; rm -f -- " + shell(marker)
	if isKubernetesEndpoint(endpoint) {
		if m.Kubernetes == nil {
			return domain.WorkspaceReleaseResult{}, fmt.Errorf("Kubernetes workspace lifecycle runner is unavailable")
		}
		kubernetesCommand := "set -eu; test -f " + shell(marker) + "; test \"$(cat -- " + shell(marker) + ")\" = " + shell(expected) + "; " +
			"for entry in " + shell(path) + "/* " + shell(path) + "/.[!.]* " + shell(path) + "/..?*; do " +
			"[ -e \"$entry\" ] || [ -L \"$entry\" ] || continue; rm -rf -- \"$entry\"; done"
		if _, err := m.Kubernetes.RunWorkspaceScript(ctx, endpoint, kubernetesCommand, nil); err != nil {
			return domain.WorkspaceReleaseResult{}, err
		}
		return domain.WorkspaceReleaseResult{ReclaimedBytes: usage.SizeBytes}, nil
	}
	host, _, err := sshTarget(endpoint, "")
	if err != nil {
		return domain.WorkspaceReleaseResult{}, err
	}
	output, err := runSSHCombinedOutput(ctx, endpoint, append(sshArgs(endpoint), host, command), nil)
	if err != nil {
		return domain.WorkspaceReleaseResult{}, fmt.Errorf("release remote workspace: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return domain.WorkspaceReleaseResult{ReclaimedBytes: usage.SizeBytes}, nil
}

func workspaceRemovalCommand(workspace domain.ActivityWorkspace) string {
	// Cloud Docker runs may produce root-owned bind-mounted files. Privilege is
	// limited to the canonical, ownership-validated activity directory above.
	if workspace.Driver == "cloud-ssh" {
		return "sudo -n rm"
	}
	return "rm"
}

func (m ActivityWorkspaceManager) endpoint(ctx context.Context, workspace domain.ActivityWorkspace) (domain.TransferEndpoint, string, error) {
	if err := validateWorkspaceIdentity(workspace, workspace.ExecutionPath); err != nil {
		return domain.TransferEndpoint{}, "", err
	}
	u := &url.URL{Scheme: "file", Path: workspace.ExecutionPath}
	parsedWorkspaceURI, parseErr := url.Parse(workspace.URI)
	if parseErr == nil && parsedWorkspaceURI.Scheme == "kubernetes" {
		u = parsedWorkspaceURI
	}
	cloudInstanceID := ""
	if parseErr == nil {
		cloudInstanceID = parsedWorkspaceURI.Query().Get("cloudInstanceId")
	}
	if workspace.ConnectionID != "" {
		query := u.Query()
		query.Set("connectionId", workspace.ConnectionID)
		u.RawQuery = query.Encode()
	}
	location := domain.TransferLocation{
		URI: u.String(), ResourceID: workspace.ResourceID, EnvironmentID: workspace.EnvironmentID,
		RuntimeID: workspace.RuntimeID, ConnectionID: workspace.ConnectionID,
		CloudInstanceID: cloudInstanceID,
	}
	if workspace.ConnectionID == "" {
		return domain.TransferEndpoint{URI: location.URI}, workspace.ExecutionPath, nil
	}
	if m.Resolver == nil {
		return domain.TransferEndpoint{}, "", fmt.Errorf("workspace endpoint resolver is unavailable")
	}
	endpoint, err := m.Resolver.ResolveTransferEndpoint(ctx, location)
	return endpoint, workspace.ExecutionPath, err
}

func validateWorkspaceIdentity(workspace domain.ActivityWorkspace, path string) error {
	if workspace.RunID == "" || workspace.ActivityID == "" || workspace.ID == "" {
		return fmt.Errorf("workspace identity is incomplete")
	}
	if strings.ContainsAny(workspace.RunID+workspace.ActivityID, "/\\") {
		return fmt.Errorf("workspace identity contains a path separator")
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) || clean == string(filepath.Separator) {
		return fmt.Errorf("workspace path %q is not a safe absolute path", path)
	}
	if workspace.Driver == "kubernetes-pvc" {
		u, err := url.Parse(workspace.URI)
		if err != nil || u.Scheme != "kubernetes" || u.Query().Get("runId") != workspace.RunID || u.Query().Get("activityId") != workspace.ActivityID {
			return fmt.Errorf("Kubernetes workspace identity does not match its endpoint")
		}
		return nil
	}
	want := filepath.Join(workspace.RunID, workspace.ActivityID)
	if !strings.HasSuffix(clean, string(filepath.Separator)+want) {
		return fmt.Errorf("workspace path %q does not end in run/activity identity", path)
	}
	return nil
}

func isKubernetesEndpoint(endpoint domain.TransferEndpoint) bool {
	u, err := url.Parse(endpoint.URI)
	return err == nil && u.Scheme == "kubernetes"
}

func workspaceMarker(path string) string { return filepath.Clean(path) + ".akoflow-owner" }

func workspaceMarkerFor(workspace domain.ActivityWorkspace, path string) string {
	if workspace.Driver == "kubernetes-pvc" {
		return filepath.Join(filepath.Clean(path), ".akoflow-owner")
	}
	return workspaceMarker(path)
}

func markerContents(workspace domain.ActivityWorkspace) []byte {
	return []byte(workspace.RunID + "\n" + workspace.ActivityID + "\n" + workspace.ID + "\n")
}

func inspectLocalWorkspace(path string) (domain.WorkspaceUsage, error) {
	usage := domain.WorkspaceUsage{}
	err := filepath.WalkDir(path, func(name string, entry os.DirEntry, walkErr error) error {
		if os.IsNotExist(walkErr) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.Type().IsRegular() && entry.Name() != ".akoflow-owner" {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			usage.FileCount++
			usage.SizeBytes += info.Size()
		}
		return nil
	})
	return usage, err
}

func releaseLocalWorkspace(workspace domain.ActivityWorkspace, path string) error {
	if err := validateWorkspaceIdentity(workspace, path); err != nil {
		return err
	}
	marker := workspaceMarkerFor(workspace, path)
	actual, err := os.ReadFile(marker)
	if os.IsNotExist(err) && os.IsNotExist(pathError(path)) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read workspace marker: %w", err)
	}
	if string(actual) != string(markerContents(workspace)) {
		return fmt.Errorf("workspace marker does not match persisted ownership")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return removeWorkspaceMarker(marker)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("workspace path is a symlink")
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return removeWorkspaceMarker(marker)
}

// Ownership has already been checked. Another releaser may remove the marker
// after that check; an absent marker is the intended terminal cleanup state.
func removeWorkspaceMarker(marker string) error {
	err := os.Remove(marker)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func pruneLocalWorkspaceInputs(workspace domain.ActivityWorkspace, path string) (domain.WorkspaceReleaseResult, error) {
	if err := validateWorkspaceIdentity(workspace, path); err != nil {
		return domain.WorkspaceReleaseResult{}, err
	}
	actual, err := os.ReadFile(workspaceMarkerFor(workspace, path))
	if err != nil {
		return domain.WorkspaceReleaseResult{}, fmt.Errorf("read workspace marker: %w", err)
	}
	if string(actual) != string(markerContents(workspace)) {
		return domain.WorkspaceReleaseResult{}, fmt.Errorf("workspace marker does not match persisted ownership")
	}
	result := domain.WorkspaceReleaseResult{}
	for _, entry := range workspace.Manifest.Inputs {
		file, err := safeWorkspaceEntry(path, entry.Path)
		if err != nil {
			return result, err
		}
		canonical, err := filepath.EvalSymlinks(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || canonical != file {
			result.PreservedFiles++
			continue
		}
		info, err := os.Lstat(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return result, err
		}
		if !info.Mode().IsRegular() || info.Size() != entry.SizeBytes {
			result.PreservedFiles++
			continue
		}
		digest, err := checksumFile(file)
		if err != nil {
			return result, err
		}
		if "sha256:"+digest != entry.Digest {
			result.PreservedFiles++
			continue
		}
		if err := os.Remove(file); err != nil {
			return result, err
		}
		result.RemovedFiles++
		result.ReclaimedBytes += info.Size()
	}
	removeEmptyWorkspaceDirectories(path)
	return result, nil
}

func safeWorkspaceEntry(root, relative string) (string, error) {
	if relative == "" || filepath.IsAbs(relative) {
		return "", fmt.Errorf("workspace entry %q is not relative", relative)
	}
	clean := filepath.Clean(filepath.FromSlash(relative))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("workspace entry %q escapes its root", relative)
	}
	return filepath.Join(root, clean), nil
}

func checksumFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := file.WriteTo(hash); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func removeEmptyWorkspaceDirectories(root string) {
	var directories []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.IsDir() && path != root {
			directories = append(directories, path)
		}
		return nil
	})
	for index := len(directories) - 1; index >= 0; index-- {
		_ = os.Remove(directories[index])
	}
}

func workspacePrunePayload(entries []domain.WorkspaceEntry) string {
	var payload strings.Builder
	for _, entry := range entries {
		encoded := base64.StdEncoding.EncodeToString([]byte(entry.Path))
		fmt.Fprintf(&payload, "%s|%d|%s\n", encoded, entry.SizeBytes, strings.TrimPrefix(entry.Digest, "sha256:"))
	}
	return payload.String()
}

func workspacePruneCommand(path string, workspace domain.ActivityWorkspace) string {
	marker := workspaceMarkerFor(workspace, path)
	expected := strings.TrimSpace(string(markerContents(workspace)))
	return "set -eu; test ! -L " + shell(path) + "; test \"$(realpath -- " + shell(path) + ")\" = " + shell(filepath.Clean(path)) + "; test -f " + shell(marker) + "; test \"$(cat -- " + shell(marker) + ")\" = " + shell(expected) + `; ` +
		`removed=0; preserved=0; reclaimed=0; while IFS='|' read -r encoded size digest; do ` +
		`relative=$(printf '%s' "$encoded" | base64 -d); case "$relative" in ''|/*|..|../*|*/../*) echo "unsafe workspace input: $relative" >&2; exit 65;; esac; ` +
		"target=" + shell(path) + `/"$relative"; [ -e "$target" ] || continue; ` +
		`test "$(realpath -- "$target")" = "$target" || { echo 'non-canonical workspace input' >&2; exit 65; }; ` +
		`if [ -L "$target" ] || [ ! -f "$target" ] || [ "$(wc -c < "$target")" -ne "$size" ]; then preserved=$((preserved+1)); continue; fi; ` +
		`actual=$(sha256sum "$target" | awk '{print $1}'); if [ "$actual" != "$digest" ]; then preserved=$((preserved+1)); continue; fi; ` +
		workspaceRemovalCommand(workspace) + ` -f -- "$target"; removed=$((removed+1)); reclaimed=$((reclaimed+size)); done; ` +
		`printf '{"reclaimedBytes":%s,"removedFiles":%s,"preservedFiles":%s}\n' "$reclaimed" "$removed" "$preserved"`
}

func pathError(path string) error {
	_, err := os.Lstat(path)
	return err
}

func (m ActivityWorkspaceManager) VerifyRecorded(ctx context.Context, workspace domain.ActivityWorkspace) error {
	if len(workspace.Manifest.Final) == 0 {
		return fmt.Errorf("recorded workspace manifest is empty")
	}
	endpoint, workspacePath, err := m.endpoint(ctx, workspace)
	if err != nil {
		return err
	}
	if strings.HasPrefix(endpoint.URI, "file://") {
		return inspectStagedWorkspace(workspacePath, make(map[string][32]byte), workspace.Manifest.Final)
	}
	stage, err := os.MkdirTemp("", "akoflow-recorded-inputs-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	destination := domain.TransferEndpoint{URI: (&url.URL{Scheme: "file", Path: stage}).String()}
	if _, err := syncDirectory(ctx, endpoint, destination, false); err != nil {
		return err
	}
	return inspectStagedWorkspace(stage, make(map[string][32]byte), workspace.Manifest.Final)
}
