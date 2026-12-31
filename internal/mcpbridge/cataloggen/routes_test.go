package main

import (
	"go/parser"
	"strconv"
	"testing"
)

func TestRouteOperationDetectsBothMuxRegistrations(t *testing.T) {
	for _, registration := range []string{"Handle", "HandleFunc"} {
		source := "mux." + registration + `("GET /akoflow-api/widgets/{$}", workflowEngine.ListWidgets)`
		expr, err := parser.ParseExpr(source)
		if err != nil {
			t.Fatal(err)
		}
		op, ok := routeOperation(expr)
		if !ok || op.Name != "list_widgets" || op.Path != "/akoflow-api/widgets/" || op.Method != "GET" {
			t.Errorf("missed registration %s", source)
		}
	}
}

func TestPrivateRoutesNeverBecomeTools(t *testing.T) {
	for _, pattern := range []string{
		"PUT /akoflow-api/telemetry/consent",
		"PUT /akoflow-api/harness-providers/default/{$}",
		"POST /akoflow-api/harness-providers/{provider}/credentials/",
		"DELETE /akoflow-api/harness-providers/{provider}/credentials/{$}",
		"POST /akoflow-api/mcp/chat/",
		"GET /akoflow-api/mcp/credentials/{clientId}/",
		"/akoflow-api/mcp/",
	} {
		expr, err := parser.ParseExpr("mux.HandleFunc(" + strconv.Quote(pattern) + ", workflowEngine.Private)")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := routeOperation(expr); ok {
			t.Errorf("exposed private route %s", pattern)
		}
	}
}

func TestUnsupportedRegistrationsFailGeneration(t *testing.T) {
	for _, source := range []string{
		`mux.HandleFunc(pattern, workflowEngine.ListWidgets)`,
		`mux.Handle("/akoflow-api/widgets/", workflowEngine.ListWidgets)`,
	} {
		t.Run(source, func(t *testing.T) {
			expr, err := parser.ParseExpr(source)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if recover() == nil {
					t.Errorf("unsupported route must not disappear from the MCP catalog silently")
				}
			}()
			routeOperation(expr)
		})
	}
}
