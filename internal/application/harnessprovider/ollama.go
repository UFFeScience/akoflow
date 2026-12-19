package harnessprovider

import "encoding/json"

// A revision must return exactly one replacement batch. Restrict its structure
// during local decoding, then apply the daemon's normal graph validation.
func ollamaFormat(prompt string) map[string]any {
	var s struct {
		Containers                     []string
		Feedback                       string
		PreviousProposal               []json.RawMessage
		Profile                        struct{ ID string }
		ActivitiesLeft, MaxPerTemplate int
	}
	if json.Unmarshal([]byte(prompt), &s) != nil || len(s.Containers) == 0 || s.Feedback == "" || len(s.PreviousProposal) == 0 || s.ActivitiesLeft < 1 {
		return map[string]any{"type": "json_object"}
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
	if maximum > 1 && s.MaxPerTemplate > 1 {
		fields["repeat"] = map[string]any{"type": "integer", "minimum": 1, "maximum": min(maximum, s.MaxPerTemplate)}
	}
	action := map[string]any{
		"type": "object", "additionalProperties": false, "properties": fields,
		"required": []string{"name", "image", "command", "dependsOn"},
	}
	decision := map[string]any{
		"type": "object", "additionalProperties": false,
		"required": []string{"reason", "actions", "done"},
		"properties": map[string]any{
			"reason":  map[string]any{"type": "string"},
			"actions": map[string]any{"type": "array", "items": action, "minItems": 1, "maxItems": maximum},
			"done":    map[string]any{"type": "boolean"},
		},
	}
	return map[string]any{
		"type":        "json_schema",
		"json_schema": map[string]any{"name": "harness_revision", "strict": true, "schema": decision},
	}
}
