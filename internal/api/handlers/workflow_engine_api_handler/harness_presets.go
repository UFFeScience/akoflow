package workflow_engine_api_handler

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/UFFeScience/akoflow/internal/application/harness"
)

func (h *Handler) GetHarnessPreset(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	p, err := h.harnesses.GetPreset(r.Context(), r.PathValue("presetId"))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, errors.New("harness preset not found"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *Handler) CreateHarnessPreset(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	var input harness.PresetInput
	if !decode(w, r, &input) {
		return
	}
	h.saveHarnessPreset(w, r, "", input)
}

func (h *Handler) UpdateHarnessPreset(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	var input harness.PresetInput
	if !decode(w, r, &input) {
		return
	}
	h.saveHarnessPreset(w, r, r.PathValue("presetId"), input)
}

// Saving never contacts a provider or starts work. Starting a run goes
// through the regular catalog, environment and account checks again.
func (h *Handler) saveHarnessPreset(w http.ResponseWriter, r *http.Request, id string, input harness.PresetInput) {
	if err := input.Validate(id != ""); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	catalog, err := h.harnessCatalog(r.Context(), input.Request.WorkflowID)
	if err == nil {
		_, err = catalog.selectTemplates(input.Request)
	}
	if err == nil {
		_, err = h.harnessCapacity(r.Context(), input.Request, &harnessEnvironmentPin{})
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	input.Request.CatalogVersion = catalog.Version
	p, err := h.harnesses.SavePreset(r.Context(), id, input)
	if writePresetFailure(w, err) {
		return
	}
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, p)
}

func (h *Handler) DeleteHarnessPreset(w http.ResponseWriter, r *http.Request) {
	if !h.harnessReady(w, r) {
		return
	}
	revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
	if err != nil || revision < 1 {
		writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("the saved revision is required"))
		return
	}
	err = h.harnesses.DeletePreset(r.Context(), r.PathValue("presetId"), revision)
	if !writePresetFailure(w, err) {
		writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
	}
}

func writePresetFailure(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, harness.ErrPresetConflict) {
		writeError(w, http.StatusConflict, err)
	} else {
		writeError(w, http.StatusInternalServerError, err)
	}
	return true
}
