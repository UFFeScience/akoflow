package hubpublish

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	apirequests "github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/domain"
)

func (m *Manager) ImportWorkflow(ctx context.Context, uri, name string) (json.RawMessage, error) {
	return m.importWorkflow(ctx, uri, name, "", "", nil)
}

func (m *Manager) importWorkflow(ctx context.Context, uri, name, expectedHash, editedYAML string, selected *ExecutionReference) (json.RawMessage, error) {
	if m.options.ReadOnly {
		return nil, failure(403, "read_only", "Read-only instances cannot import workflows.")
	}
	definition, err := m.WorkflowDefinition(ctx, uri)
	if err != nil {
		return nil, err
	}
	if expectedHash != "" && expectedHash != definition.Hash {
		return nil, failure(409, "workflow_source_changed", "The reviewed Hub definition changed. Reload the source before importing.")
	}
	if editedYAML != "" && expectedHash == "" {
		return nil, failure(422, "workflow_source_required", "Review a Hub version before importing an edited copy.")
	}
	choice, err := m.chooseImportReference(ctx, definition, expectedHash, editedYAML, selected)
	if err != nil {
		return nil, err
	}
	var averages map[string]observedAverage
	if editedYAML == "" && selected == nil {
		averages = m.observedAverages(ctx, definition)
	}
	yaml := definition.YAML
	if editedYAML != "" {
		yaml = editedYAML
	}
	path := "/workflow-definitions/import/"
	if name != "" {
		path += "?" + url.Values{"name": {name}}.Encode()
	}
	data, err := m.sourceRequest(ctx, http.MethodPost, path, []byte(yaml), "application/yaml")
	if err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return nil, failure(502, "source_invalid", "The daemon returned an invalid workflow import response.")
	}
	var imported domain.WorkflowDefinition
	publicationID, version := definition.PublicationID, definition.Version
	if version > 0 && json.Unmarshal(data, &imported) == nil && imported.Version.ID != "" {
		localYAML, err := apirequests.FromDomain(imported).YAML()
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		if m.state.WorkflowSources == nil {
			m.state.WorkflowSources = make(map[string]WorkflowSource)
		}
		localHash, executedHash := "", ""
		if editedYAML == "" {
			localHash = digest(localYAML)
			executedHash, err = workflowChecksum(imported, true)
			if err != nil {
				m.mu.Unlock()
				return nil, err
			}
		}
		source := WorkflowSource{
			PublicationID: publicationID, Version: version, Hash: definition.Hash, LocalHash: localHash,
			HubOrigin: definition.origin, URI: definition.URI,
			ExecutedHash: executedHash,
		}
		if choice != nil {
			source.Reference = &choice.ExecutionReference
			source.ReferencePath = choice.publicationPath()
			if editedYAML == "" {
				source.Timing = importedTiming(imported.Version, *choice)
			}
		}
		if len(averages) > 0 {
			names := make(map[string]int)
			for _, activity := range imported.Version.Activities {
				names[activity.Name]++
			}
			if source.Timing == nil {
				source.Timing = &importedActivityTiming{}
			}
			source.Timing.Observed = make(map[string]observedAverage)
			for _, activity := range imported.Version.Activities {
				average := averages[activity.Name]
				if names[activity.Name] == 1 && average.Seconds > 0 && average.Runs > 0 {
					source.Timing.Observed[activity.ID] = average
				}
			}
		}
		m.state.WorkflowSources[imported.Version.ID] = source
		saveErr := m.persistLocked()
		m.mu.Unlock()
		if saveErr != nil {
			return nil, saveErr
		}
	}
	return json.RawMessage(data), nil
}

func (m *Manager) chooseImportReference(ctx context.Context, definition WorkflowDefinition, hash, editedYAML string, selected *ExecutionReference) (*executionReferenceChoice, error) {
	if selected == nil && (editedYAML != "" || definition.PublicationID == "" || definition.Version < 1) {
		return nil, nil
	}
	if selected != nil && (hash == "" || definition.PublicationID == "" || !validImportReference(*selected)) {
		return nil, failure(422, "invalid_execution_reference", "Select an execution from the reviewed Hub version.")
	}
	references, err := m.importReferences(ctx, definition)
	if err != nil {
		if selected == nil {
			return nil, nil
		}
		return nil, err
	}
	for _, reference := range references {
		if selected != nil && reference.ExecutionReference == *selected {
			return &reference, nil
		}
		if selected == nil && validImportReference(reference.ExecutionReference) && len(reference.Activities) > 0 {
			return &reference, nil
		}
	}
	if selected != nil {
		return nil, failure(422, "invalid_execution_reference", "This execution is no longer eligible. Choose another reference.")
	}
	return nil, nil
}

func (m *Manager) importReferences(ctx context.Context, definition WorkflowDefinition) ([]executionReferenceChoice, error) {
	path := fmt.Sprintf("/publications/%s/versions/%d/execution-references", definition.PublicationID, definition.Version)
	var references []executionReferenceChoice
	err := m.historyRequest(ctx, definition.origin, http.MethodGet, path, nil, &references)
	return references, err
}

func validImportReference(reference ExecutionReference) bool {
	return len(reference.ExperimentID) > 0 && len(reference.ExperimentID) <= 128 &&
		len(reference.RunID) > 0 && len(reference.RunID) <= 128
}

func (reference executionReferenceChoice) publicationPath() string {
	if strings.HasPrefix(reference.Path, "/u/") || strings.HasPrefix(reference.Path, "/o/") || strings.HasPrefix(reference.Path, "/a/") {
		return reference.Path
	}
	return ""
}

func (m *Manager) sourceRequest(ctx context.Context, method, path string, body []byte, contentType string) ([]byte, error) {
	if m.options.Source == nil {
		return nil, failure(503, "source_unavailable", "The workflow API is unavailable.")
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://akoflow.internal/akoflow-api"+path, bytes.NewReader(body))
	if err != nil {
		return nil, failure(422, "source_invalid", "Choose a valid workflow.")
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response := &snapshotResponse{header: http.Header{}}
	m.options.Source.ServeHTTP(response, request)
	if response.status < 200 || response.status >= 300 || response.overflow {
		status := response.status
		if status < 400 || status > 599 {
			status = 502
		}
		if status == http.StatusConflict {
			var conflict struct {
				ExistingID string `json:"existingId"`
			}
			if json.Unmarshal(response.data.Bytes(), &conflict) == nil && conflict.ExistingID != "" {
				return nil, &apiError{Status: status, Code: "workflow_exists", Message: "This workflow name is already in use.", ExistingID: conflict.ExistingID}
			}
		}
		return nil, failure(status, "workflow_source_rejected", "The workflow API rejected this request. Review the definition or choose another name.")
	}
	return response.data.Bytes(), nil
}

func (m *Manager) serveImportWorkflow(w http.ResponseWriter, r *http.Request) {
	var input struct {
		URI          string              `json:"uri"`
		Name         string              `json:"name,omitempty"`
		ExpectedHash string              `json:"expectedHash,omitempty"`
		Reference    *ExecutionReference `json:"reference,omitempty"`
		YAML         string              `json:"yaml,omitempty"`
	}
	if err := decodeBoundedRequest(w, r, &input, 16<<20); err != nil {
		respond(w, nil, err)
		return
	}
	value, err := m.importWorkflow(r.Context(), input.URI, input.Name, input.ExpectedHash, input.YAML, input.Reference)
	respond(w, value, err)
}
