package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/UFFeScience/akoflow/internal/domain"
)

type gateStore interface {
	GateState(ctx context.Context, run, id, kind string, deadline time.Time, fields ...string) (time.Time, bool, error)
}

func gateReady(ctx context.Context, store gateStore, run string, ready []string, activities map[string]domain.Activity, now time.Time) ([]string, bool, error) {
	out := ready[:0]
	waiting := false
	for _, id := range ready {
		m := activities[id].Metadata
		kind, _ := m["flowGate"].(string)
		if kind == "" {
			out = append(out, id)
			continue
		}
		if store == nil {
			return nil, false, fmt.Errorf("execution repository does not support workflow gates")
		}
		seconds, _ := m["flowTimeout"].(float64)
		if seconds <= 0 || seconds > 604800 {
			return nil, false, fmt.Errorf("invalid gate timeout for %s", id)
		}
		fields := "{}"
		if m["flowWebhookFields"] != nil {
			data, err := json.Marshal(m["flowWebhookFields"])
			if err != nil {
				return nil, false, err
			}
			fields = string(data)
		}
		deadline, released, err := store.GateState(ctx, run, id, kind, now.Add(time.Duration(seconds*float64(time.Second))), fields)
		if err != nil {
			return nil, false, fmt.Errorf("load gate %s: %w", id, err)
		}
		if !released && !now.Before(deadline) {
			if kind != "wait" {
				return nil, false, fmt.Errorf("%s timed out waiting for %s", id, kind)
			}
			released = true
		}
		if released {
			out = append(out, id)
		} else {
			waiting = true
		}
	}
	return out, waiting, nil
}

func (s *Supervisor) bindWebhook(ctx context.Context, run string, activity *domain.Activity) error {
	if activity.Metadata["flowWebhookFields"] == nil {
		return nil
	}
	store, ok := s.executions.(interface {
		WebhookPayload(context.Context, string, string) (string, error)
	})
	if !ok {
		return fmt.Errorf("webhook storage unavailable")
	}
	payload, err := store.WebhookPayload(ctx, run, activity.ID)
	if err != nil {
		return fmt.Errorf("read released webhook: %w", err)
	}
	args := activity.Command.Arguments
	activity.Command.Arguments = append(args[:len(args):len(args)], "akoflow-webhook", payload)
	return nil
}
