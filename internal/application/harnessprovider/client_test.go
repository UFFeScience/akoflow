package harnessprovider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

type store map[string]string

func (s store) Save(id, value string) (string, error) {
	if s == nil {
		return "", os.ErrPermission
	}
	s[id] = value
	return "file:private", nil
}

func (s store) Load(id string) (string, error) {
	if s == nil {
		return "", os.ErrPermission
	}
	if value, exists := s[id]; exists {
		return value, nil
	}
	return "", os.ErrNotExist
}

func (s store) Delete(id string) error {
	if s == nil {
		return os.ErrPermission
	}
	delete(s, id)
	return nil
}

type mockTransport func(*http.Request) (*http.Response, error)

func (m mockTransport) RoundTrip(req *http.Request) (*http.Response, error) { return m(req) }

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

const goodKey = "secret-key"
const goodModels = `{"data":[{"id":"z","api":{"chat-completions":{}}},{"id":"a","api":{"chat-completions":{}}},{"id":"a"},{"id":"secret-key"},{"id":"bad key"}]}`
const goodReply = `{"choices":[{"message":{"content":"{\"done\":true}"},"finish_reason":"stop"}]}`

func TestOpenCodeAccount(t *testing.T) {
	account(t, OpenCode, "https://opencode.ai/inference/v1/models", "https://opencode.ai/inference/openai/v1/chat/completions")
}

func TestOpenRouterAccount(t *testing.T) {
	account(t, OpenRouter, "https://openrouter.ai/api/v1/models", "https://openrouter.ai/api/v1/chat/completions")
}

func TestOllamaDiscoveryDoesNotRegisterOrSendAPrompt(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	s := store{}
	client := New(s)
	client.ollamaURL = "http://127.0.0.1:11678"
	calls := 0
	client.http.Transport = mockTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodGet || req.URL.String() != client.ollamaURL+"/v1/models" || req.Header.Get("Authorization") != "" {
			t.Fatal("unexpected request during discovery")
		}
		return response(200, `{"data":[{"id":"chat"}]}`), nil
	})
	if len(client.Providers()) == 0 || calls != 0 {
		t.Fatal("ordinary listing probed an endpoint")
	}
	for _, p := range client.Discover(t.Context()) {
		if p.ID == Ollama && (p.DetectedModels != 1 || p.Connected) {
			t.Fatal("discovery must not implicitly connect the provider")
		}
	}
	if calls != 1 || len(s) != 0 {
		t.Fatal("discovery must probe only once and never save anything")
	}
}

func account(t *testing.T, id, modelsURL, chatURL string) {
	t.Helper()
	ctx := t.Context()
	s := store{}
	client := New(s)
	validations := 0
	client.http.Transport = mockTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "Bearer "+goodKey {
			return response(401, "invalid-secret"), nil
		}
		switch req.URL.String() {
		case modelsURL:
			return response(200, goodModels), nil
		case "https://openrouter.ai/api/v1/key":
			validations++
			return response(200, `{"data":{"label":"abc"}}`), nil
		case chatURL:
			if req.Method != "POST" || req.Header.Get("Content-Type") != "application/json" {
				t.Fatal("invalid chat request")
			}
			verifyChat(t, req, false)
			return response(200, goodReply), nil
		default:
			t.Fatalf("unexpected URL %v", req.URL)
			return nil, nil
		}
	})
	if _, err := client.Models(ctx, id); !errors.Is(err, ErrNotConnected) {
		t.Fatal(err)
	}
	if _, err := client.BindModel(ctx, id, "a"); !errors.Is(err, ErrNotConnected) {
		t.Fatal(err)
	}
	want := []string{"a", "z"}
	if got, err := client.Connect(ctx, id, goodKey, ""); err != nil || !slices.Equal(got, want) {
		t.Fatalf("connect %v %v", got, err)
	}
	if _, err := client.Connect(ctx, id, "badkey", ""); err == nil || strings.Contains(err.Error(), "invalid-secret") {
		t.Fatalf("bad key: %v", err)
	}
	if s[id] != goodKey {
		t.Fatal("failed rotation replaced working credential")
	}
	providers, err := json.Marshal(client.Providers())
	if err != nil || strings.Contains(string(providers), goodKey) || !strings.Contains(string(providers), `"connected":true`) {
		t.Fatalf("unsafe account listing: %s %v", providers, err)
	}
	if got, err := client.Models(ctx, id); err != nil || !slices.Equal(got, want) {
		t.Fatalf("models %v %v", got, err)
	}
	if id == OpenRouter && validations != 2 {
		t.Fatalf("expected authenticated account checks: %d", validations)
	}
	complete, err := client.BindModel(ctx, id, "a")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := complete(ctx, "system", "prompt"); err != nil || got != `{"done":true}` {
		t.Fatalf("chat returned %q %v", got, err)
	}
	if err := client.Disconnect(id); err != nil || len(s) != 0 {
		t.Fatalf("disconnect: %v", err)
	}
}

