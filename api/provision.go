package api

import (
	"net/http"

	"github.com/monobilisim/vgw-manager/services"
)

// handleProvision creates a user and a bucket owned by it in one call.
func (h *handler) handleProvision(w http.ResponseWriter, r *http.Request) {
	var req services.ProvisionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	svc := h.svcFor(r)
	summary, err := svc.Provision(req)
	if err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusCreated, summary, summary.Warnings)
}
