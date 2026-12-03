package operationerror

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
)

var errNotFound = errors.New("Not Found")

func MissingResource(resource, id, listPath string) error {
	details := Details{
		Code: resource + "_not_found", Stage: "request",
		Resource: resource, EntityID: Sanitize(id),
		NextAction: "List available resources with GET " + listPath + " and check the requested ID.",
	}
	return &Failure{Details: details, Cause: errNotFound}
}

func WriteHTTP(w http.ResponseWriter, status int, err error) {
	message := http.StatusText(status)
	if err != nil {
		message = Sanitize(err.Error())
	}
	details := Describe(err)
	if status == http.StatusNotFound && details.Code == "operation_failed" {
		details.Code = "not_found"
		details.NextAction = "Check the requested resource or API route."
	}
	details.CorrelationID = "error-" + uuid.NewString()
	w.Header().Set("X-Akoflow-Error-ID", details.CorrelationID)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": message, "details": details})
}
