package workflow_engine_api_handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/stretchr/testify/require"
)

func TestHarnessApprovalAcceptsOnlyTheIndex(t *testing.T) {
	c := harness.New(t.Context(), nil)
	defer c.Close()
	h := &Handler{harnesses: c}
	for _, tc := range []struct {
		body, mediaType string
		status          int
	}{
		{`{"index":1}`, "text/plain", 415},
		{`{"index":1,"activities":[]}`, "application/json", 400},
		{`{"index":1,"environmentId":"other"}`, "application/json", 400},
		{`{"index":1,"reviewSteps":false}`, "application/json", 400},
		{`{"index":1}{"index":2}`, "application/json", 400},
		{`{"index":"1"}`, "application/json", 400},
		{`{"index":1}` + strings.Repeat(" ", 1024), "application/json", 400},
		{`{}`, "application/json", 422},
		{`{"index":0}`, "application/json", 422},
		{`{"index":33}`, "application/json", 422},
		{`{"index":1}`, "application/json; charset=utf-8", 409},
	} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.mediaType)
		req.SetPathValue("runId", "unknown")
		w := httptest.NewRecorder()
		h.ApproveHarnessStep(w, req)
		require.Equal(t, tc.status, w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		h      *Handler
		status int
	}{{&Handler{}, 503}, {&Handler{harnesses: c, readOnly: true}, 403}} {
		w := httptest.NewRecorder()
		tc.h.ApproveHarnessStep(w, httptest.NewRequest("POST", "/", nil))
		require.Equal(t, tc.status, w.Code)
	}
}
