package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/httpserver"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config/logger"
	"github.com/UFFeScience/akoflow/internal/operationerror"
)

func TestDaemonIdentifiesMissingExecutionAndEnvironment(t *testing.T) {
	t.Setenv("AKOFLOW_DATABASE_PATH", filepath.Join(t.TempDir(), "akoflow.db"))
	app, err := newApplication(context.Background(), config.Settings{DefaultNamespace: "akoflow"}, logger.NewStdLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	mux := httpserver.NewMux(app.api)
	for path, resource := range map[string]string{"execution-runs": "execution_run", "environments": "environment"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/akoflow-api/"+path+"/not-present/", nil))
		var body struct{ Details operationerror.Details }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != 404 || body.Details.Resource != resource || body.Details.EntityID != "not-present" || body.Details.Code != resource+"_not_found" {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}
