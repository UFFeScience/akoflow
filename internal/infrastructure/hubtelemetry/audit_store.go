package hubtelemetry

import (
	"context"

	"github.com/UFFeScience/akoflow/internal/application/ports"
	"github.com/UFFeScience/akoflow/internal/domain/audit"
)

type AuditStore struct {
	ports.AuditStore
	Sender  *Sender
	Release string
}

func (s AuditStore) RecordAuditEvent(ctx context.Context, event audit.Event) error {
	return s.RecordAuditEventWithFailure(ctx, event, Failure{})
}

func (s AuditStore) RecordAuditEventWithFailure(ctx context.Context, event audit.Event, failure Failure) error {
	if err := s.AuditStore.RecordAuditEvent(ctx, event); err != nil {
		return err
	}
	s.Sender.recordAccess(event, s.Release, failure)
	if event.EventType == "mcp.request" && event.InternalFailure {
		s.Sender.recordInternalFailure(event, s.Release, "mcp.internal_error", event.Method, Failure{})
	}
	return nil
}
