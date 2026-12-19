package httpserver

import (
	"net/http"

	"github.com/UFFeScience/akoflow/internal/api/handlers/workflow_engine_api_handler"
	"github.com/UFFeScience/akoflow/internal/infrastructure/config/http_config"
)

func registerHarnessRoutes(mux *http.ServeMux, workflowEngine *workflow_engine_api_handler.Handler) {
	mux.HandleFunc("GET /akoflow-api/harness-providers/{$}", http_config.KernelHandler(workflowEngine.ListHarnessProviders))
	mux.HandleFunc("GET /akoflow-api/harness-providers/{provider}/models/", http_config.KernelHandler(workflowEngine.ListHarnessModels))
	mux.HandleFunc("POST /akoflow-api/harness-providers/{provider}/credentials/", http_config.KernelHandler(workflowEngine.ConnectHarnessProvider))
	mux.HandleFunc("DELETE /akoflow-api/harness-providers/{provider}/credentials/", http_config.KernelHandler(workflowEngine.DisconnectHarnessProvider))
	mux.HandleFunc("GET /akoflow-api/harness-catalog/{workflowId}/", http_config.KernelHandler(workflowEngine.GetHarnessCatalog))
	mux.HandleFunc("GET /akoflow-api/harnesses/{$}", http_config.KernelHandler(workflowEngine.ListHarnesses))
	mux.HandleFunc("POST /akoflow-api/harnesses/{$}", http_config.KernelHandler(workflowEngine.StartHarness))
	mux.HandleFunc("GET /akoflow-api/harnesses/{runId}/{$}", http_config.KernelHandler(workflowEngine.GetHarness))
	mux.HandleFunc("POST /akoflow-api/harnesses/{runId}/cancel/", http_config.KernelHandler(workflowEngine.CancelHarness))
}
