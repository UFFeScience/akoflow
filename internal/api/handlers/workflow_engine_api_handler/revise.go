package workflow_engine_api_handler

import (
	"fmt"
	"net/http"

	apirequests "github.com/UFFeScience/akoflow/internal/api/requests"
)

func (h *Handler) ReviseWorkflow(w http.ResponseWriter, r *http.Request) {
	if h.readOnly {
		writeError(w, http.StatusForbidden, fmt.Errorf("read-only instance"))
		return
	}
	var request apirequests.Workflow
	if !decode(w, r, &request) {
		return
	}
	current, err := h.workflows.Find(r.Context(), r.PathValue("workflowId"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if current == nil {
		writeError(w, http.StatusNotFound, nil)
		return
	}
	if current.Archived || current.Version.Archived || current.Version.ID != r.PathValue("baseVersion") {
		writeError(w, http.StatusConflict, fmt.Errorf("workflow changed or archived; reload before saving"))
		return
	}
	next, err := request.NextVersion(*current)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	if err = h.workflows.Create(r.Context(), next); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusCreated, next)
}
