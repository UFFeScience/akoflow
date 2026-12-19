package server_connector_workflow

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
)

type Client interface {
	Create(host string, port string, base64FileContent string) error
}

type Workflow struct {
	client *http.Client
}

func New() *Workflow {
	return &Workflow{
		client: &http.Client{},
	}
}

func NewWithClient(client *http.Client) *Workflow {
	if client == nil {
		client = http.DefaultClient
	}
	return &Workflow{client: client}
}

type RequestPostRunWorkflowConnector struct {
	Workflow string `json:"workflow"`
}

type ResponsePostRunWorkflowConnector struct {
	Workflow string `json:"workflow"`
	Message  string `json:"message"`
}

func (w *Workflow) Create(host string, port string, base64FileContent string) error {
	payload := RequestPostRunWorkflowConnector{
		Workflow: base64FileContent,
	}

	payloadJSON, _ := json.Marshal(payload) // a string-only DTO cannot fail JSON encoding

	req, err := http.NewRequest("POST", "http://"+host+":"+port+"/akoflow-server/workflow/", bytes.NewBuffer(payloadJSON))
	if err != nil {
		return fmt.Errorf("create workflow request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("send workflow request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return w.importDefinition(host, port, base64FileContent)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("workflow request failed with status %s", resp.Status)
	}

	var result ResponsePostRunWorkflowConnector
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode workflow response: %w", err)
	}
	return nil
}

func (w *Workflow) importDefinition(host, port, content string) error {
	source, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		return fmt.Errorf("decode workflow YAML: %w", err)
	}
	endpoint := "http://" + net.JoinHostPort(host, port) + "/akoflow-api/workflow-definitions/import/"
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(source))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/yaml")
	if token := os.Getenv("AKOFLOW_API_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var result struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("workflow import %s: %w", resp.Status, err)
	}
	if resp.StatusCode != http.StatusCreated || result.ID == "" {
		return fmt.Errorf("workflow import %s: %s", resp.Status, result.Error)
	}
	fmt.Printf("Imported workflow %s. Select a plan to execute it.\n", result.ID)
	return nil
}
