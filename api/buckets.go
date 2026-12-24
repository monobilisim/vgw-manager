package api

import (
	"net/http"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

// handleListBuckets returns the merged bucket list.
// Filters: ?customer=acme, ?noquota=true, ?public=true|false.
func (h *handler) handleListBuckets(w http.ResponseWriter, r *http.Request) {
	buckets, err := h.svc.ListBuckets()
	if err != nil {
		fail(w, err)
		return
	}
	q := r.URL.Query()
	out := []models.Bucket{}
	for _, b := range buckets {
		if c := q.Get("customer"); c != "" && services.CustomerOf(h.svc.Cfg.Limits.Naming, b.Name) != c {
			continue
		}
		if q.Get("noquota") == "true" && services.UsagePercent(b) >= 0 {
			continue
		}
		if v := q.Get("public"); v != "" && (v == "true") != b.Public {
			continue
		}
		out = append(out, b)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleGetBucket returns one bucket with its customer, usage and access.
func (h *handler) handleGetBucket(w http.ResponseWriter, r *http.Request) {
	b, err := h.svc.GetBucket(r.PathValue("name"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

// createBucketRequest is the JSON body for POST /v1/buckets. An empty quota
// uses limits.quota.default.
type createBucketRequest struct {
	Name    string `json:"name"`
	Quota   string `json:"quota"`
	NoQuota bool   `json:"noQuota"`
	Owner   string `json:"owner"`
}

// handleCreateBucket creates a bucket within the limits and optionally sets its owner.
func (h *handler) handleCreateBucket(w http.ResponseWriter, r *http.Request) {
	var req createBucketRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	svc := h.svcFor(r)
	res, err := svc.CreateBucket(models.BucketCreateRequest{Name: req.Name, Quota: req.Quota, Unlimited: req.NoQuota, Owner: req.Owner})
	if err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusCreated, res, res.Warnings)
}

// handleDeleteBucket deletes an empty bucket; non-empty buckets get 409.
func (h *handler) handleDeleteBucket(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	svc := h.svcFor(r)
	via, err := svc.DeleteBucket(name)
	if err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusOK, map[string]string{"bucket": name, "via": via}, nil)
}

// quotaRequest is the JSON body for PUT /v1/buckets/{name}/quota.
type quotaRequest struct {
	Quota   string `json:"quota"`
	NoQuota bool   `json:"noQuota"`
}

// handleSetQuota changes the ZFS quota within the limits.
func (h *handler) handleSetQuota(w http.ResponseWriter, r *http.Request) {
	var req quotaRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	svc := h.svcFor(r)
	res, err := svc.SetQuota(r.PathValue("name"), req.Quota, req.NoQuota)
	if err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusOK, res, res.Warnings)
}

// ownerRequest is the JSON body for POST /v1/buckets/{name}/owner. KeepPolicy
// defaults to true: the policy and public read ACL the gateway removes are applied again.
type ownerRequest struct {
	Owner      string `json:"owner"`
	KeepPolicy *bool  `json:"keepPolicy"`
}

// handleChangeOwner gives a bucket to another user.
func (h *handler) handleChangeOwner(w http.ResponseWriter, r *http.Request) {
	var req ownerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	keep := req.KeepPolicy == nil || *req.KeepPolicy
	name := r.PathValue("name")
	svc := h.svcFor(r)
	warnings, err := svc.ChangeOwner(name, req.Owner, keep)
	if err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusOK, map[string]any{"bucket": name, "owner": req.Owner, "warnings": warnings}, warnings)
}

// makePublicRequest is the optional JSON body for POST /v1/buckets/{name}/public.
type makePublicRequest struct {
	Owner string `json:"owner"`
}

// handleMakePublic applies the public-read policy.
func (h *handler) handleMakePublic(w http.ResponseWriter, r *http.Request) {
	var req makePublicRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	svc := h.svcFor(r)
	if err := svc.MakePublic(name, req.Owner); err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusOK, map[string]string{"bucket": name, "status": "public"}, nil)
}

// handleMakePrivate removes the policy and public ACL grants.
func (h *handler) handleMakePrivate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	svc := h.svcFor(r)
	changed, err := svc.MakePrivate(name)
	if err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusOK, map[string]any{"bucket": name, "status": "private", "changed": changed}, nil)
}

// handleAudit returns the audit findings, most severe first.
func (h *handler) handleAudit(w http.ResponseWriter, _ *http.Request) {
	findings, err := h.svc.Audit()
	if err != nil {
		fail(w, err)
		return
	}
	if findings == nil {
		findings = []services.Finding{}
	}
	writeJSON(w, http.StatusOK, findings)
}
