package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"

	"github.com/monobilisim/vgw-manager/models"
)

// ListBuckets merges the ZFS datasets with the gateway's bucket list, sorted by name.
// Owners come from the admin bucket list; buckets that exist only in the gateway
// are added with Dataset false. Fails when both listings fail or a bucket's
// access cannot be read.
func (s *Service) ListBuckets() ([]models.Bucket, error) {
	buckets, zfsErr := s.ListDatasets()
	if zfsErr != nil {
		buckets = []models.Bucket{}
	}
	owners, apiErr := s.VGW.ListBucketOwners()
	if apiErr != nil {
		if zfsErr != nil {
			return nil, fmt.Errorf("listing buckets: ZFS(%v) API(%v)", zfsErr, apiErr)
		}
		return buckets, nil
	}
	return s.mergeBuckets(buckets, owners)
}

// mergeBuckets adds owners, gateway-only buckets and public access to the datasets.
func (s *Service) mergeBuckets(buckets []models.Bucket, owners []BucketOwner) ([]models.Bucket, error) {
	index := make(map[string]int, len(buckets))
	for i := range buckets {
		index[buckets[i].Name] = i
	}
	inGateway := make(map[string]bool, len(owners))
	for _, o := range owners {
		inGateway[o.Name] = true
		if i, ok := index[o.Name]; ok {
			buckets[i].Owner = o.Owner
			continue
		}
		buckets = append(buckets, models.Bucket{
			Name: o.Name, Mountpoint: "-", Quota: "-", Used: "-", Available: "-", Owner: o.Owner,
		})
	}
	for i := range buckets {
		// A dataset the gateway does not list (invalid name, excluded) has no ACL to read.
		if !inGateway[buckets[i].Name] {
			continue
		}
		access, err := s.BucketAccess(buckets[i].Name)
		if err != nil {
			return nil, fmt.Errorf("checking bucket %q access: %w", buckets[i].Name, err)
		}
		buckets[i].Public = access.Public
	}

	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].Name < buckets[j].Name
	})
	return buckets, nil
}

// Access describes who besides the owner can reach a bucket. A bucket is public
// when its policy allows Principal "*" or its ACL grants the AllUsers group.
type Access struct {
	Policy          string     `json:"policy,omitempty"`
	PolicyPublic    bool       `json:"policyPublic"`
	ACLPublicGrants []ACLGrant `json:"aclPublicGrants"`
	Public          bool       `json:"public"`
}

// BucketAccess reads a bucket's policy and ACL.
func (s *Service) BucketAccess(name string) (Access, error) {
	a := Access{ACLPublicGrants: []ACLGrant{}}
	policy, err := s.VGW.GetBucketPolicy(name)
	switch {
	case err == nil:
		a.Policy = policy
		if a.PolicyPublic, err = policyGrantsPublicAccess(policy); err != nil {
			return a, err
		}
	case !IsNotFound(err):
		return a, err
	}
	grants, err := s.VGW.GetBucketACL(name)
	if err != nil {
		return a, err
	}
	for _, g := range grants {
		if g.Public() {
			a.ACLPublicGrants = append(a.ACLPublicGrants, g)
		}
	}
	a.Public = a.PolicyPublic || len(a.ACLPublicGrants) > 0
	return a, nil
}

// bucketOwner returns the owner stored in the bucket's ACL ("" when it has none).
func (s *Service) bucketOwner(name string) (string, error) {
	owners, err := s.VGW.ListBucketOwners()
	if err != nil {
		return "", err
	}
	for _, o := range owners {
		if o.Name == name {
			return o.Owner, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrBucketNotFound, name)
}

type bucketPolicy struct {
	Statements []bucketPolicyStatement `json:"Statement"`
}

type bucketPolicyStatement struct {
	Effect    string          `json:"Effect"`
	Principal json.RawMessage `json:"Principal"`
}

// policyGrantsPublicAccess reports whether a policy has an Allow statement for
// Principal "*" (as a string, a list, or {"AWS": ...}).
func policyGrantsPublicAccess(policy string) (bool, error) {
	var document bucketPolicy
	if err := json.Unmarshal([]byte(policy), &document); err != nil {
		return false, fmt.Errorf("parsing bucket policy: %w", err)
	}
	for _, statement := range document.Statements {
		if statement.Effect == "Allow" && principalIsEveryone(statement.Principal) {
			return true, nil
		}
	}
	return false, nil
}

func principalIsEveryone(raw json.RawMessage) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == "*"
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return slices.Contains(list, "*")
	}
	var byType map[string]json.RawMessage
	if json.Unmarshal(raw, &byType) == nil {
		for _, v := range byType {
			if principalIsEveryone(v) {
				return true
			}
		}
	}
	return false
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

