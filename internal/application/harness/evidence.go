package harness

// Evidence is a bounded sample of runtime data, not instructions for the agent.
type Evidence struct {
	Name    string         `json:"name"`
	Status  string         `json:"status"`
	Seconds float64        `json:"seconds"`
	Log     string         `json:"log,omitempty"`
	Files   []EvidenceFile `json:"files,omitempty"`
}

type EvidenceFile struct {
	Name    string `json:"name"`
	Bytes   int64  `json:"bytes"`
	Preview string `json:"preview,omitempty"`
}
