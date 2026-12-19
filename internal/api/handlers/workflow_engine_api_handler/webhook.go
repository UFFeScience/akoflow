package workflow_engine_api_handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"unicode/utf8"
)

func readWebhook(r *http.Request, schema string) (string, error) {
	var fields map[string]string
	if err := json.Unmarshal([]byte(schema), &fields); err != nil || len(fields) == 0 {
		return "", fmt.Errorf("invalid webhook definition")
	}
	const maxBody = 16384
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(data) > maxBody || !utf8.Valid(data) {
		return "", fmt.Errorf("expected UTF-8 JSON up to 16 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return "", fmt.Errorf("expected a JSON object")
	}
	values := map[string]any{}
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == "" {
			return "", fmt.Errorf("unknown webhook field")
		}
		if _, ok := values[name]; ok {
			return "", fmt.Errorf("duplicate field %s", name)
		}
		var value any
		if err := dec.Decode(&value); err != nil || !matchesWebhookType(value, fields[name]) {
			return "", fmt.Errorf("field %s must be %s", name, fields[name])
		}
		values[name] = value
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return "", fmt.Errorf("incomplete JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", fmt.Errorf("expected a single JSON object")
	}
	for name := range fields {
		if _, ok := values[name]; !ok {
			return "", fmt.Errorf("missing required field %s", name)
		}
	}
	raw, err := json.Marshal(values)
	return string(raw), err
}
func matchesWebhookType(value any, kind string) bool {
	switch v := value.(type) {
	case string:
		return kind == "string"
	case bool:
		return kind == "boolean"
	case json.Number:
		if kind == "integer" {
			_, err := v.Int64()
			return err == nil
		}
		_, err := v.Float64()
		return kind == "number" && err == nil
	}
	return false
}