func verifyChat(t *testing.T, req *http.Request, jsonMode bool) {
	t.Helper()
	var body struct {
		Model          string            `json:"model"`
		Messages       []message         `json:"messages"`
		Stream         bool              `json:"stream"`
		ResponseFormat map[string]string `json:"response_format"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		t.Error(err)
		return
	}
	if body.Model != "a" || body.Stream || !slices.Equal(body.Messages, []message{{"system", "system"}, {"user", "prompt"}}) {
		t.Errorf("invalid chat payload: %+v", body)
	}
	if (body.ResponseFormat["type"] == "json_object") != jsonMode {
		t.Errorf("invalid response format: %v", body.ResponseFormat)
	}
}

func TestOllama(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("sent an API key to a local server")
		}
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"a"}]}`)
		case "/v1/chat/completions":
			verifyChat(t, r, true)
			io.WriteString(w, goodReply)
		default:
			t.Errorf("unexpected route %s", r.URL)
		}
	}))
	defer srv.Close()
	ctx := t.Context()
	s := store{}
	client := New(s)
	if models, err := client.Connect(ctx, Ollama, "", srv.URL+"/v1/"); err != nil || !slices.Equal(models, []string{"a"}) {
		t.Fatalf("connect %v %v", models, err)
	}
	if s[Ollama] != srv.URL {
		t.Fatalf("unexpected URL saved %s", s[Ollama])
	}
	restarted := New(s)
	if models, err := restarted.Models(ctx, Ollama); err != nil || !slices.Equal(models, []string{"a"}) {
		t.Fatalf("models %v %v", models, err)
	}
	complete, err := restarted.BindModel(ctx, Ollama, "a")
	if err != nil {
		t.Fatal(err)
	}
	if result, err := complete(ctx, "system", "prompt"); err != nil || result != `{"done":true}` {
		t.Fatalf("chat: %v %v", result, err)
	}
}

func TestRejectUnexpectedAddressesAndCredentials(t *testing.T) {
	t.Setenv("AKOFLOW_OLLAMA_URL", "https://models.example:443/v1")
	client := New(store{})
	for _, bad := range []string{"https://another.example", "http://localhost@another.example", "http://user:key@localhost", "http://localhost?token=secret",
		"http://localhost#token", "file:///tmp/a", "http://localhost/other", "http://localhost:xyz", "http://169.254.169.254"} {
		if _, err := client.ollamaBase(bad); err == nil {
			t.Errorf("accepted unsafe URL %s", bad)
		}
	}
	for _, valid := range []string{"", "https://models.example:443", "http://[::1]:11434", "http://ollama:11434", "http://host.docker.internal:11434/"} {
		if _, err := client.ollamaBase(valid); err != nil {
			t.Errorf("rejected %s %v", valid, err)
		}
	}
	for _, bad := range [][3]string{
		{"../unknown", goodKey, ""}, {OpenCode, "", ""}, {OpenRouter, "un\nsafe", ""}, {OpenCode, goodKey, "http://localhost"}, {Ollama, goodKey, ""},
	} {
		if _, err := client.Connect(t.Context(), bad[0], bad[1], bad[2]); err == nil {
			t.Fatal("invalid credentials accepted")
		}
	}
	if _, err := client.Models(t.Context(), "invalid"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatal(err)
	}
	if err := client.Disconnect("../ollama"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatal(err)
	}
	if _, err := client.BindModel(t.Context(), OpenRouter, ""); err == nil {
		t.Fatal("missing model accepted")
	}
	t.Setenv("AKOFLOW_OLLAMA_URL", "http://key@example.org")
	if strings.Contains(New(store{}).Providers()[2].BaseURL, "key") {
		t.Fatal("credential in provider list")
	}
}

