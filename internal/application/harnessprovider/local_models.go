package harnessprovider

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Only parse the --model option. Examples from unrelated options (permissions,
// tool names, output formats) must never appear in the model selector.
func modelOption(help string) string {
	_, option, ok := strings.Cut(help, "--model ")
	if !ok {
		return ""
	}
	var lines []string
	for line := range strings.SplitSeq(option, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-") {
			break
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, " ")
}

var (
	localModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	quotedAlias  = regexp.MustCompile(`['"]([a-z][a-z0-9-]*)['"]`)
)

func (cli localAgent) availableModels(file executable) []string {
	ids := slices.Clone(cli.models)
	if file.modelHelp == "" {
		return ids
	}
	var candidates []string
	if cli.id == Codex {
		candidates = cachedCodexModels()
	} else {
		// Keep the previously supported aliases for saved runs, plus aliases
		// explicitly advertised by the local Claude Code installation.
		for _, match := range quotedAlias.FindAllStringSubmatch(file.modelHelp, -1) {
			candidates = append(candidates, match[1])
		}
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		seen[id] = true
	}
	for _, id := range candidates {
		if !seen[id] && localModelID.MatchString(id) {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids
}

// Read the local account's last advertised catalog offline. The bundled
// catalog may contain unavailable models. A missing cache keeps CLI default.
func cachedCodexModels() []string {
	base := os.Getenv("CODEX_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		base = filepath.Join(home, ".codex")
	}
	if !filepath.IsAbs(base) {
		return nil
	}
	const maxSize = 8 << 20
	cache := filepath.Join(base, "models_cache.json")
	info, err := os.Lstat(cache)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil
	}
	file, err := os.Open(cache)
	if err != nil {
		return nil
	}
	defer file.Close()
	var catalog struct {
		Models []struct {
			Slug       string `json:"slug"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil || len(data) > maxSize || json.Unmarshal(data, &catalog) != nil {
		return nil
	}
	var ids []string
	for _, model := range catalog.Models {
		if model.Visibility == "list" {
			ids = append(ids, model.Slug)
		}
	}
	return ids
}
