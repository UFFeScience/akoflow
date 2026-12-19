package workflow_engine_api_handler

import (
	"context"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type webhookQuery struct {
	ExecutionQuery
	body []string
}

func (q *webhookQuery) GateFields(context.Context, string, string) (string, error) {
	return `{"count":"integer","ok":"boolean","name":"string","score":"number"}`, nil
}
func (q *webhookQuery) ReleaseGate(_ context.Context, _, _ string, _ time.Time, body ...string) error {
	q.body = body
	return nil
}
func TestWebhookBody(t *testing.T) {
	q := &webhookQuery{}
	h := &Handler{executions: q}
	send := func(body string) int {
		w := httptest.NewRecorder()
		h.ReleaseExecutionActivity(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		return w.Code
	}
	valid := `{"ok":true,"count":42,"name":"A","score":0.1}`
	for _, body := range []string{"", "{", "{}", "[]", valid + "{}", strings.Repeat("a", 16385),
		`{"name":"A","name":"B"}`, `{"unexpected":true}`, `{"ok":null}`, `{"count":2.5}`, `{"ok":"false"}`, `{"score":1e999}`, `{"count":1`} {
		require.Equal(t, 422, send(body), body)
		require.Empty(t, q.body)
	}
	require.Equal(t, 200, send(valid))
	require.Len(t, q.body, 2)
	require.JSONEq(t, valid, q.body[1])
}
