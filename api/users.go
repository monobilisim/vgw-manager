package api

import (
	"errors"
	"net/http"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

// maskSecret replaces the secret field with "***" unless showSecrets is true.
func maskSecret(user models.User, showSecrets bool) models.User {
	if !showSecrets {
		user.Secret = "***"
	}
	return user
}

// handleListUsers returns all users. Secrets are masked unless ?showSecrets=true.
func (h *handler) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.svc.Users.ListUsers()
	if err != nil {
		fail(w, err)
		return
	}
	showSecrets := r.URL.Query().Get("showSecrets") == "true"
	masked := make([]models.User, len(users))
	for i, u := range users {
		masked[i] = maskSecret(u, showSecrets)
	}
	writeJSON(w, http.StatusOK, masked)
}

// handleGetUser returns a single user. Secret is masked unless ?showSecrets=true.
func (h *handler) handleGetUser(w http.ResponseWriter, r *http.Request) {
	user, err := h.svc.Users.GetUser(r.PathValue("access"))
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, maskSecret(*user, r.URL.Query().Get("showSecrets") == "true"))
}

// createUserRequest is the JSON body for POST /v1/users. An empty secret is generated.
type createUserRequest struct {
	Access    string `json:"access"`
	Secret    string `json:"secret"`
	Role      string `json:"role"`
	UserID    int    `json:"userID"`
	GroupID   int    `json:"groupID"`
	ProjectID int    `json:"projectID"`
}

// handleCreateUser creates a user and returns its secret.
func (h *handler) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	generated := req.Secret == ""
	if generated {
		req.Secret = services.GenerateSecretKey()
	}
	svc := h.svcFor(r)
	err := svc.CreateUser(models.UserCreateRequest{
		Access: req.Access, Secret: req.Secret, Role: req.Role,
		UserID: req.UserID, GroupID: req.GroupID, ProjectID: req.ProjectID,
	})
	if err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusCreated, map[string]any{"access": req.Access, "secret": req.Secret, "role": req.Role, "secretGenerated": generated}, nil)
}

// updateUserRequest is the JSON body for PATCH /v1/users/{access}.
type updateUserRequest struct {
	Secret    string `json:"secret"`
	NewSecret bool   `json:"newSecret"`
	Role      string `json:"role"`
}

// handleUpdateUser changes a user's secret and/or role.
func (h *handler) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	var req updateUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.NewSecret {
		if req.Secret != "" {
			writeError(w, http.StatusBadRequest, errors.New("use either secret or newSecret"))
			return
		}
		req.Secret = services.GenerateSecretKey()
	}
	if req.Secret == "" && req.Role == "" {
		writeError(w, http.StatusBadRequest, errors.New("nothing to change: give secret, newSecret or role"))
		return
	}
	access := r.PathValue("access")
	svc := h.svcFor(r)
	if err := svc.UpdateUser(models.UserUpdateRequest{Access: access, Secret: req.Secret, Role: req.Role}); err != nil {
		fail(w, err)
		return
	}
	res := map[string]string{"access": access}
	if req.Secret != "" {
		res["secret"] = req.Secret
	}
	if req.Role != "" {
		res["role"] = req.Role
	}
	done(w, svc, http.StatusOK, res, nil)
}

// handleDeleteUser deletes a user; warnings name the buckets it still owns.
func (h *handler) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	access := r.PathValue("access")
	svc := h.svcFor(r)
	warnings, err := svc.DeleteUser(access)
	if err != nil {
		fail(w, err)
		return
	}
	done(w, svc, http.StatusOK, map[string]any{"access": access, "status": "deleted", "warnings": warnings}, warnings)
}
