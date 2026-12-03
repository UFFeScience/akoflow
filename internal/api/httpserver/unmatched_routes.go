package httpserver

import (
	"errors"
	"net/http"
	"strings"

	"github.com/UFFeScience/akoflow/internal/operationerror"
)

func jsonUnmatchedRoutes(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/akoflow-api/") {
			handler, pattern := mux.Handler(r)
			if pattern == "" {
				handler.ServeHTTP(&unmatchedRouteResponse{ResponseWriter: w}, r)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

type unmatchedRouteResponse struct {
	http.ResponseWriter
	encoded bool
}

func (w *unmatchedRouteResponse) WriteHeader(status int) {
	var code string
	switch status {
	case http.StatusNotFound:
		code = "route_not_found"
	case http.StatusMethodNotAllowed:
		code = "method_not_allowed"
	default:
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.encoded = true
	err := operationerror.Wrap(errors.New(http.StatusText(status)), code, "request", "", false, "Check the API path and HTTP method.")
	operationerror.WriteHTTP(w.ResponseWriter, status, err)
}

func (w *unmatchedRouteResponse) Write(body []byte) (int, error) {
	if w.encoded {
		return len(body), nil
	}
	return w.ResponseWriter.Write(body)
}
