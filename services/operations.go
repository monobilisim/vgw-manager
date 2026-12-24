package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/size"
)

// ListBuckets returns a merged list of ZFS and API buckets, sorted by name.
// ZFS buckets are enriched with real owner info from the VersityGW API (via ACL).
// Buckets that exist only in the API are added as placeholders.
// Returns an error when both listings fail or a bucket policy cannot be read.
func (s *Service) ListBuckets() ([]models.Bucket, error) {
	vgwService := s.VGW

	buckets, zfsErr := s.ListDatasets()
	if zfsErr != nil {
		buckets = []models.Bucket{}
	}

	apiBuckets, apiErr := vgwService.ListBuckets()
	if apiErr == nil {
		// Create map for fast lookup of ZFS buckets
		zfsMap := make(map[string]*models.Bucket)
		for i := range buckets {
			zfsMap[buckets[i].Name] = &buckets[i]
		}

		// Create map for API info
		apiMap := make(map[string]BucketInfo)
		for _, b := range apiBuckets {
			apiMap[b.Name] = b
		}

		// Update existing ZFS buckets with owner info
		for i := range buckets {
			if info, ok := apiMap[buckets[i].Name]; ok {
				if info.Owner != "" {
					buckets[i].Owner = info.Owner
				}
			}

			// Fetch TRUE owner from ACL
			trueOwner, err := vgwService.GetBucketOwner(buckets[i].Name)
			if err == nil && trueOwner != "" {
				buckets[i].Owner = trueOwner
			}

			buckets[i].Public, err = bucketIsPublic(vgwService, buckets[i].Name)
			if err != nil {
				return nil, fmt.Errorf("checking bucket %q policy: %w", buckets[i].Name, err)
			}
		}

		// Add buckets that exist in API but NOT in ZFS
		for _, apiBucket := range apiBuckets {
			if _, exists := zfsMap[apiBucket.Name]; !exists {
				newBucket := models.Bucket{
					Name:       apiBucket.Name,
					Mountpoint: "-",
					Quota:      "-",
					Used:       "-",
					Available:  "-",
					Owner:      apiBucket.Owner,
				}

				trueOwner, err := vgwService.GetBucketOwner(apiBucket.Name)
				if err == nil && trueOwner != "" {
					newBucket.Owner = trueOwner
				}

				newBucket.Public, err = bucketIsPublic(vgwService, apiBucket.Name)
				if err != nil {
					return nil, fmt.Errorf("checking bucket %q policy: %w", apiBucket.Name, err)
				}

				buckets = append(buckets, newBucket)
			}
		}
	} else if zfsErr != nil {
		// If both failed, then we have a real error
		return nil, fmt.Errorf("listing buckets: ZFS(%v) API(%v)", zfsErr, apiErr)
	}

	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].Name < buckets[j].Name
	})

	return buckets, nil
}

type bucketPolicy struct {
	Statements []bucketPolicyStatement `json:"Statement"`
}

type bucketPolicyStatement struct {
	Principal json.RawMessage `json:"Principal"`
}

// bucketIsPublic reports whether a bucket policy grants access to everyone.
// A missing policy or a policy limited to named principals is private.
func bucketIsPublic(vgwService *VersityGWService, name string) (bool, error) {
	policy, err := vgwService.GetBucketPolicy(name)
	if err == nil {
		return policyGrantsPublicAccess(policy)
	}
	if IsNotFound(err) {
		return false, nil
	}
	return false, err
}

func policyGrantsPublicAccess(policy string) (bool, error) {
	var document bucketPolicy
	if err := json.Unmarshal([]byte(policy), &document); err != nil {
		return false, fmt.Errorf("parsing bucket policy: %w", err)
	}

	for _, statement := range document.Statements {
		var principal string
		if json.Unmarshal(statement.Principal, &principal) == nil && principal == "*" {
			return true, nil
		}

		var principals map[string]json.RawMessage
		if json.Unmarshal(statement.Principal, &principals) == nil {
			for _, value := range principals {
				if json.Unmarshal(value, &principal) == nil && principal == "*" {
					return true, nil
				}

				var values []string
				if json.Unmarshal(value, &values) == nil {
					for _, value := range values {
						if value == "*" {
							return true, nil
						}
					}
				}
			}
		}

		var principalList []string
		if json.Unmarshal(statement.Principal, &principalList) == nil {
			for _, principal := range principalList {
				if principal == "*" {
					return true, nil
				}
			}
		}
	}

	return false, nil
}

