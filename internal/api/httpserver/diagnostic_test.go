package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/domain/audit"
	"github.com/UFFeScience/akoflow/internal/infrastructure/hubtelemetry"
)

type diagnosticAuditStore struct {
	accessStore
	diagnostic  hubtelemetry.Failure
	correlation string
}

func (s *diagnosticAuditStore) RecordAuditEventWithFailure(ctx context.Context, event audit.Event, failure hubtelemetry.Failure) error {
	s.diagnostic, s.correlation = failure, event.CorrelationID
	return s.RecordAuditEvent(ctx, event)
}

func controlledDaemonFailure(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		panic("private workflow credentials and local path")
	}
	http.Error(w, "private workflow credentials and local path", http.StatusInternalServerError)
}

func TestHTTPDiagnosticCapturesSafeHandlerFrames(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			store := &diagnosticAuditStore{}
			mux := http.NewServeMux()
			mux.HandleFunc("/akoflow-api/controlled/", controlledDaemonFailure)
			handler := AuditAccess(mux, mux, store)
			response := httptest.NewRecorder()
			func() {
				defer func() {
					failure := recover()
					if (failure != nil) != (method == http.MethodPost) {
						t.Fatalf("unexpected panic state: %v", failure != nil)
					}
				}()
				handler.ServeHTTP(response, httptest.NewRequest(method, "/akoflow-api/controlled/", nil))
			}()
			if store.correlation != response.Header().Get("X-Correlation-ID") || store.correlation == "" {
				t.Fatal("HTTP diagnostic is missing the request correlation")
			}
			message := "The daemon request failed."
			if method == http.MethodPost {
				message = "The daemon request panicked."
			}
			if store.diagnostic.Message != message || !strings.Contains(store.diagnostic.Stack, "at akoflow/internal/api/httpserver.controlledDaemonFailure:") {
				t.Fatalf("unexpected diagnostic: %+v", store.diagnostic)
			}
			if strings.Contains(store.diagnostic.Stack, "private") || strings.Contains(store.diagnostic.Stack, ".go") {
				t.Fatal("diagnostic includes private information")
			}
		})
	}
}
