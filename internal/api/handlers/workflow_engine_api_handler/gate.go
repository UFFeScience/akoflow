package workflow_engine_api_handler

import (
	"context"
	"fmt"
	apirequests "github.com/UFFeScience/akoflow/internal/api/requests"
	"net/http"
	"time"
)

func (h *Handler) ReleaseExecutionActivity(w http.ResponseWriter, r *http.Request) {
	if h.readOnly {
		writeError(w, http.StatusForbidden, fmt.Errorf("read-only instances cannot release activities"))
		return
	}
	store, ok := h.executions.(interface {
		GateFields(context.Context, string, string) (string, error)
		ReleaseGate(context.Context, string, string, time.Time, ...string) error
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("gate store unavailable"))
		return
	}
	run, id := r.PathValue("runId"), r.PathValue("activityId")
	schema, err := store.GateFields(r.Context(), run, id)
	if err != nil {
		writeError(w, http.StatusConflict, fmt.Errorf("activity is not waiting for a release"))
		return
	}
	var body []string
	if schema != "{}" {
		payload, err := readWebhook(r, schema)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err)
			return
		}
		body = []string{schema, payload}
	}
	if err := store.ReleaseGate(r.Context(), run, id, time.Now(), body...); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"released": true})
}

func (h *Handler) PreviewWorkflow(w http.ResponseWriter, r *http.Request) {
	var request apirequests.Workflow
	if !decode(w, r, &request) {
		return
	}
	definition, err := request.Domain()
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, definition.Version)
}

func (h *Handler) addExecutionGates(ctx context.Context, run string, response map[string]any) error {
	store, ok := h.executions.(interface {
		ListGates(context.Context, string) (map[string]map[string]any, error)
	})
	if !ok {
		return nil
	}
	gates, err := store.ListGates(ctx, run)
	if err == nil && len(gates) > 0 {
		response["gates"] = gates
	}
	return err
}

func (h *Handler) addExecutionState(ctx context.Context, run string, response map[string]any, monitor bool) error {
	if err := h.addExecutionGates(ctx, run, response); err != nil {
		return err
	}
	return h.addMonitorWorkspaces(ctx, run, response, monitor)
}
