package execution

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

type FileRetention struct {
	Mode    string   `json:"mode"`
	Keep    []string `json:"keep,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

func (p FileRetention) Validate() error {
	switch p.Mode {
	case "all", "final":
		return nil
	case "custom":
		for _, patterns := range [][]string{p.Keep, p.Exclude} {
			for _, pattern := range patterns {
				if pattern == "" || strings.ContainsAny(pattern, "\\\x00\r\n") || !validWorkspacePattern(pattern) {
					return fmt.Errorf("invalid relative workspace pattern %q", pattern)
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("invalid file retention mode %q", p.Mode)
	}
}

func validWorkspacePattern(pattern string) bool {
	if path.IsAbs(pattern) || path.Clean(pattern) != pattern || pattern == "." || pattern == ".." || strings.HasPrefix(pattern, "../") {
		return false
	}
	_, err := path.Match(pattern, "")
	return err == nil
}

func (p FileRetention) Removes(name string) bool {
	for _, pattern := range p.Keep {
		if match, _ := path.Match(pattern, name); match {
			return false
		}
	}
	for _, pattern := range p.Exclude {
		if match, _ := path.Match(pattern, name); match {
			return true
		}
	}
	return len(p.Keep) > 0
}

type FileRetentionSettings struct {
	Workflow   *FileRetention           `json:"workflow"`
	Activities map[string]FileRetention `json:"activities"`
}

func (s FileRetentionSettings) Validate() error {
	if s.Workflow != nil {
		if err := s.Workflow.Validate(); err != nil {
			return err
		}
	}
	for id, policy := range s.Activities {
		if err := policy.Validate(); err != nil {
			return fmt.Errorf("file retention for %s: %w", id, err)
		}
	}
	return nil
}

func ParseFileRetention(value any) (*FileRetention, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var policy FileRetention
	if err := json.Unmarshal(body, &policy); err != nil {
		return nil, err
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &policy, nil
}

func ValidateFileRetentionMetadata(metadata map[string]any) error {
	for _, key := range []string{"fileRetention", "workflowFileRetention"} {
		if value, ok := metadata[key]; ok {
			if _, err := ParseFileRetention(value); err != nil {
				return err
			}
		}
	}
	return nil
}
