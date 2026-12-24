// Package api provides the HTTP API server for vgw-manager.
package api

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/monobilisim/vgw-manager/services"
)

const apiPrefix = "/v1"

// Options configures who may call the API.
type Options struct {
	Listen string
	// Token, when set, is required as a bearer token on every route except /healthz.
	Token string
	// AllowedNetworks, when set, limits clients to these networks (CIDR) on every route.
	AllowedNetworks []string
}

// Check validates the options before the server starts. The API needs a token,
// allowed networks, or both; a non-loopback address needs allowed networks.
func (o Options) Check() error {
	if o.Token != "" && len(o.Token) < 32 {
		return errors.New("api token must be at least 32 characters (e.g. openssl rand -hex 32)")
	}
	if _, err := parseNetworks(o.AllowedNetworks); err != nil {
		return err
	}
	if o.Token == "" && len(o.AllowedNetworks) == 0 {
		return errors.New("set apiToken (or apiTokenFile), apiAllowedNetworks, or both")
	}
	host, _, err := net.SplitHostPort(o.Listen)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", o.Listen, err)
	}
	if ip := net.ParseIP(host); (ip == nil || !ip.IsLoopback()) && host != "localhost" && len(o.AllowedNetworks) == 0 {
		return fmt.Errorf("listen address %s is not loopback; set apiAllowedNetworks", o.Listen)
	}
	return nil
}

func parseNetworks(cidrs []string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return nil, fmt.Errorf("invalid network %q in apiAllowedNetworks", c)
		}
		out = append(out, n)
	}
	return out, nil
}

type handler struct{ svc *services.Service }

// Handler returns the routes wrapped in recovery, logging, the network check and the token check.
func Handler(svc *services.Service, o Options) http.Handler {
	h := &handler{svc: svc}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", handleHealth)

	mux.HandleFunc("GET "+apiPrefix+"/buckets", h.handleListBuckets)
	mux.HandleFunc("GET "+apiPrefix+"/buckets/{name}", h.handleGetBucket)
	mux.HandleFunc("POST "+apiPrefix+"/buckets", mutating(h.handleCreateBucket))
	mux.HandleFunc("DELETE "+apiPrefix+"/buckets/{name}", mutating(h.handleDeleteBucket))
	mux.HandleFunc("PUT "+apiPrefix+"/buckets/{name}/quota", mutating(h.handleSetQuota))
	mux.HandleFunc("POST "+apiPrefix+"/buckets/{name}/owner", mutating(h.handleChangeOwner))
	mux.HandleFunc("POST "+apiPrefix+"/buckets/{name}/public", mutating(h.handleMakePublic))
	mux.HandleFunc("POST "+apiPrefix+"/buckets/{name}/private", mutating(h.handleMakePrivate))

	mux.HandleFunc("GET "+apiPrefix+"/users", h.handleListUsers)
	mux.HandleFunc("GET "+apiPrefix+"/users/{access}", h.handleGetUser)
	mux.HandleFunc("POST "+apiPrefix+"/users", mutating(h.handleCreateUser))
	mux.HandleFunc("PATCH "+apiPrefix+"/users/{access}", mutating(h.handleUpdateUser))
	mux.HandleFunc("DELETE "+apiPrefix+"/users/{access}", mutating(h.handleDeleteUser))

	mux.HandleFunc("POST "+apiPrefix+"/provision", mutating(h.handleProvision))
	mux.HandleFunc("GET "+apiPrefix+"/audit", h.handleAudit)

	mux.HandleFunc("/", handleNotFound)

	nets, _ := parseNetworks(o.AllowedNetworks)
	return chain(mux, tokenMiddleware(o.Token), networkMiddleware(nets), loggingMiddleware, recoveryMiddleware)
}

// NewServer returns an *http.Server for the options with sensible timeouts.
func NewServer(svc *services.Service, o Options) *http.Server {
	return &http.Server{
		Addr:              o.Listen,
		Handler:           Handler(svc, o),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// tokenMiddleware requires "Authorization: Bearer <token>" when a token is set. /healthz is open.
func tokenMiddleware(token string) func(http.Handler) http.Handler {
	want := []byte("Bearer " + token)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if token != "" && r.URL.Path != "/healthz" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
				writeError(w, http.StatusUnauthorized, errors.New("invalid or missing bearer token"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// networkMiddleware refuses clients outside the allowed networks, by the
// connection's address (X-Forwarded-For is not trusted).
func networkMiddleware(nets []*net.IPNet) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if len(nets) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			ip := net.ParseIP(host)
			if ip == nil || !slices.ContainsFunc(nets, func(n *net.IPNet) bool { return n.Contains(ip) }) {
				writeError(w, http.StatusForbidden, fmt.Errorf("client %s is not in apiAllowedNetworks", host))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// handleHealth returns a simple health check response.
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleNotFound returns 404 for any unmatched route.
func handleNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, errNotFound)
}
