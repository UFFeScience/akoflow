package hubpublish

import "net/http"

func (m *Manager) serveWorkflowDefinition(w http.ResponseWriter, r *http.Request) {
	var input struct {
		URI string `json:"uri"`
	}
	if err := decodeRequest(w, r, &input); err != nil {
		respond(w, nil, err)
		return
	}
	value, err := m.WorkflowDefinition(r.Context(), input.URI)
	if err == nil {
		value.DefaultReference, err = m.chooseImportReference(r.Context(), value, value.Hash, "", nil)
		value.ObservedAverages = m.observedAverages(r.Context(), value)
	}
	respond(w, value, err)
}
