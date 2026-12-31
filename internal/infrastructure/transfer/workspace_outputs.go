package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/UFFeScience/akoflow/internal/domain"
)

// The same NUL-delimited list is used for local and remote producers. Do not
// pass paths through the shell or let rsync traverse an input directory.
func workspaceFileList(ctx context.Context, source domain.TransferEndpoint, plan domain.DataTransferPlan) (string, error) {
	if !plan.OutputsOnly {
		return "", nil
	}
	if len(plan.ExpectedWorkspaceEntries) == 0 {
		return "", fmt.Errorf("isolated transfers require an explicit, non-empty output set")
	}
	var files strings.Builder
	seen := map[string]bool{}
	for _, item := range plan.ExpectedWorkspaceEntries {
		if item.Path == "." || !fs.ValidPath(item.Path) || !filepath.IsLocal(item.Path) || strings.ContainsAny(item.Path, "\\\x00") || seen[item.Path] {
			return "", fmt.Errorf("invalid or duplicate output path %q", item.Path)
		}
		seen[item.Path] = true
		digest, ok := strings.CutPrefix(item.Digest, "sha256:")
		if decoded, err := hex.DecodeString(digest); !ok || err != nil || len(decoded) != sha256.Size || item.SizeBytes < 0 {
			return "", fmt.Errorf("invalid output checksum or size for %q", item.Path)
		}
		files.WriteString("./")
		files.WriteString(item.Path)
		files.WriteByte(0)
	}
	if err := rejectWorkspaceSymlinks(ctx, source); err != nil {
		return "", err
	}
	return files.String(), nil
}
