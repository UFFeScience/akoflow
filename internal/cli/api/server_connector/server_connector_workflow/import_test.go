package server_connector_workflow

import (
	"encoding/base64"
	"io"
	"net/http"
	"testing"
)

func TestImportOnCurrentDaemon(t *testing.T) {
	t.Setenv("AKOFLOW_API_TOKEN", "test-token")
	source := "name: test\nspec: {}"
	client := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/akoflow-server/workflow/" {
			return response(http.StatusNotFound, "{}"), nil
		}
		b, err := io.ReadAll(request.Body)
		if err != nil || string(b) != source || request.Header.Get("Content-Type") != "application/yaml" || request.Header.Get("Authorization") != "Bearer test-token" || request.URL.Path != "/akoflow-api/workflow-definitions/import/" {
			t.Fatal("unexpected import request")
		}
		return response(http.StatusCreated, `{"id":"test"}`), nil
	})}
	if err := NewWithClient(client).Create("localhost", "8080", base64.StdEncoding.EncodeToString([]byte(source))); err != nil {
		t.Fatal(err)
	}
}
