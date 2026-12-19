package workflow_engine_api_handler

import (
	_ "embed"
	"encoding/json"
	"net/http"
)

//go:embed activity_presets.json
var activityPresets []byte

// ListActivityPresets returns portable activities without pulling images or executing commands.
func (h *Handler) ListActivityPresets(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, json.RawMessage(activityPresets))
}
