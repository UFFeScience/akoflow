package server_connector_workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
)

func (w *Workflow) ReleaseGate(ctx context.Context, host, port, run, activity string, payload ...string) error {
	for _, id := range []string{run, activity} {
		if strings.TrimSpace(id) == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
			return fmt.Errorf("invalid run or activity identifier")
		}
	}
	endpoint := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/akoflow-api/execution-runs/" + run + "/activities/" + activity + "/release/"}
	data := ""
	if len(payload) > 0 {
		data = payload[0]
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(data))
	if err != nil {
		return err
	}
	if data != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token := os.Getenv("AKOFLOW_API_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var result struct {
		Released bool   `json:"released"`
		Error    string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("release %s: %w", resp.Status, err)
	}
	if resp.StatusCode != http.StatusOK || !result.Released {
		return fmt.Errorf("release %s: %s", resp.Status, result.Error)
	}
	return nil
}
