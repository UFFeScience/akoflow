package harnessprovider

import (
	"encoding/json"
	"io"
)

func ollamaRepeatedTokens(body io.Reader) bool {
	var reply struct {
		Error struct{ Message string }
	}
	data, err := io.ReadAll(io.LimitReader(body, 4097))
	return err == nil && len(data) <= 4096 && json.Unmarshal(data, &reply) == nil &&
		reply.Error.Message == "prediction aborted, token repeat limit reached"
}

type ollamaBatch struct {
	IsolatedActivities             bool
	GoalLoop, CheckOnly            bool
	Operators                      bool
	Tools                          []struct{ Name string }
	Containers                     []string
	Profile                        struct{ ID string }
	ActivitiesLeft, MaxPerTemplate int
	History                        []json.RawMessage
	Correction                     string
}

// Use constrained decoding for revisions, repeated work and retries. Native
// admission still checks the expanded graph, shell syntax and image permissions.
func ollamaFormat(prompt string) map[string]any {
	var request struct {
		ollamaBatch
		Workflow         *ollamaBatch
		Feedback         string
		PreviousProposal []json.RawMessage
	}
	plain := map[string]any{"type": "json_object"}
	if json.Unmarshal([]byte(prompt), &request) != nil {
		return plain
	}
	s, revision := request.ollamaBatch, request.Workflow == nil
	if revision {
		if request.Feedback == "" || len(request.PreviousProposal) == 0 {
			return plain
		}
	} else {
		s = *request.Workflow
		if s.CheckOnly {
			return assessmentFormat()
		}
		if !s.GoalLoop && s.Correction == "" && (s.Profile.ID == "cautious" || s.MaxPerTemplate <= 1 || s.ActivitiesLeft <= 1) {
			return plain
		}
	}
	if len(s.Containers) == 0 || s.ActivitiesLeft < 1 || s.Operators {
		return plain
	}
	return s.schema(revision)
}

func assessmentFormat() map[string]any {
	return map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name": "harness_assessment", "strict": true,
			"schema": map[string]any{
				"type": "object", "additionalProperties": false,
				"required": []string{"reason", "done"},
				"properties": map[string]any{
					"reason": map[string]any{"type": "string"},
					"done":   map[string]any{"type": "boolean"},
				},
			},
		},
	}
}

func (s ollamaBatch) schema(revision bool) map[string]any {
	minimum := 1
	if !revision && (s.IsolatedActivities || !s.GoalLoop && len(s.History) > 0) {
		minimum = 0
	}
	maximum := s.ActivitiesLeft
	if s.Profile.ID == "cautious" {
		maximum = 1
	}
	fields := map[string]any{
		"name":      map[string]any{"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{0,62}$"},
		"image":     map[string]any{"type": "string", "enum": s.Containers},
		"command":   map[string]any{"type": "string"},
		"dependsOn": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	}
	required := []string{"name", "image", "command", "dependsOn"}
	if len(s.Tools) > 0 {
		names := make([]string, 0, len(s.Tools))
		for _, tool := range s.Tools {
			names = append(names, tool.Name)
		}
		fields["tool"] = map[string]any{"type": "string", "enum": names}
	}
	if maximum > 1 && s.MaxPerTemplate > 1 {
		fields["repeat"] = map[string]any{"type": "integer", "minimum": 1, "maximum": min(maximum, s.MaxPerTemplate)}
		if !revision {
			required = append(required, "repeat")
		}
	}
	action := map[string]any{
		"type": "object", "additionalProperties": false, "properties": fields,
		"required": required,
	}
	decision := map[string]any{
		"type": "object", "additionalProperties": false,
		"required": []string{"reason", "actions", "done"},
		"properties": map[string]any{
			"reason":  map[string]any{"type": "string"},
			"actions": map[string]any{"type": "array", "items": action, "minItems": minimum, "maxItems": maximum},
			"done":    map[string]any{"type": "boolean"},
		},
	}
	return map[string]any{
		"type":        "json_schema",
		"json_schema": map[string]any{"name": "harness_decision", "strict": true, "schema": decision},
	}
}
