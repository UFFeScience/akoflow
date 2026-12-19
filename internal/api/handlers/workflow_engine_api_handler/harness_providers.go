package workflow_engine_api_handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/UFFeScience/akoflow/internal/application/harnessprovider"
)

func (h *Handler) harnessProviderAvailable(w http.ResponseWriter) bool {
	w.Header().Set("Cache-Control", "no-store")
	if h.readOnly {
		writeError(w, http.StatusForbidden, errors.New("model accounts are unavailable in archived instances"))
		return false
	}
	if h.harnessProviders == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("Harness providers are unavailable"))
		return false
	}
	return true
}

func (h *Handler) ListHarnessProviders(w http.ResponseWriter, _ *http.Request) {
	if !h.harnessProviderAvailable(w) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": h.harnessProviders.Providers()})
}

func (h *Handler) ConnectHarnessProvider(w http.ResponseWriter, r *http.Request) {
	if !h.harnessProviderAvailable(w) {
		return
	}
	if normalizedContentType(r.Header.Get("Content-Type")) != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, errors.New("submit provider credentials as application/json"))
		return
	}
	var credentials struct {
		APIKey  string `json:"apiKey"`
		BaseURL string `json:"baseUrl"`
	}
	// Malformed credential requests can put secrets in decoder errors.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&credentials) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, errors.New("invalid provider credentials payload"))
		return
	}
	models, err := h.harnessProviders.Connect(r.Context(), r.PathValue("provider"), credentials.APIKey, credentials.BaseURL)
	if err != nil {
		writeHarnessProviderError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (h *Handler) ListHarnessModels(w http.ResponseWriter, r *http.Request) {
	if !h.harnessProviderAvailable(w) {
		return
	}
	models, err := h.harnessProviders.Models(r.Context(), r.PathValue("provider"))
	if err != nil {
		writeHarnessProviderError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (h *Handler) DisconnectHarnessProvider(w http.ResponseWriter, r *http.Request) {
	if !h.harnessProviderAvailable(w) {
		return
	}
	if err := h.harnessProviders.Disconnect(r.PathValue("provider")); err != nil {
		writeHarnessProviderError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"connected": false})
}

func writeHarnessProviderError(w http.ResponseWriter, err error) {
	status := http.StatusUnprocessableEntity
	switch {
	case errors.Is(err, harnessprovider.ErrCredentials):
		status = http.StatusServiceUnavailable
	case errors.Is(err, harnessprovider.ErrUnknownProvider):
		status = http.StatusNotFound
	case errors.Is(err, harnessprovider.ErrNotConnected):
		status = http.StatusConflict
	case errors.Is(err, context.DeadlineExceeded):
		status = http.StatusGatewayTimeout
	}
	writeError(w, status, err)
}
