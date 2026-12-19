package workflow_engine_api_handler

import (
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGateAndPreviewAPI(t *testing.T) {
	h := &Handler{}
	for _, readOnly := range []bool{true, false} {
		h.readOnly = readOnly
		w := httptest.NewRecorder()
		h.ReleaseExecutionActivity(w, httptest.NewRequest("POST", "/", nil))
		if readOnly {
			require.Equal(t, 403, w.Code)
		} else {
			require.Equal(t, 503, w.Code)
		}
	}
	for _, tc := range []struct {
		body string
		code int
	}{
		{"{", 400}, {"{}", 422},
		{`{"name":"preview","spec":{"namespace":"science","image":"bash:5.2","activities":[{"name":"work","run":"exit 7"}],"flow":{"steps":[{"operator":"foreach","mode":"parallel","items":[1,2],"steps":[{"activity":"work"}]}]}}}`, 200},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		h.PreviewWorkflow(w, r)
		require.Equal(t, tc.code, w.Code, w.Body.String())
		if tc.code == 200 {
			require.Contains(t, w.Body.String(), "flowIteration")
		}
	}
}
