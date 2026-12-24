package services

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"github.com/monobilisim/vgw-manager/models"
)

// ProvisionRequest holds the parameters for provisioning a user and bucket.
type ProvisionRequest struct {
	Access string `json:"access"`
	Secret string `json:"secret"`
	Role   string `json:"role"`

	UserID    int `json:"userID"`
	GroupID   int `json:"groupID"`
	ProjectID int `json:"projectID"`

	Bucket string `json:"bucket"`
	Quota  string `json:"quota"`
	Owner  string `json:"owner"`
}

// ProvisionSummary holds the result of a provisioning operation.
type ProvisionSummary struct {
	Access string `json:"access"`
	Secret string `json:"secret"`
	Role   string `json:"role"`

	UserID    int `json:"userID"`
	GroupID   int `json:"groupID"`
	ProjectID int `json:"projectID"`

	Bucket     string `json:"bucket"`
	Quota      string `json:"quota"`
	QuotaBytes int64  `json:"quotaBytes"`
	Owner      string `json:"owner"`

	SecretGenerated bool     `json:"secretGenerated"`
	Warnings        []string `json:"warnings,omitempty"`
}

// Provision creates a user, creates a bucket, and sets the bucket owner.
func (s *Service) Provision(req ProvisionRequest) (ProvisionSummary, error) {
	summary := ProvisionSummary{}

	if req.Access == "" {
		return summary, fmt.Errorf("%w: access key is required (use --access)", ErrInvalidInput)
	}
	if !validAccessKey(req.Access) {
		return summary, fmt.Errorf("%w: invalid access key", ErrInvalidInput)
	}
	if req.Role != "admin" && req.Role != "user" && req.Role != "userplus" {
		return summary, fmt.Errorf("%w: role must be admin, user, or userplus", ErrInvalidInput)
	}
	if req.Bucket == "" {
		return summary, fmt.Errorf("%w: bucket name is required", ErrInvalidInput)
	}
	if req.Owner == "" {
		req.Owner = req.Access
	}
	if !validAccessKey(req.Owner) {
		return summary, fmt.Errorf("%w: invalid owner access key", ErrInvalidInput)
	}
	if req.Owner != req.Access {
		if _, err := s.Users.GetUser(req.Owner); err != nil {
			return summary, fmt.Errorf("%w: owner %s does not exist", ErrInvalidInput, req.Owner)
		}
	}
	quota, warnings, err := s.prepareBucket(models.BucketCreateRequest{Name: req.Bucket, Quota: req.Quota})
	if err != nil {
		return summary, err
	}

	secretGenerated := false
	if req.Secret == "" {
		req.Secret = GenerateSecretKey()
		secretGenerated = true
	}

	vgwService := s.VGW

	userReq := models.UserCreateRequest{
		Access:    req.Access,
		Secret:    req.Secret,
		Role:      req.Role,
		UserID:    req.UserID,
		GroupID:   req.GroupID,
		ProjectID: req.ProjectID,
	}

	if err := s.CreateUser(userReq); err != nil {
		return summary, fmt.Errorf("failed to create user: %w", err)
	}

	if err := s.createBucket(req.Bucket, quota, req.Owner); err != nil {
		if rbErr := vgwService.DeleteUser(req.Access); rbErr != nil {
			return summary, fmt.Errorf("failed to create bucket: %w (rollback failed, user %s left in place: %v)", err, req.Access, rbErr)
		}
		return summary, fmt.Errorf("failed to create bucket, user creation rolled back: %w", err)
	}

	summary = ProvisionSummary{
		Access:          req.Access,
		Secret:          req.Secret,
		Role:            req.Role,
		UserID:          req.UserID,
		GroupID:         req.GroupID,
		ProjectID:       req.ProjectID,
		Bucket:          req.Bucket,
		Quota:           quotaText(quota),
		QuotaBytes:      quota,
		Owner:           req.Owner,
		SecretGenerated: secretGenerated,
		Warnings:        warnings,
	}

	return summary, nil
}

// GenerateSecretKey generates a random base64-encoded secret key.
func GenerateSecretKey() string {
	b := make([]byte, 48)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}
