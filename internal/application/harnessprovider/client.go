// Package harnessprovider connects the daemon to chat models. Only provider
// and model identifiers belong in a workflow or in a Harness container.
package harnessprovider

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	OpenCode   = "opencode"
	OpenRouter = "openrouter"
	Ollama     = "ollama"
)

var ErrUnknownProvider = errors.New("unsupported Harness provider")
var ErrNotConnected = errors.New("connect this Harness provider before using it")
var ErrCredentials = errors.New("the daemon cannot access the Harness credential store")

var providerIDs = [...]string{OpenCode, OpenRouter, Ollama}

type Store interface {
	Save(id, value string) (string, error)
	Load(id string) (string, error)
	Delete(id string) error
}

type Client struct {
	settings  sync.Mutex
	store     Store
	http      *http.Client
	ollamaURL string
}

type Provider struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	BaseURL        string `json:"baseUrl"`
	Connected      bool   `json:"connected"`
	Local          bool   `json:"local,omitempty"`
	DetectedModels int    `json:"detectedModels,omitempty"`
}

type connection struct {
	Provider
	key string
}

func New(store Store) *Client {
	return &Client{
		store: store,
		http: &http.Client{
			Timeout:       2 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		ollamaURL: strings.TrimSpace(os.Getenv("AKOFLOW_OLLAMA_URL")),
	}
}

func (c *Client) provider(id string) (Provider, error) {
	switch id {
	case OpenCode:
		return Provider{ID: id, Name: "OpenCode Zen", BaseURL: "https://opencode.ai/inference"}, nil
	case OpenRouter:
		return Provider{ID: id, Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1"}, nil
	case Ollama:
		base, err := c.ollamaBase("")
		if err != nil {
			base = defaultOllama()
		}
		return Provider{ID: id, Name: "Ollama", BaseURL: base}, nil
	default:
		return Provider{}, ErrUnknownProvider
	}
}

func (c *Client) Providers() []Provider {
	var result []Provider
	for _, id := range providerIDs {
		conn, err := c.load(id)
		if err != nil {
			provider, _ := c.provider(id)
			result = append(result, provider)
			continue
		}
		conn.Connected = true
		result = append(result, conn.Provider)
	}
	for _, cli := range localAgents {
		_, err := cli.detect(context.Background())
		result = append(result, Provider{ID: cli.id, Name: cli.name, Local: true, Connected: err == nil})
	}
	return result
}

// Discovery is read-only. Probe only the default or operator-pinned Ollama
// origin. Saving a connection still requires an explicit, validated request.
func (c *Client) Discover(ctx context.Context) []Provider {
	result := c.Providers()
	for i, provider := range result {
		if provider.ID != Ollama || provider.Connected {
			continue
		}
		probe, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		models, err := c.models(probe, connection{Provider: provider})
		cancel()
		if err == nil {
			result[i].DetectedModels = len(models)
		}
	}
	return result
}

// Connect validates the remote credential and model inventory before replacing
// a working connection. No paid inference request is needed for this check.
func (c *Client) Connect(ctx context.Context, id, key, baseURL string) ([]string, error) {
	if _, ok := localAgentByID(id); ok {
		return nil, errLocalAccount
	}
	conn, err := c.prepare(id, strings.TrimSpace(key), strings.TrimSpace(baseURL))
	if err != nil {
		return nil, err
	}
	models, err := c.models(ctx, conn)
	if err != nil {
		return nil, err
	}
	value := conn.key
	if id == Ollama {
		value = conn.BaseURL
	}
	c.settings.Lock()
	defer c.settings.Unlock()
	if current, err := c.store.Load(id); err == nil && current != value {
		if err := c.clearDefaultFor(id); err != nil {
			return nil, err
		}
	}
	if _, err := c.store.Save(id, value); err != nil {
		return nil, ErrCredentials
	}
	return models, nil
}

func (c *Client) Disconnect(id string) error {
	if _, ok := localAgentByID(id); ok {
		return errLocalAccount
	}
	if _, err := c.provider(id); err != nil {
		return err
	}
	c.settings.Lock()
	defer c.settings.Unlock()
	if err := c.clearDefaultFor(id); err != nil {
		return err
	}
	if err := c.store.Delete(id); err != nil {
		return ErrCredentials
	}
	return nil
}

func (c *Client) load(id string) (connection, error) {
	if _, err := c.provider(id); err != nil {
		return connection{}, err
	}
	value, err := c.store.Load(id)
	if errors.Is(err, os.ErrNotExist) {
		return connection{}, ErrNotConnected
	}
	if err != nil {
		return connection{}, ErrCredentials
	}
	if id == Ollama {
		return c.prepare(id, "", value)
	}
	return c.prepare(id, value, "")
}

func (c *Client) prepare(id, key, baseURL string) (connection, error) {
	provider, err := c.provider(id)
	if err != nil {
		return connection{}, err
	}
	if id == Ollama {
		if key != "" {
			return connection{}, errors.New("local Ollama does not accept an API key")
		}
		provider.BaseURL, err = c.ollamaBase(baseURL)
		return connection{Provider: provider}, err
	}
	if baseURL != "" {
		return connection{}, errors.New("hosted provider endpoints cannot be changed")
	}
	if !validValue(key, 4096) {
		return connection{}, errors.New("a valid API key is required")
	}
	return connection{Provider: provider, key: key}, nil
}

func validValue(value string, limit int) bool {
	if value == "" || len(value) > limit {
		return false
	}
	for _, ch := range value {
		if ch < 33 || ch > 126 {
			return false
		}
	}
	return true
}

// Ollama receives workflow context. Permit local endpoints and an additional
// origin explicitly pinned by the daemon operator, never arbitrary remote URLs.
func (c *Client) ollamaBase(raw string) (string, error) {
	if raw == "" {
		raw = c.ollamaURL
	}
	if raw == "" {
		raw = defaultOllama()
	}
	raw = strings.TrimSuffix(strings.TrimSuffix(raw, "/"), "/v1")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return "", errors.New("use the Ollama server origin, for example http://localhost:11434")
	}
	host := strings.ToLower(u.Hostname())
	pinned := strings.TrimSuffix(strings.TrimSuffix(c.ollamaURL, "/"), "/v1")
	if raw == pinned || host == "localhost" || host == "host.docker.internal" || host == "ollama" || net.ParseIP(host).IsLoopback() {
		return raw, nil
	}
	return "", errors.New("set AKOFLOW_OLLAMA_URL on the daemon to allow this remote Ollama endpoint")
}

func defaultOllama() string {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "http://host.docker.internal:11434"
	}
	return "http://localhost:11434"
}
