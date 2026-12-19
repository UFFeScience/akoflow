package harnessprovider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/stretchr/testify/require"
)

func TestOnlyRepetitiveOllamaCompletionsRequestACorrectedDecision(t *testing.T) {
	const repeated = `{"error":{"message":"prediction aborted, token repeat limit reached","type":"api_error","param":null,"code":null}}`
	for _, tc := range []struct {
		provider string
		code     int
		body     string
		retry    bool
	}{
		{Ollama, 500, repeated, true},
		{Ollama, 500, `{"error":{"message":"model stopped: private detail"}}`, false},
		{Ollama, 500, repeated + "unexpected data", false},
		{Ollama, 503, repeated, false},
		{OpenCode, 500, repeated, false},
		{OpenRouter, 500, repeated, false},
	} {
		c := New(store{})
		c.http.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
			return response(tc.code, tc.body), nil
		})
		conn := connection{Provider: Provider{ID: tc.provider, Name: tc.provider, BaseURL: "http://localhost"}}
		_, err := c.complete(t.Context(), conn, "chat", "system", "prompt")
		require.Error(t, err)
		require.NotContains(t, err.Error(), "private detail")
		if tc.retry {
			require.ErrorIs(t, err, harness.ErrFormat)
		} else {
			require.NotErrorIs(t, err, harness.ErrFormat)
		}
		_, err = c.models(t.Context(), conn)
		require.NotErrorIs(t, err, harness.ErrFormat)
	}
}

func TestOllamaBatchSchemaForRepeatedActivitiesAndRetries(t *testing.T) {
	workflow := map[string]any{
		"containers": []string{"alpine:3.20"}, "profile": map[string]string{"id": "parallel"},
		"activitiesLeft": 4, "maxPerTemplate": 2,
	}
	format := func() map[string]any {
		data, err := json.Marshal(map[string]any{"workflow": workflow})
		require.NoError(t, err)
		return ollamaFormat(string(data))
	}
	bounds := func() map[string]any {
		d := format()["json_schema"].(map[string]any)["schema"].(map[string]any)
		return d["properties"].(map[string]any)["actions"].(map[string]any)
	}
	first := bounds()
	require.Equal(t, 1, first["minItems"])
	require.Equal(t, 4, first["maxItems"])
	require.Contains(t, first["items"].(map[string]any)["required"], "repeat")
	workflow["history"] = []any{map[string]any{"activities": []any{}}}
	require.Equal(t, 0, bounds()["minItems"])
	workflow["profile"] = map[string]string{"id": "cautious"}
	require.Equal(t, "json_object", format()["type"])
	workflow["correction"] = "repair"
	require.Equal(t, 1, bounds()["maxItems"])
	require.NotContains(t, bounds()["items"].(map[string]any)["required"], "repeat")
	delete(workflow, "containers")
	require.Equal(t, "json_object", format()["type"])
}

func TestOllamaRevisionSchema(t *testing.T) {
	for _, original := range []string{"prompt", `{"workflow":{"containers":["alpine:3.20"]}}`, `{"feedback":"edit","containers":["busybox"]}`} {
		require.Equal(t, map[string]any{"type": "json_object"}, ollamaFormat(original))
	}
	for _, tc := range []struct {
		profile string
		maximum int
	}{{"cautious", 1}, {"parallel", 3}} {
		request := map[string]any{
			"containers":     []string{"alpine:3.20", "python:3.12"},
			"profile":        map[string]any{"id": tc.profile},
			"activitiesLeft": 3, "maxPerTemplate": 2, "feedback": "sum rows",
			"previousProposal": []any{map[string]string{"name": "read", "command": "cat input"}},
		}
		data, err := json.Marshal(request)
		require.NoError(t, err)
		format := ollamaFormat(string(data))
		require.Equal(t, "json_schema", format["type"])
		def := format["json_schema"].(map[string]any)
		require.Equal(t, true, def["strict"])
		decision := def["schema"].(map[string]any)
		require.Equal(t, false, decision["additionalProperties"])
		require.ElementsMatch(t, []string{"actions", "reason", "done"}, decision["required"])
		actions := decision["properties"].(map[string]any)["actions"].(map[string]any)
		require.Equal(t, 1, actions["minItems"])
		require.Equal(t, tc.maximum, actions["maxItems"])
		action := actions["items"].(map[string]any)
		require.Equal(t, false, action["additionalProperties"])
		require.ElementsMatch(t, []string{"name", "image", "command", "dependsOn"}, action["required"])
		fields := action["properties"].(map[string]any)
		require.NotContains(t, fields, "template")
		require.Equal(t, request["containers"], fields["image"].(map[string]any)["enum"])
		if tc.maximum == 1 {
			require.NotContains(t, fields, "repeat")
		} else {
			require.Equal(t, 2, fields["repeat"].(map[string]any)["maximum"])
		}
	}
}

func TestRevisionFormatOnlyAppliesToOllama(t *testing.T) {
	client := New(nil)
	const prompt = `{"containers":["alpine:3.20"],"profile":{"id":"cautious"},"activitiesLeft":2,"feedback":"fix","previousProposal":[{}]}`
	for _, id := range []string{Ollama, OpenRouter, OpenCode} {
		t.Run(id, func(t *testing.T) {
			seen := make(chan map[string]any, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				seen <- payload
				_, _ = w.Write([]byte(goodReply))
			}))
			defer srv.Close()
			conn := connection{Provider: Provider{ID: id, BaseURL: srv.URL}}
			_, err := client.complete(t.Context(), conn, "a", "system", prompt)
			require.NoError(t, err)
			payload := <-seen
			if id == Ollama {
				require.Equal(t, "json_schema", payload["response_format"].(map[string]any)["type"])
			} else {
				require.NotContains(t, payload, "response_format")
			}
		})
	}
}
