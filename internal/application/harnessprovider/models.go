package harnessprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
)

func (c *Client) Models(ctx context.Context, id string) ([]string, error) {
	if cli, ok := localAgentByID(id); ok {
		file, err := cli.detect(ctx)
		if err != nil {
			return nil, err
		}
		return cli.availableModels(file), nil
	}
	conn, err := c.load(id)
	if err != nil {
		return nil, err
	}
	return c.models(ctx, conn)
}

func (c *Client) models(ctx context.Context, conn connection) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	path := "/v1/models"
	if conn.ID == OpenRouter {
		// The public catalog alone would accept invalid API keys.
		var account struct {
			Data map[string]any `json:"data"`
		}
		if err := c.request(ctx, conn, "/key", nil, &account); err != nil {
			return nil, err
		}
		if len(account.Data) == 0 {
			return nil, errors.New("OpenRouter returned an invalid account")
		}
		path = "/models"
	}
	var list struct {
		Data []struct {
			ID  string                     `json:"id"`
			API map[string]json.RawMessage `json:"api"`
		} `json:"data"`
	}
	if err := c.request(ctx, conn, path, nil, &list); err != nil {
		return nil, err
	}
	var ids []string
	for _, item := range list.Data {
		// OpenCode advertises several incompatible API families in one list.
		if conn.ID == OpenCode && item.API["chat-completions"] == nil {
			continue
		}
		if validValue(item.ID, 256) && !conn.exposesKey(item.ID) {
			ids = append(ids, item.ID)
		}
	}
	if len(ids) == 0 {
		if conn.ID == Ollama {
			return nil, errors.New("Ollama has no models available, pull a chat model first")
		}
		return nil, errors.New("no compatible chat models available to this account")
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (conn connection) chatRequest(model, system, prompt string, stream bool) (string, []byte, error) {
	path := "/chat/completions"
	payload := map[string]any{
		"model":      model,
		"messages":   []message{{"system", system}, {"user", prompt}},
		"stream":     stream,
		"max_tokens": 4096,
	}
	switch conn.ID {
	case OpenCode:
		path = "/openai/v1/chat/completions"
	case Ollama:
		path = "/v1/chat/completions"
		if !stream {
			payload["response_format"] = ollamaFormat(prompt)
		}
		payload["temperature"] = 0
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", nil, errors.New("cannot encode the Harness prompt")
	}
	return path, body, nil
}

func (c *Client) complete(ctx context.Context, conn connection, model, system, prompt string) (string, error) {
	path, body, err := conn.chatRequest(model, system, prompt, false)
	if err != nil {
		return "", err
	}
	var reply struct {
		Choices []struct {
			Message message `json:"message"`
			Finish  string  `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := c.request(ctx, conn, path, body, &reply); err != nil {
		return "", err
	}
	if len(reply.Choices) == 0 {
		return "", errors.New("model returned no choices")
	}
	choice := reply.Choices[0]
	content := strings.TrimSpace(choice.Message.Content)
	if choice.Finish == "length" {
		return "", errors.New("model reached its output limit before completing the decision")
	}
	if content == "" || conn.exposesKey(content) {
		return "", errors.New("model returned no usable decision")
	}
	return content, nil
}

func (conn connection) exposesKey(value string) bool {
	return conn.key != "" && strings.Contains(value, conn.key)
}

func (c *Client) request(ctx context.Context, conn connection, path string, body []byte, out any) error {
	reader, err := c.open(ctx, conn, path, body, "application/json")
	if err != nil {
		return err
	}
	defer reader.Close()
	const maxResponse = 8 << 20
	data, err := io.ReadAll(io.LimitReader(reader, maxResponse+1))
	if err != nil || len(data) > maxResponse || json.Unmarshal(data, out) != nil {
		return fmt.Errorf("%s returned an invalid or oversized response", conn.Name)
	}
	return nil
}

func (c *Client) open(ctx context.Context, conn connection, path string, body []byte, accept string) (io.ReadCloser, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, conn.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid model provider request")
	}
	req.Header.Set("Accept", accept)
	if conn.key != "" {
		req.Header.Set("Authorization", "Bearer "+conn.key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("cannot reach %s from the AkôFlow daemon", conn.Name)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		// A repetitive completion is an invalid decision. Let the coordinator
		// request a corrected one within its existing three-attempt budget.
		if conn.ID == Ollama && method == http.MethodPost && resp.StatusCode == http.StatusInternalServerError && ollamaRepeatedTokens(resp.Body) {
			return nil, harness.ErrFormat
		}
		return nil, providerError(conn.Name, resp.StatusCode)
	}
	return resp.Body, nil
}

func providerError(name string, status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%s refused access, verify the credential and its permissions", name)
	case http.StatusPaymentRequired:
		return fmt.Errorf("%s requires additional credits", name)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%s rate limit reached, retry later", name)
	default:
		return fmt.Errorf("%s request failed (HTTP %d)", name, status)
	}
}
