package token

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Manager persists bearer tokens outside the control-plane database.
// Each consumer uses a separate private directory.
type Manager struct{ directory string }

func New(directory string) *Manager { return &Manager{directory: directory} }

func (m *Manager) path(id string) (string, error) {
	id = strings.TrimSpace(id)
	if !validID.MatchString(id) {
		return "", fmt.Errorf("credential id must contain lowercase letters, numbers, or hyphens")
	}
	return filepath.Join(m.directory, id+".token"), nil
}

func (m *Manager) Save(id, value string) (string, error) {
	path, err := m.path(id)
	if err != nil {
		return "", err
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("token is required")
	}
	if err := os.MkdirAll(m.directory, 0o700); err != nil {
		return "", fmt.Errorf("create credential directory: %w", err)
	}
	// Rotate atomically so a concurrent request reads either the previous
	// credential or its replacement, never a truncated key.
	file, err := os.CreateTemp(m.directory, ".token-*")
	if err != nil {
		return "", fmt.Errorf("create temporary token: %w", err)
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(value + "\n")
	closeErr := file.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return "", fmt.Errorf("save token: %w", err)
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return "", fmt.Errorf("replace token: %w", err)
	}
	return "file:" + path, nil
}

// Load is for server-side clients only. Never serialize the result in an API response.
func (m *Manager) Load(id string) (string, error) {
	path, err := m.path(id)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func (m *Manager) Delete(id string) error {
	path, err := m.path(id)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
