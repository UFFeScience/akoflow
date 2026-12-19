package harnessprovider

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
)

var ErrConnectionChanged = errors.New("model connection changed or was disconnected. Review the provider and try again")

func (c *Client) BindModel(ctx context.Context, provider, model string) (func(context.Context, string, string) (string, error), error) {
	decide, _, _, err := c.BindConversation(ctx, provider, model)
	return decide, err
}

// Decision produces one structured model response.
type Decision = func(context.Context, string, string) (string, error)

// Stream delivers assistant text until completion, cancellation or a callback error.
type Stream = func(context.Context, string, string, func(string) error) error

// BindConversation checks the catalog once and pins both tool decisions and
// streamed answers to the same connection. Only its fingerprint is retained.
func (c *Client) BindConversation(ctx context.Context, provider, model string) (Decision, Stream, func() error, error) {
	if !validValue(model, 256) {
		return nil, nil, nil, errors.New("a chat model identifier is required")
	}
	if cli, ok := localAgentByID(provider); ok {
		return cli.bind(ctx, model)
	}
	conn, err := c.load(provider)
	if err != nil {
		return nil, nil, nil, err
	}
	ids, err := c.models(ctx, conn)
	if err != nil {
		return nil, nil, nil, err
	}
	if !slices.Contains(ids, model) {
		return nil, nil, nil, errors.New("select a compatible model available on the connected account")
	}
	expected := conn.fingerprint()
	check := func() error {
		_, err := c.boundConnection(provider, expected)
		return err
	}
	if err := check(); err != nil {
		return nil, nil, nil, err
	}
	decide := func(ctx context.Context, system, prompt string) (string, error) {
		current, err := c.boundConnection(provider, expected)
		if err != nil {
			return "", err
		}
		result, err := c.complete(ctx, current, model, system, prompt)
		if err != nil {
			return "", err
		}
		// Discard a decision if the connection changed during inference.
		if err = check(); err != nil {
			return "", err
		}
		return result, nil
	}
	stream := func(ctx context.Context, system, prompt string, emit func(string) error) error {
		current, err := c.boundConnection(provider, expected)
		if err != nil {
			return err
		}
		output := textStream{key: current.key, emit: emit, check: check}
		return c.stream(ctx, current, model, system, prompt, &output)
	}
	return decide, stream, check, nil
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