func TestInvalidProviderResponses(t *testing.T) {
	ctx := t.Context()
	s := store{OpenCode: goodKey}
	client := New(s)
	client.http.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
		return response(200, goodModels), nil
	})
	complete, err := client.BindModel(ctx, OpenCode, "a")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		code int
		body string
	}{
		{401, goodKey}, {402, goodKey}, {429, goodKey}, {500, goodKey}, {200, goodKey}, {200, `{"choices":[]}`},
		{200, `{"choices":[{"message":{"content":"secret-key"}}]}`},
		{200, `{"choices":[{"finish_reason":"length"}]}`},
	} {
		client.http.Transport = mockTransport(func(*http.Request) (*http.Response, error) { return response(test.code, test.body), nil })
		if _, err := complete(ctx, "s", "p"); err == nil || strings.Contains(err.Error(), goodKey) {
			t.Errorf("invalid completion error %v", err)
		}
		for _, id := range []string{OpenCode, OpenRouter, Ollama} {
			key := goodKey
			if id == Ollama {
				key = ""
			}
			if _, err := client.Connect(ctx, id, key, ""); err == nil || strings.Contains(err.Error(), goodKey) {
				t.Errorf("invalid catalog error %s %v", id, err)
			}
		}
	}
}

func TestCredentialStorageFailure(t *testing.T) {
	client := New(store(nil))
	client.http.Transport = mockTransport(func(*http.Request) (*http.Response, error) { return response(200, goodModels), nil })
	if _, err := client.Connect(t.Context(), OpenCode, goodKey, ""); !errors.Is(err, ErrCredentials) {
		t.Fatal(err)
	}
	if _, err := client.Models(t.Context(), OpenCode); !errors.Is(err, ErrCredentials) {
		t.Fatal(err)
	}
	if err := client.Disconnect(OpenCode); !errors.Is(err, ErrCredentials) {
		t.Fatal(err)
	}
}

func TestTransportAndCancellation(t *testing.T) {
	client := New(store{OpenCode: goodKey})
	client.http.Transport = mockTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New(goodKey) })
	if _, err := client.Models(t.Context(), OpenCode); err == nil || strings.Contains(err.Error(), goodKey) {
		t.Fatal("unsafe transport error")
	}
	if bound, err := client.BindModel(t.Context(), OpenCode, "a"); bound != nil || err == nil || strings.Contains(err.Error(), goodKey) {
		t.Fatal("failed discovery must not bind a model or expose the key")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.Models(ctx, OpenCode); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestNoRedirects(t *testing.T) {
	client := New(store{})
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Error("followed unexpected redirect")
			return
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer redirect.Close()
	if _, err := client.Connect(t.Context(), Ollama, "", redirect.URL); err == nil {
		t.Fatal("redirect accepted")
	}
}

func TestOpenCodeFiltersIncompatibleModels(t *testing.T) {
	client := New(store{})
	client.http.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
		return response(200, `{"data":[{"id":"other","api":{"responses":{}}}]}`), nil
	})
	if _, err := client.Connect(t.Context(), OpenCode, goodKey, ""); err == nil {
		t.Fatal("accepted responses-only model")
	}
}

func TestBindModelChecksCompatibility(t *testing.T) {
	client := New(store{OpenCode: goodKey})
	client.http.Transport = mockTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.Path != "/inference/v1/models" {
			t.Fatal("unexpected inference request")
		}
		return response(200, `{"data":[
			{"id":"chat","api":{"chat-completions":{"base_url":"https://opencode.ai/inference/openai/v1"}}},
			{"id":"other","api":{"messages":{}}},
			{"id":"missing"}
		]}`), nil
	})
	if _, err := client.BindModel(t.Context(), OpenCode, "chat"); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", "other", "missing", "unknown"} {
		if _, err := client.BindModel(t.Context(), OpenCode, invalid); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
	if _, err := client.BindModel(t.Context(), Ollama, "chat"); !errors.Is(err, ErrNotConnected) {
		t.Fatal(err)
	}
}

func TestDefaultOllama(t *testing.T) {
	t.Setenv("AKOFLOW_OLLAMA_URL", "")
	want := "http://localhost:11434"
	if _, err := os.Stat("/.dockerenv"); err == nil {
		want = "http://host.docker.internal:11434"
	}
	if got := New(store{}).Providers()[2].BaseURL; got != want {
		t.Fatalf("default %s want %s", got, want)
	}
	t.Setenv("AKOFLOW_OLLAMA_URL", "https://ollama.example.com:9090/v1/")
	if got := New(store{}).Providers()[2].BaseURL; got != "https://ollama.example.com:9090" {
		t.Fatalf("configured URL: %s", got)
	}
}
