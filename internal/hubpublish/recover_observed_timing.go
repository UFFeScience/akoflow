package hubpublish

import (
	"context"

	"github.com/UFFeScience/akoflow/internal/domain"
)

func (m *Manager) recoverObservedTiming(ctx context.Context, workflow domain.WorkflowDefinition, source WorkflowSource, localYAML []byte) WorkflowSource {
	if source.URI == "" || source.Hash == "" {
		return source
	}
	definition, err := m.WorkflowDefinition(ctx, source.URI)
	if err != nil || definition.Hash != source.Hash || definition.Version != source.Version ||
		definition.PublicationID != source.PublicationID || definition.origin != source.HubOrigin ||
		!sameTimingDefinition(definition.YAML, string(localYAML), workflow.Name) {
		return source
	}
	timing := withObservedAverages(nil, workflow.Version, m.observedAverages(ctx, definition))
	if timing == nil || len(timing.Observed) == 0 {
		return source
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.state.WorkflowSources[workflow.Version.ID]
	if current.Hash != source.Hash || current.HubOrigin != source.HubOrigin {
		return source
	}
	current.Timing = timing
	current.LocalHash = digest(localYAML)
	m.state.WorkflowSources[workflow.Version.ID] = current
	if err := m.persistLocked(); err != nil {
		m.state.WorkflowSources[workflow.Version.ID] = source
		return source
	}
	return current
}

func (m *Manager) resolvePlanningSource(ctx context.Context, workflow domain.WorkflowDefinition) (WorkflowSource, bool) {
	m.mu.Lock()
	source := m.state.WorkflowSources[workflow.Version.ID]
	origin := m.state.HubURL
	m.mu.Unlock()
	if source.HubOrigin != origin || source.PublicationID == "" || source.Version < 1 {
		return WorkflowSource{}, false
	}
	yaml, err := timingDefinitionYAML(workflow)
	if err != nil {
		return WorkflowSource{}, false
	}
	matchesStoredHash := source.LocalHash != "" && digest(yaml) == source.LocalHash
	if source.Timing == nil || len(source.Timing.Observed) == 0 {
		if !matchesStoredHash && source.Timing != nil {
			return WorkflowSource{}, false
		}
		if source.Reference == nil {
			source = m.recoverObservedTiming(ctx, workflow, source, yaml)
		}
	}
	if !matchesStoredHash && (source.Timing == nil || len(source.Timing.Observed) == 0) {
		return WorkflowSource{}, false
	}
	return source, matchesStoredHash
}
