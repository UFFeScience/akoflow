package harnessprovider

import (
	"errors"
	"net/http"
	"testing"
)

func TestBoundModelCannotSwitchAccountsOrOllamaOrigins(t *testing.T) {
	for _, tc := range []struct {
		name, provider, first, next string
	}{
		{"rotate key", OpenCode, goodKey, "new-key"},
		{"disconnect", OpenRouter, goodKey, ""},
		{"change origin", Ollama, "http://localhost:11434", "http://ollama:11434"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := store{tc.provider: tc.first}
			c := New(s)
			var checks, catalogs, inferences int
			c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/v1/key":
					checks++
					return response(200, `{"data":{"label":"account"}}`), nil
				case "/api/v1/models", "/inference/v1/models", "/v1/models":
					catalogs++
					return response(200, goodModels), nil
				case "/api/v1/chat/completions", "/inference/openai/v1/chat/completions", "/v1/chat/completions":
					inferences++
					return response(200, goodReply), nil
				default:
					t.Fatal("unexpected request")
					return nil, nil
				}
			})
			complete, err := c.BindModel(t.Context(), tc.provider, "a")
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err = complete(t.Context(), "system", "prompt"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.next == "" {
				if err := c.Disconnect(tc.provider); err != nil {
					t.Fatal(err)
				}
			} else {
				s[tc.provider] = tc.next
			}
			if reply, err := complete(t.Context(), "system", "private context"); !errors.Is(err, ErrConnectionChanged) || reply != "" {
				t.Fatalf("changed provider was not rejected: %v", err)
			}
			if catalogs != 1 || inferences != 2 || (tc.provider == OpenRouter && checks != 1) {
				t.Fatalf("unexpected requests: %d catalogs, %d calls, %d account checks", catalogs, inferences, checks)
			}
		})
	}
}

func TestBoundModelDiscardsRepliesAfterCredentialChange(t *testing.T) {
	for _, phase := range []string{"GET", "POST"} {
		t.Run(phase, func(t *testing.T) {
			s := store{OpenCode: goodKey}
			c := New(s)
			c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == phase {
					s[OpenCode] = "another-key"
				}
				if r.Method == "GET" {
					return response(200, goodModels), nil
				}
				return response(200, goodReply), nil
			})
			complete, err := c.BindModel(t.Context(), OpenCode, "a")
			if phase == "GET" {
				if !errors.Is(err, ErrConnectionChanged) || complete != nil {
					t.Fatalf("accepted stale catalog: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if reply, err := complete(t.Context(), "system", "prompt"); !errors.Is(err, ErrConnectionChanged) || reply != "" {
				t.Fatalf("accepted stale decision: %v", err)
			}
		})
	}
}
