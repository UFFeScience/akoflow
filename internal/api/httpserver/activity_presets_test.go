package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/handlers/workflow_engine_api_handler"
)

func TestActivityPresetsAreReadOnly(t *testing.T) {
	mux := NewMux(&workflow_engine_api_handler.Handler{})
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{http.MethodGet, "/akoflow-api/activity-presets/", http.StatusOK},
		{http.MethodPost, "/akoflow-api/activity-presets/", http.StatusMethodNotAllowed},
		{http.MethodGet, "/akoflow-api/activity-presets/unknown/", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.code {
			t.Fatalf("%s %s: got %d, want %d", tc.method, tc.path, rec.Code, tc.code)
		}
	}
}
