package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/monobilisim/vgw-manager/services"
)

// Sentinel errors.
var (
	errNotFound            = errors.New("not found")
	errInternalServerError = errors.New("internal server error")
)

// fail answers a service error with its HTTP status: 400 for invalid input,
// 404 for a missing bucket, 409 for a non-empty bucket, else 500.
func fail(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, services.ErrInvalidInput):
		status = http.StatusBadRequest
	case errors.Is(err, services.ErrBucketNotFound), services.IsNotFound(err):
		status = http.StatusNotFound
	case errors.Is(err, services.ErrBucketNotEmpty), errors.Is(err, services.ErrUserOwnsBuckets):
		status = http.StatusConflict
	}
	if status != http.StatusInternalServerError {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeError(w, status, err)
}

// svcFor returns the service for a request: a dry-run copy with ?dryRun=true.
func (h *handler) svcFor(r *http.Request) *services.Service {
	if r.URL.Query().Get("dryRun") == "true" {
		return h.svc.DryRun()
	}
	return h.svc
}

// done answers a change: the planned actions for a dry run, otherwise v with status.
func done(w http.ResponseWriter, svc *services.Service, status int, v any, warnings []string) {
	if svc.IsDryRun() {
		writeJSON(w, http.StatusOK, map[string]any{"dryRun": true, "actions": svc.Planned(), "warnings": warnings})
		return
	}
	writeJSON(w, status, v)
}

// writeJSON encodes v as JSON and writes it with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeError writes a JSON error body: {"error": "message"}.
// Errors wrapping services.ErrInvalidInput are client errors (400). Other
// 500s are logged server-side and answered with a generic message so gateway
// responses and file paths are not leaked to clients.
func writeError(w http.ResponseWriter, status int, err error) {
	if errors.Is(err, services.ErrInvalidInput) {
		if status == http.StatusInternalServerError {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if status == http.StatusInternalServerError {
		slog.Error("request failed", "error", err)
		err = errInternalServerError
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// decodeJSON reads a JSON body with a 1MB limit and disallows unknown fields.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		// io.EOF means an empty body, which optional bodies (make-public) allow.
		writeError(w, http.StatusBadRequest, err)
		return false
	}
	return true
}
