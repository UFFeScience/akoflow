package harnessprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const streamEnd = "data: [DONE]\n\n"

func chatChunk(text string) string {
	return fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", text)
}

func TestStreamReceivesTextBeforeProviderFinishes(t *testing.T) {
	first := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, goodModels)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, chatChunk("Olá"))
		w.(http.Flusher).Flush()
		select {
		case <-first:
			fmt.Fprint(w, chatChunk("!")+streamEnd)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, stream, _, err := New(store{Ollama: server.URL}).BindConversation(ctx, Ollama, "a")
	require.NoError(t, err)
	var chunks []string
	err = stream(ctx, "system", "prompt", func(delta string) error {
		if len(chunks) == 0 {
			close(first)
		}
		chunks = append(chunks, delta)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"Olá", "!"}, chunks)
}

func TestChatAndDecisionUseSameReviewedConnection(t *testing.T) {
	for _, tc := range []struct{ id, credential, path string }{
		{Ollama, "http://localhost:11434", "/v1/chat/completions"},
		{OpenRouter, goodKey, "/api/v1/chat/completions"},
		{OpenCode, goodKey, "/inference/openai/v1/chat/completions"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			s := store{tc.id: tc.credential}
			c := New(s)
			count := 0
			c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/v1/key" {
					return response(200, `{"data":{"label":"account"}}`), nil
				}
				if r.Method == http.MethodGet {
					count++
					return response(200, goodModels), nil
				}
				require.Equal(t, tc.path, r.URL.Path)
				if tc.id == Ollama {
					require.Empty(t, r.Header.Get("Authorization"))
				} else {
					require.Equal(t, "Bearer "+goodKey, r.Header.Get("Authorization"))
				}
				var request map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, "a", request["model"])
				if request["stream"] == false {
					return response(200, goodReply), nil
				}
				require.Equal(t, true, request["stream"])
				require.NotContains(t, request, "response_format")
				require.Equal(t, "text/event-stream", r.Header.Get("Accept"))
				const metadata = ": keep-alive\r\n\r\ndata: {\"choices\":[{\"delta\":{\"reasoning\":\"private\"}}]}\r\n\r\n"
				return response(200, metadata+chatChunk("Olá, ")+chatChunk("AkôFlow!")+streamEnd), nil
			})
			decide, stream, _, err := c.BindConversation(t.Context(), tc.id, "a")
			require.NoError(t, err)
			_, err = decide(t.Context(), "system", "prompt")
			require.NoError(t, err)
			var output []string
			emit := func(text string) error {
				output = append(output, text)
				return nil
			}
			require.NoError(t, stream(t.Context(), "system", "prompt", emit))
			require.Equal(t, []string{"Olá, ", "AkôFlow!"}, output)
			require.Equal(t, 1, count)
			delete(s, tc.id)
			require.ErrorIs(t, stream(t.Context(), "system", "prompt", emit), ErrConnectionChanged)
			require.Len(t, output, 2)
		})
	}
}

func fakeStream(t *testing.T, data string) (store, Stream) {
	t.Helper()
	s := store{OpenCode: goodKey}
	c := New(s)
	c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return response(200, goodModels), nil
		}
		return response(200, data), nil
	})
	_, stream, _, err := c.BindConversation(t.Context(), OpenCode, "a")
	require.NoError(t, err)
	return s, stream
}

func TestStreamFailsClosed(t *testing.T) {
	for _, data := range []string{
		chatChunk("ok secret-") + chatChunk("key") + streamEnd,
		chatChunk("ok ") + chatChunk("secret-key") + streamEnd,
		chatChunk("ok "),
		"data: " + strings.Repeat("z", 1<<20) + "\n\n" + streamEnd,
		"data: {\"error\":{\"message\":\"private\"}}\n\n" + streamEnd,
		"data: {\"choices\":[{\"finish_reason\":\"length\"}]}\n\n" + streamEnd,
		"data: private\n\n" + streamEnd,
		streamEnd,
	} {
		_, stream := fakeStream(t, data)
		var output string
		err := stream(t.Context(), "", "", func(text string) error {
			output += text
			return nil
		})
		require.Error(t, err)
		require.NotContains(t, err.Error(), "private")
		require.NotContains(t, err.Error(), goodKey)
		require.Contains(t, []string{"ok ", ""}, output)
	}
}

func TestStreamStopsOnRotationOrCancellation(t *testing.T) {
	for _, tc := range []error{ErrConnectionChanged, context.Canceled, errors.New("client gone")} {
		s, stream := fakeStream(t, chatChunk("ok")+chatChunk("private")+streamEnd)
		ctx, cancel := context.WithCancel(t.Context())
		var output string
		err := stream(ctx, "", "", func(text string) error {
			output += text
			switch tc {
			case ErrConnectionChanged:
				s[OpenCode] = "another-key"
			case context.Canceled:
				cancel()
			default:
				return tc
			}
			return nil
		})
		cancel()
		require.ErrorIs(t, err, tc)
		require.Equal(t, "ok", output)
	}
}
