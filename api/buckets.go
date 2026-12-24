package api

import (
	"errors"
	"net/http"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

// handleListBuckets returns the merged ZFS+API bucket list as JSON.
func (h *handler) handleListBuckets(w http.ResponseWriter, _ *http.Request) {
	buckets, err := h.svc.ListBuckets()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, buckets)
}

// createBucketRequest is the JSON body for POST /v1/buckets. An empty quota
// uses limits.quota.default.
type createBucketRequest struct {
	Name    string `json:"name"`
	Quota   string `json:"quota"`
	NoQuota bool   `json:"noQuota"`
	Owner   string `json:"owner"`
}

// handleCreateBucket creates a ZFS bucket within the limits and optionally sets its owner.
func (h *handler) handleCreateBucket(w http.ResponseWriter, r *http.Request) {
	var req createBucketRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, errBucketNameRequired)
		return
	}
	warnings, err := h.svc.CreateBucket(models.BucketCreateRequest{
		Name: req.Name, Quota: req.Quota, Unlimited: req.NoQuota, Owner: req.Owner,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"name":     req.Name,
		"owner":    req.Owner,
		"warnings": warnings,
	})
}

// handleDeleteBucket deletes an empty bucket; non-empty buckets get 409.
func (h *handler) handleDeleteBucket(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		writeError(w, http.StatusBadRequest, errBucketNameRequired)
		return
	}

	via, err := h.svc.DeleteBucket(name)
	if errors.Is(err, services.ErrBucketNotEmpty) {
		writeError(w, http.StatusConflict, services.ErrBucketNotEmpty)
		return
	}
	if services.IsNotFound(err) {
		writeError(w, http.StatusNotFound, errNotFound)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"bucket": name,
		"via":    via,
	})
}

// makePublicRequest is the optional JSON body for POST /v1/buckets/{name}/public.
type makePublicRequest struct {
	Owner string `json:"owner"`
}

// handleMakePublic makes a bucket public (read-only for everyone).
func (h *handler) handleMakePublic(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		writeError(w, http.StatusBadRequest, errBucketNameRequired)
		return
	}

	var req makePublicRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if err := h.svc.MakePublic(name, req.Owner); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"bucket": name,
		"status": "public",
	})
}

// handleMakePrivate removes the public policy from a bucket.
func (h *handler) handleMakePrivate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		writeError(w, http.StatusBadRequest, errBucketNameRequired)
		return
	}

	if err := h.svc.MakePrivate(name); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"bucket": name,
		"status": "private",
	})
}
