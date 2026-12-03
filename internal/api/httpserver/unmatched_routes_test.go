package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/UFFeScience/akoflow/internal/operationerror"
)

func TestUnmatchedAPIRoutesReturnStructuredErrors(t *testing.T) {
	handler := jsonUnmatchedRoutes(NewMux(nil))
	for _, tc := range []struct {
		method, path, code string
		status             int
	}{
		{http.MethodGet, "/akoflow-api/nope/", "route_not_found", http.StatusNotFound},
		{http.MethodDelete, "/akoflow-api/instance/", "method_not_allowed", http.StatusMethodNotAllowed},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		var body struct{ Details operationerror.Details }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || w.Header().Get("Content-Type") != "application/json" || body.Details.Code != tc.code || w.Header().Get("X-Akoflow-Error-ID") != body.Details.CorrelationID || body.Details.CorrelationID == "" {
			t.Fatalf("unexpected response: %d %v %s", w.Code, w.Header(), w.Body)
		}
		if tc.status == http.StatusMethodNotAllowed && w.Header().Get("Allow") == "" {
			t.Fatal("method response lost its Allow header")
		}
	}
}
