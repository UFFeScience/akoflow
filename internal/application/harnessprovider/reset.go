package harnessprovider

import (
	"errors"
	"os"
)

const resetMarker = "factory-reset-pending"

// ScheduleReset clears local connections at the next startup, including
// credentials saved by an in-flight validation while the daemon shuts down.
func (c *Client) ScheduleReset() error {
	if _, err := c.store.Save(resetMarker, "reset"); err != nil {
		return ErrCredentials
	}
	return nil
}

// ApplyPendingReset runs before serving requests. Delete the marker last so
// an interrupted reset is retried before any saved account can be used.
func (c *Client) ApplyPendingReset() error {
	if _, err := c.store.Load(resetMarker); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return ErrCredentials
	}
	if err := c.clearDefault(); err != nil {
		return err
	}
	for _, id := range providerIDs {
		if err := c.Disconnect(id); err != nil {
			return err
		}
	}
	if err := c.store.Delete(resetMarker); err != nil {
		return ErrCredentials
	}
	return nil
}
