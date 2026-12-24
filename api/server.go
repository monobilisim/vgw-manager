// Package api provides the HTTP API server for vgw-manager.
package api

import (
	"net/http"
	"time"

	"github.com/monobilisim/vgw-manager/services"
)

type handler struct{ svc *services.Service }

const apiPrefix = "/v1"

// NewServer creates an *http.Server with all routes registered and
// sensible timeouts. The token is required for all routes except /healthz.
func NewServer(svc *services.Service, token string) *http.Server {
	h := &handler{svc: svc}
	mux := http.NewServeMux()

	// Health check — no auth required.
	mux.HandleFunc("GET /healthz", handleHealth)

	// Bucket routes.
	mux.HandleFunc("GET "+apiPrefix+"/buckets", h.handleListBuckets)
	mux.HandleFunc("POST "+apiPrefix+"/buckets", mutating(h.handleCreateBucket))
	mux.HandleFunc("DELETE "+apiPrefix+"/buckets/{name}", mutating(h.handleDeleteBucket))
	mux.HandleFunc("POST "+apiPrefix+"/buckets/{name}/public", mutating(h.handleMakePublic))
	mux.HandleFunc("POST "+apiPrefix+"/buckets/{name}/private", mutating(h.handleMakePrivate))

	// User routes.
	mux.HandleFunc("GET "+apiPrefix+"/users", h.handleListUsers)
	mux.HandleFunc("GET "+apiPrefix+"/users/{access}", h.handleGetUser)
	mux.HandleFunc("POST "+apiPrefix+"/users", mutating(h.handleCreateUser))
	mux.HandleFunc("DELETE "+apiPrefix+"/users/{access}", mutating(h.handleDeleteUser))

	// Provision route.
	mux.HandleFunc("POST "+apiPrefix+"/provision", mutating(h.handleProvision))

	// Catch-all for unknown routes → 404.
	mux.HandleFunc("/", handleNotFound)

	handler := chain(
		mux,
		recoveryMiddleware,
		loggingMiddleware,
		authMiddleware(token),
	)

	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// handleHealth returns a simple health check response. No auth required.
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleNotFound returns 404 for any unmatched route.
func handleNotFound(w http.ResponseWriter, r *http.Request) {
	// Go 1.22 ServeMux already returns 405 for wrong-method matches on
	// registered patterns; this catches truly unknown paths.
	writeError(w, http.StatusNotFound, errNotFound)
}
