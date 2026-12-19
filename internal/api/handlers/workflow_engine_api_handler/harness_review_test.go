package workflow_engine_api_handler

import (
	"context"
	"errors"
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
		{`{"index":1}` + strings.Repeat(" ", 3<<20), "application/json", 400},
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

type reviewResultJournal struct {
	harness.Journal
}

func (reviewResultJournal) Load(_ context.Context, id string) (harness.Run, error) {
	return harness.Run{ID: id, Status: "running"}, nil
}

func TestHarnessRevisionRequestScopeAndStatuses(t *testing.T) {
	c := harness.New(t.Context(), reviewResultJournal{})
	defer c.Close()
	h := &Handler{harnesses: c}
	for _, tc := range []struct {
		body, mediaType string
		want            int
	}{
		{`{}`, "text/plain", 415},
		{`{"index":1,"revision":1,"feedback":"redo","edits":[]}`, "application/json", 400},
		{`{"index":1,"revision":1,"finish":true}{}`, "application/json", 400},
		{`{"index":1,"feedback":"redo"}`, "application/json", 422},
		{`{"index":1,"revision":1,"feedback":"redo"}`, "application/json", 409},
	} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.mediaType)
		w := httptest.NewRecorder()
		h.ReviseHarnessStep(w, req)
		require.Equal(t, tc.want, w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		err  error
		want int
	}{
		{harness.ErrInvalidEdits, 422}, {harness.ErrInvalidRevision, 422}, {harness.ErrCannotFinish, 409},
		{harness.ErrRevisionLimit, 409}, {harness.ErrCannotRevise, 409}, {errors.New("journal unavailable"), 500}, {nil, 202},
	} {
		req := httptest.NewRequest("POST", "/", nil)
		req.SetPathValue("runId", "example")
		w := httptest.NewRecorder()
		h.respondToProposal(w, req, 202, tc.err)
		require.Equal(t, tc.want, w.Code, w.Body.String())
		if tc.err == nil {
			require.Contains(t, w.Body.String(), "example")
		}
	}
	h.readOnly = true
	w := httptest.NewRecorder()
	h.ReviseHarnessStep(w, httptest.NewRequest("POST", "/", nil))
	require.Equal(t, 403, w.Code)
}
