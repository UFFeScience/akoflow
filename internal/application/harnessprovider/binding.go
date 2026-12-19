package harnessprovider

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
)

var ErrConnectionChanged = errors.New("model connection changed or was disconnected. Review the provider and start a new harness")

// BindModel checks the live catalog once. The returned function remembers
// only a fingerprint of the reviewed connection, never its API key.
func (c *Client) BindModel(ctx context.Context, provider, model string) (func(context.Context, string, string) (string, error), error) {
	if !validValue(model, 256) {
		return nil, errors.New("a chat model identifier is required")
	}
	if cli, ok := localAgentByID(provider); ok {
		return cli.bind(ctx, model)
	}
	conn, err := c.load(provider)
	if err != nil {
		return nil, err
	}
	ids, err := c.models(ctx, conn)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(ids, model) {
		return nil, errors.New("select a compatible model available on the connected account")
	}
	expected := conn.fingerprint()
	if _, err = c.boundConnection(provider, expected); err != nil {
		return nil, err
	}
	return func(ctx context.Context, system, prompt string) (string, error) {
		current, err := c.boundConnection(provider, expected)
		if err != nil {
			return "", err
		}
		result, err := c.complete(ctx, current, model, system, prompt)
		if err != nil {
			return "", err
		}
		// Discard a decision if the connection changed during inference.
		if _, err = c.boundConnection(provider, expected); err != nil {
			return "", err
		}
		return result, nil
	}, nil
}

func (conn connection) fingerprint() [sha256.Size]byte {
	return sha256.Sum256([]byte(conn.BaseURL + "\x00" + conn.key))
}

func (c *Client) boundConnection(provider string, expected [sha256.Size]byte) (connection, error) {
	current, err := c.load(provider)
	if errors.Is(err, ErrNotConnected) || (err == nil && current.fingerprint() != expected) {
		return connection{}, ErrConnectionChanged
	}
	return current, err
}
