package mcpbridge

import (
	"net/http"
	"strings"
	"testing"
)

func TestHarnessProviderCatalogOnlyExposesDiscovery(t *testing.T) {
	allowed := map[string]string{
		"/akoflow-api/harness-providers/":                   "list_harness_providers",
		"/akoflow-api/harness-providers/{provider}/models/": "list_harness_models",
	}
	for _, op := range Catalog() {
		if !strings.HasPrefix(op.Path, "/akoflow-api/harness-providers/") {
			continue
		}
		if allowed[op.Path] != op.Name || op.Method != http.MethodGet || op.Permission() != Read {
			t.Fatalf("unexpected provider operation exposed to MCP: %s %s %s", op.Name, op.Method, op.Path)
		}
		delete(allowed, op.Path)
	}
	if len(allowed) != 0 {
		t.Fatalf("missing provider discovery tools: %v", allowed)
	}
	start := findOperation(t, "start_harness")
	if start.Permission() != Write || start.Method != http.MethodPost || start.Path != "/akoflow-api/harnesses/" {
		t.Fatalf("invalid Harness start operation: %s %s %s", start.Permission(), start.Method, start.Path)
	}
}
