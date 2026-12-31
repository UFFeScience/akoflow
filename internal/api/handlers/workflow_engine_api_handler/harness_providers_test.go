package workflow_engine_api_handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harnessprovider"
	"github.com/UFFeScience/akoflow/internal/infrastructure/credentials/token"
)

func providerCall(t *testing.T, fn http.HandlerFunc, method, id, body string, want int) string {
	t.Helper()
	req := httptest.NewRequest(method, "/", strings.NewReader(body))
	if method == http.MethodPost || method == http.MethodPut && id == "" {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	req.SetPathValue("provider", id)
	recorder := httptest.NewRecorder()
	fn(recorder, req)
	if recorder.Header().Get("Cache-Control") != "no-store" || recorder.Code != want || strings.Contains(recorder.Body.String(), "provider-secret") {
		t.Fatalf("%s %s: %d: %s", method, id, recorder.Code, recorder.Body.String())
	}
	return recorder.Body.String()
}

func TestHarnessProviderLifecycle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unknown request %v", r.URL)
		}
		io.WriteString(w, `{"data":[{"id":"qwen2.5:3b"}]}`)
	}))
	defer srv.Close()
	store := token.New(t.TempDir())
	h := &Handler{harnessProviders: harnessprovider.New(store)}
	if _, err := store.Save("openrouter", "provider-secret"); err != nil {
		t.Fatal(err)
	}
	begin := providerCall(t, h.ListHarnessProviders, "GET", "", "", 200)
	var result struct {
		Providers []harnessprovider.Provider `json:"providers"`
	}
	if err := json.Unmarshal([]byte(begin), &result); err != nil || len(result.Providers) != 5 || !result.Providers[1].Connected || result.Providers[2].Connected {
		t.Fatalf("unexpected list %v %v", result, err)
	}
	providerCall(t, h.ListHarnessModels, "GET", "ollama", "", 409)
	body := fmt.Sprintf(`{"baseUrl":%q}`, srv.URL)
	connect := providerCall(t, h.ConnectHarnessProvider, "POST", "ollama", body, 200)
	list := providerCall(t, h.ListHarnessModels, "GET", "ollama", "", 200)
	if connect != list || !strings.Contains(connect, `"models":["qwen2.5:3b"]`) {
		t.Fatalf("unexpected models %s", list)
	}
	providerCall(t, h.DisconnectHarnessProvider, "DELETE", "ollama", "", 200)
	providerCall(t, h.ListHarnessModels, "GET", "ollama", "", 409)
	providerCall(t, h.ListHarnessModels, "GET", "unknown", "", 404)
}

func TestHarnessProviderRefusesInvalidCredentials(t *testing.T) {
	h := &Handler{harnessProviders: harnessprovider.New(token.New(t.TempDir()))}
	for _, body := range []string{`{"provider-secret":"x"}`, `{"apiKey":123}`, `{"baseUrl":""}{}`, strings.Repeat(" ", 1<<15) + "{}"} {
		providerCall(t, h.ConnectHarnessProvider, "POST", "ollama", body, 400)
	}
	providerCall(t, h.ConnectHarnessProvider, "POST", "ollama", `{"apiKey":"provider-secret"}`, 422)
	providerCall(t, h.ConnectHarnessProvider, "POST", "openrouter", `{"apiKey":"provider-secret","baseUrl":"http://localhost"}`, 422)
	providerCall(t, h.DisconnectHarnessProvider, "DELETE", "unknown", "", 404)
	providerCall(t, h.ConnectHarnessProvider, "PUT", "ollama", "{}", 415)
	for _, state := range []struct {
		h    *Handler
		code int
	}{{&Handler{}, 503}, {&Handler{readOnly: true}, 403}} {
		providerCall(t, state.h.ListHarnessProviders, "GET", "", "", state.code)
		providerCall(t, state.h.ListHarnessModels, "GET", "ollama", "", state.code)
		providerCall(t, state.h.ConnectHarnessProvider, "POST", "ollama", "{}", state.code)
		providerCall(t, state.h.DisconnectHarnessProvider, "DELETE", "ollama", "", state.code)
	}
}

