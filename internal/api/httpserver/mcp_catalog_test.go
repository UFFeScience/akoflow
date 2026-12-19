package httpserver

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/api/handlers/workflow_engine_api_handler"
	"github.com/UFFeScience/akoflow/internal/hubpublish"
	"github.com/UFFeScience/akoflow/internal/mcpbridge"
)

// Generation catches missing tools. Also verify that every advertised tool is
// mounted on a running router and cannot silently fall through to a parent URL.
func TestCatalogMatchesMountedDaemonAndHubRoutes(t *testing.T) {
	daemon := NewMux(&workflow_engine_api_handler.Handler{})
	hub := (&hubpublish.Manager{}).Handler().(*http.ServeMux)
	parameter := regexp.MustCompile(`\{[^}]+\}`)
	routes := map[string]string{}
	for _, op := range mcpbridge.Catalog() {
		pattern := op.Method + " " + op.Path
		if previous := routes[pattern]; previous != "" {
			t.Errorf("%s and %s both use %s", previous, op.Name, pattern)
		}
		routes[pattern] = op.Name
		if strings.HasPrefix(op.Path, "/akoflow-api/mcp") || strings.HasPrefix(op.Path, "/akoflow-api/telemetry/") {
			t.Errorf("installation control accessible through %s", op.Name)
		}
		mux := daemon
		if strings.HasPrefix(op.Path, "/akoflow-api/hub/") {
			mux = hub
		}
		path := parameter.ReplaceAllString(op.Path, "fixture-id")
		_, match := mux.Handler(httptest.NewRequest(op.Method, path, nil))
		if strings.TrimSuffix(match, "{$}") != pattern {
			t.Errorf("%s resolves %s to %q", op.Name, pattern, match)
		}
	}
	for route, name := range map[string]string{
		"POST /akoflow-api/workflow-definitions/import/":              "create_workflow_compat",
		"DELETE /akoflow-api/environment-connections/{connectionId}/": "environment_connection_deletion_compat",
		"PUT /akoflow-api/scheduling-algorithms/{algorithmId}/":       "save_scheduler_plugin_compat",
		"GET /akoflow-api/storages/{storageId}/stat/":                 "stat_storage_entry_compat",
	} {
		if routes[route] != name {
			t.Errorf("compatibility route %s must remain available as %s", route, name)
		}
	}
}
