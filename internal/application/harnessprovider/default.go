package harnessprovider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
)

const defaultID = "default-model"

// A preference never grants MCP access, authorizes a run or contains a key.
// Requests always name the actual provider and model so the review remains
// valid if a different client changes the preference before execution.
type DefaultModel struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

func (c *Client) Default() (DefaultModel, error) {
	raw, err := c.store.Load(defaultID)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultModel{}, nil
	}
	var d DefaultModel
	if err != nil || json.Unmarshal([]byte(raw), &d) != nil || !d.Enabled || !validValue(d.Model, 256) {
		return DefaultModel{}, ErrCredentials
	}
	if _, local := localAgentByID(d.Provider); !local {
		if _, err := c.provider(d.Provider); err != nil {
			return DefaultModel{}, ErrCredentials
		}
	}
	return d, nil
}

func (c *Client) SetDefault(ctx context.Context, d DefaultModel) error {
	c.settings.Lock()
	defer c.settings.Unlock()
	if !d.Enabled {
		if d.Provider != "" || d.Model != "" {
			return errors.New("omit provider and model to turn off the default")
		}
		return c.clearDefault()
	}
	if _, err := c.BindModel(ctx, d.Provider, d.Model); err != nil {
		return err
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if _, err = c.store.Save(defaultID, string(raw)); err != nil {
		return ErrCredentials
	}
	return nil
}

func (c *Client) clearDefaultFor(id string) error {
	d, err := c.Default()
	if err != nil || d.Provider != id {
		return err
	}
	return c.clearDefault()
}

func (c *Client) clearDefault() error {
	if err := c.store.Delete(defaultID); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrCredentials
	}
	return nil
}