func TestHarnessProviderStorageErrors(t *testing.T) {
	for _, test := range []struct {
		err    error
		status int
	}{{harnessprovider.ErrCredentials, 503}, {context.DeadlineExceeded, 504}} {
		recorder := httptest.NewRecorder()
		writeHarnessProviderError(recorder, test.err)
		if recorder.Code != test.status {
			t.Fatalf("%v: %d", test.err, recorder.Code)
		}
	}
}

// Optional end-to-end check with a locally installed model, isolated credentials
// and a fixed, non-sensitive prompt. No cloud provider is used.
func TestHarnessProviderOllamaIntegration(t *testing.T) {
	model := os.Getenv("AKOFLOW_TEST_OLLAMA_MODEL")
	if model == "" {
		t.Skip("set AKOFLOW_TEST_OLLAMA_MODEL to test a local model")
	}
	dir := t.TempDir()
	h := &Handler{harnessProviders: harnessprovider.New(token.New(dir))}
	providerCall(t, h.ConnectHarnessProvider, "POST", "ollama", "{}", 200)
	client := harnessprovider.New(token.New(dir))
	models, err := client.Models(t.Context(), "ollama")
	if err != nil || !slices.Contains(models, model) {
		t.Fatalf("missing model %q: %v", model, err)
	}
	complete, err := client.BindModel(t.Context(), "ollama", model)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := complete(t.Context(), "Reply only with valid JSON.", "Return a JSON object with key done and boolean value true.")
	if err != nil {
		t.Fatal(err)
	}
	var decision struct {
		Done bool `json:"done"`
	}
	if err := json.Unmarshal([]byte(reply), &decision); err != nil || !decision.Done {
		t.Fatalf("invalid result: %v", err)
	}
	providerCall(t, h.DisconnectHarnessProvider, "DELETE", "ollama", "", 200)
	if _, err := client.Models(t.Context(), "ollama"); !errors.Is(err, harnessprovider.ErrNotConnected) {
		t.Fatalf("connection remains active: %v", err)
	}
}

func TestHarnessDefaultModelValidatesBeforeSaving(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected inference %v", r.URL)
		}
		io.WriteString(w, `{"data":[{"id":"chat"}]}`)
	}))
	defer srv.Close()
	store := token.New(t.TempDir())
	h := &Handler{harnessProviders: harnessprovider.New(store)}
	const choice = `{"enabled":true,"provider":"ollama","model":"chat"}`
	set := func(body string, code int) string {
		return providerCall(t, h.SetHarnessDefault, "PUT", "", body, code)
	}
	verify := func(want string) {
		t.Helper()
		c := harnessprovider.New(store)
		d, err := c.Default()
		if err != nil || d.Model != want || d.Enabled != (want != "") {
			t.Fatalf("bad preference %+v %v", d, err)
		}
	}
	verify("")
	set(choice, 409)
	providerCall(t, h.ConnectHarnessProvider, "POST", "ollama", fmt.Sprintf(`{"baseUrl":%q}`, srv.URL), 200)
	set(choice, 200)
	verify("chat")
	set(`{"enabled":true,"provider":"ollama","model":"missing"}`, 422)
	set(`{"enabled":true,"apiKey":"provider-secret"}`, 400)
	set("{}", 400)
	set("null", 400)
	set(`{"enabled":false,"provider":"ollama"}`, 422)
	verify("chat")
	set(`{"enabled":false}`, 200)
	verify("")
	set(choice, 200)
	providerCall(t, h.DisconnectHarnessProvider, "DELETE", "ollama", "", 200)
	verify("")
	h.readOnly = true
	set(choice, 403)
}