// DeleteBucket deletes an empty bucket and returns where it lived ("zfs" or
// "api"). Non-empty buckets fail with ErrBucketNotEmpty and are left intact.
func (s *Service) DeleteBucket(name string) (string, error) {
	if err := validateBucketName(name); err != nil {
		return "", err
	}
	vgwService := s.VGW

	if _, err := s.GetDataset(name); err != nil {
		if !errors.Is(err, ErrBucketNotFound) {
			return "", err
		}
		// Not a dataset here: VersityGW itself refuses non-empty buckets with 409.
		if err := vgwService.DeleteBucket(name); err != nil {
			if hasStatus(err, http.StatusConflict) {
				return "", fmt.Errorf("%w: %w", ErrBucketNotEmpty, err)
			}
			return "", err
		}
		return "api", nil
	}

	if err := s.destroyDataset(name); err != nil {
		return "", err
	}
	if err := vgwService.DeleteBucket(name); err != nil && !IsNotFound(err) {
		return "", fmt.Errorf("ZFS dataset destroyed but API delete failed: %w", err)
	}
	return "zfs", nil
}

// CreateBucket creates the ZFS dataset and assigns its owner; the
// dataset is destroyed again when the owner cannot be set.
func (s *Service) CreateBucket(req models.BucketCreateRequest) error {
	if err := validateBucketName(req.Name); err != nil {
		return err
	}
	if req.Owner != "" && !validAccessKey(req.Owner) {
		return fmt.Errorf("%w: invalid owner access key", ErrInvalidInput)
	}
	var quota int64
	if req.Quota != "" {
		q, err := size.Parse(req.Quota)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		quota = q
	}
	if err := s.createDataset(req.Name, quota); err != nil {
		return err
	}
	if req.Owner == "" {
		return nil
	}
	if err := s.VGW.ChangeBucketOwner(req.Name, req.Owner); err != nil {
		if rbErr := s.destroyDataset(req.Name); rbErr != nil {
			return fmt.Errorf("failed to set bucket owner: %w (rollback failed, dataset %s left in place: %v)", err, req.Name, rbErr)
		}
		return fmt.Errorf("failed to set bucket owner, bucket creation rolled back: %w", err)
	}
	return nil
}

// ChangeOwner gives a bucket to another user.
func (s *Service) ChangeOwner(bucket, owner string) error {
	return s.VGW.ChangeBucketOwner(bucket, owner)
}

// MakePublic resolves the bucket owner (if empty), generates a public
// read policy, and applies it via the VersityGW API.
func (s *Service) MakePublic(name, owner string) error {
	if err := validateBucketName(name); err != nil {
		return err
	}
	if owner == "" {
		var err error
		owner, err = s.VGW.GetBucketOwner(name)
		if err != nil || owner == "" {
			return fmt.Errorf("failed to resolve owner for policy generation")
		}
	}
	policy, err := GeneratePublicPolicy(name, owner)
	if err != nil {
		return err
	}
	if err := s.VGW.SetBucketPolicy(name, policy); err != nil {
		return fmt.Errorf("failed to make bucket public: %w", err)
	}
	return nil
}

// MakePrivate removes the bucket policy.
func (s *Service) MakePrivate(name string) error {
	return s.VGW.DeleteBucketPolicy(name)
}

// CreateUser creates a gateway account.
func (s *Service) CreateUser(req models.UserCreateRequest) error {
	return s.VGW.CreateUser(req)
}

// UpdateUser changes the secret and/or role of an account.
func (s *Service) UpdateUser(req models.UserUpdateRequest) error {
	return s.VGW.UpdateUser(req)
}

// DeleteUser deletes a gateway account. Its buckets keep it as owner.
func (s *Service) DeleteUser(access string) error {
	return s.VGW.DeleteUser(access)
}
