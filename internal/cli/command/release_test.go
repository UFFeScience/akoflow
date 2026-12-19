package command

import (
	"github.com/stretchr/testify/require"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRelease(t *testing.T) {
	t.Setenv("AKOFLOW_API_TOKEN", "test")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test" {
			w.WriteHeader(403)
			return
		}
		if r.URL.Path != "/akoflow-api/execution-runs/run/activities/task/release/" {
			w.WriteHeader(409)
			w.Write([]byte(`{"error":"inactive"}`))
			return
		}
		w.Write([]byte(`{"released":true}`))
	}))
	defer server.Close()
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	args := []string{"-host", host, "-port", port, "-run", "run", "-activity"}
	require.NoError(t, Release(append(args, "task")))
	require.ErrorContains(t, Release(append(args, "other")), "inactive")
	require.Error(t, Release(append(args, "..")))
	require.Error(t, Release(nil))
}
