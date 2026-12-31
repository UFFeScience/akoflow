package harnessprovider

import (
	"errors"
	"os"
	"testing"
)

type interruptedReset struct {
	store
	fail string
}

func (s *interruptedReset) Delete(id string) error {
	if s.fail == id {
		return os.ErrPermission
	}
	return s.store.Delete(id)
}

func TestInterruptedResetResumesBeforeNewConnections(t *testing.T) {
	for _, id := range []string{OpenRouter, resetMarker} {
		s := &interruptedReset{store: store{OpenCode: "key1", OpenRouter: "key2", "other": "keep"}, fail: id}
		c := New(s)
		if err := c.ScheduleReset(); err != nil {
			t.Fatal(err)
		}
		if err := c.ApplyPendingReset(); !errors.Is(err, ErrCredentials) || s.store[resetMarker] == "" {
			t.Fatalf("reset did not retain pending state after failure on %q: %v", id, err)
		}
		s.fail = ""
		if err := c.ApplyPendingReset(); err != nil {
			t.Fatal(err)
		}
		if len(s.store) != 1 || s.store["other"] != "keep" {
			t.Fatal("reset must remove only the managed provider records and pending marker")
		}
	}
}

func TestResetFailsClosedWithUnavailableStore(t *testing.T) {
	c := New(store(nil))
	if !errors.Is(c.ScheduleReset(), ErrCredentials) || !errors.Is(c.ApplyPendingReset(), ErrCredentials) {
		t.Fatal("unavailable credential store must not be treated as a completed reset")
	}
}
