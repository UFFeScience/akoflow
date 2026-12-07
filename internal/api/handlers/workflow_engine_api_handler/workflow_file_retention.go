package workflow_engine_api_handler

import (
	"context"
	"fmt"
	"net/http"

	domainexecution "github.com/UFFeScience/akoflow/internal/domain/execution"
)

func (h *Handler) SaveWorkflowFileRetention(w http.ResponseWriter, r *http.Request) {
	var request struct {
		VersionID string `json:"versionId"`
		domainexecution.FileRetentionSettings
	}
	if !decode(w, r, &request) {
		return
	}
	if err := request.Validate(); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	workflow, err := h.workflows.Find(r.Context(), r.PathValue("workflowId"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if workflow == nil {
		writeError(w, http.StatusNotFound, nil)
		return
	}
	if workflow.Version.ID != request.VersionID || workflow.Archived {
		writeError(w, http.StatusConflict, fmt.Errorf("reload the current workflow before changing file retention"))
		return
	}
	store, ok := h.workflows.(interface {
		SaveFileRetention(context.Context, string, domainexecution.FileRetentionSettings) error
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("workflow file retention is unavailable"))
		return
	}
	if err := store.SaveFileRetention(r.Context(), request.VersionID, request.FileRetentionSettings); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
