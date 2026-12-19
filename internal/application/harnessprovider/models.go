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
)

func (c *Client) Models(ctx context.Context, id string) ([]string, error) {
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

func (c *Client) Complete(ctx context.Context, provider, model, system, prompt string) (string, error) {
	if !validValue(model, 256) {
		return "", errors.New("a chat model identifier is required")
	}
	conn, err := c.load(provider)
	if err != nil {
		return "", err
	}
	path := "/chat/completions"
	payload := map[string]any{
		"model":      model,
		"messages":   []message{{"system", system}, {"user", prompt}},
		"stream":     false,
		"max_tokens": 4096,
	}
	switch provider {
	case OpenCode:
		path = "/openai/v1/chat/completions"
	case Ollama:
		path = "/v1/chat/completions"
		payload["response_format"] = map[string]string{"type": "json_object"}
		payload["temperature"] = 0
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", errors.New("cannot encode the Harness prompt")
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
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, conn.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid model provider request")
	}
	req.Header.Set("Accept", "application/json")
	if conn.key != "" {
		req.Header.Set("Authorization", "Bearer "+conn.key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("cannot reach %s from the AkôFlow daemon", conn.Name)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return providerError(conn.Name, resp.StatusCode)
	}
	const maxResponse = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse || json.Unmarshal(data, out) != nil {
		return fmt.Errorf("%s returned an invalid or oversized response", conn.Name)
	}
	return nil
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

// ValidateModel checks the live account rather than trusting an identifier
// from a stale editor, an imported configuration, or an external client.
func (c *Client) ValidateModel(ctx context.Context, provider, model string) error {
	if !validValue(model, 256) {
		return errors.New("a chat model identifier is required")
	}
	ids, err := c.Models(ctx, provider)
	if err != nil {
		return err
	}
	if !slices.Contains(ids, model) {
		return errors.New("select a compatible model available on the connected account")
	}
	return nil
}