// prepareBucket checks a new bucket against the name and quota limits and the
// existing buckets, and returns the quota in bytes.
func (s *Service) prepareBucket(req models.BucketCreateRequest) (int64, []string, error) {
	if err := checkS3Name(req.Name); err != nil {
		return 0, nil, err
	}
	warnings, err := CheckName(s.Cfg.Limits.Naming, req.Name)
	if err != nil {
		return 0, nil, err
	}
	quota, err := ResolveQuota(s.Cfg.Limits.Quota, req.Quota, req.Unlimited)
	if err != nil {
		return 0, nil, err
	}
	if _, err := s.GetDataset(req.Name); err == nil {
		return 0, nil, fmt.Errorf("%w: dataset %s already exists", ErrInvalidInput, s.datasetPath(req.Name))
	} else if !errors.Is(err, ErrBucketNotFound) {
		return 0, nil, err
	}
	if _, err := s.bucketOwner(req.Name); err == nil {
		return 0, nil, fmt.Errorf("%w: bucket %s already exists in the gateway", ErrInvalidInput, req.Name)
	} else if !errors.Is(err, ErrBucketNotFound) {
		return 0, nil, err
	}
	return quota, warnings, nil
}

// CreateBucket checks the limits, creates the ZFS dataset and assigns its owner;
// the dataset is destroyed again when the owner cannot be set. Warnings come
// from naming limits in warn mode.
func (s *Service) CreateBucket(req models.BucketCreateRequest) ([]string, error) {
	if req.Owner != "" {
		if !validAccessKey(req.Owner) {
			return nil, fmt.Errorf("%w: invalid owner access key", ErrInvalidInput)
		}
		if _, err := s.Users.GetUser(req.Owner); err != nil {
			return nil, fmt.Errorf("%w: owner %s does not exist", ErrInvalidInput, req.Owner)
		}
	}
	quota, warnings, err := s.prepareBucket(req)
	if err != nil {
		return nil, err
	}
	return warnings, s.createBucket(req.Name, quota, req.Owner)
}

func (s *Service) createBucket(name string, quota int64, owner string) error {
	if err := s.createDataset(name, quota); err != nil {
		return err
	}
	if owner == "" {
		return nil
	}
	if err := s.VGW.ChangeBucketOwner(name, owner); err != nil {
		if rbErr := s.destroyDataset(name); rbErr != nil {
			return fmt.Errorf("failed to set bucket owner: %w (rollback failed, dataset %s left in place: %v)", err, name, rbErr)
		}
		return fmt.Errorf("failed to set bucket owner, bucket creation rolled back: %w", err)
	}
	return nil
}

// ChangeOwner gives a bucket to another user. The gateway replaces the ACL
// and deletes the bucket policy; the returned warnings say what was lost.
func (s *Service) ChangeOwner(bucket, owner string) ([]string, error) {
	access, err := s.BucketAccess(bucket)
	if err != nil {
		return nil, err
	}
	if err := s.VGW.ChangeBucketOwner(bucket, owner); err != nil {
		return nil, err
	}
	var warnings []string
	if access.Policy != "" {
		warnings = append(warnings, "the bucket policy was deleted by the owner change")
	}
	if access.Public {
		warnings = append(warnings, "the bucket was public and is private now; make it public again if needed")
	}
	return warnings, nil
}

// MakePublic resolves the bucket owner (if empty), generates a public
// read policy, and applies it via the VersityGW API.
func (s *Service) MakePublic(name, owner string) error {
	if err := validateBucketName(name); err != nil {
		return err
	}
	if owner == "" {
		var err error
		if owner, err = s.bucketOwner(name); err != nil {
			return err
		}
		if owner == "" {
			return fmt.Errorf("%w: bucket %s has no owner, give one with --owner", ErrInvalidInput, name)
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
