package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"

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
	// Each bucket needs two gateway requests; a few run at once.
	errs := make([]error, len(buckets))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i := range buckets {
		// A dataset the gateway does not list (invalid name, excluded) has no ACL to read.
		if !inGateway[buckets[i].Name] {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			access, err := s.BucketAccess(buckets[i].Name)
			if err != nil {
				errs[i] = fmt.Errorf("checking bucket %q access: %w", buckets[i].Name, err)
				return
			}
			buckets[i].Public = access.Public
			buckets[i].PolicyUsers = access.PolicyUsers
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].Name < buckets[j].Name
	})
	return buckets, nil
}

// Access describes who besides the owner can reach a bucket. A bucket is public
// when its policy allows Principal "*" or its ACL grants the AllUsers group.
// PolicyUsers are the other principals the policy allows.
type Access struct {
	Policy          string     `json:"policy,omitempty"`
	PolicyPublic    bool       `json:"policyPublic"`
	PolicyUsers     []string   `json:"policyUsers,omitempty"`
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
		if a.PolicyPublic, a.PolicyUsers, err = policyPrincipals(policy); err != nil {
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

// policyPrincipals reads the principals of a policy's Allow statements. Public
// is true when one of them is "*"; users holds the others.
func policyPrincipals(policy string) (public bool, users []string, err error) {
	var document bucketPolicy
	if err := json.Unmarshal([]byte(policy), &document); err != nil {
		return false, nil, fmt.Errorf("parsing bucket policy: %w", err)
	}
	for _, statement := range document.Statements {
		if statement.Effect != "Allow" {
			continue
		}
		for _, p := range principalNames(statement.Principal) {
			switch {
			case p == "*":
				public = true
			case !slices.Contains(users, p):
				users = append(users, p)
			}
		}
	}
	return public, users, nil
}

// principalNames reads a principal given as a string, a list, or {"AWS": ...}.
func principalNames(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var byType map[string]json.RawMessage
	var out []string
	if json.Unmarshal(raw, &byType) == nil {
		for _, v := range byType {
			out = append(out, principalNames(v)...)
		}
	}
	return out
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
		if err := s.do("gateway: delete bucket "+name, func() error { return vgwService.DeleteBucket(name) }); err != nil {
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
	if err := s.do("gateway: delete bucket "+name, func() error { return vgwService.DeleteBucket(name) }); err != nil && !IsNotFound(err) {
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

// CreateResult describes a created bucket. Warnings come from naming limits in warn mode.
type CreateResult struct {
	Name       string   `json:"name"`
	Quota      string   `json:"quota"`
	QuotaBytes int64    `json:"quotaBytes"`
	Owner      string   `json:"owner"`
	Warnings   []string `json:"warnings,omitempty"`
}

// CreateBucket checks the limits, creates the ZFS dataset and assigns its owner;
// the dataset is destroyed again when the owner cannot be set.
func (s *Service) CreateBucket(req models.BucketCreateRequest) (CreateResult, error) {
	res := CreateResult{Name: req.Name, Owner: req.Owner}
	if req.Owner != "" {
		if !validAccessKey(req.Owner) {
			return res, fmt.Errorf("%w: invalid owner access key", ErrInvalidInput)
		}
		if _, err := s.Users.GetUser(req.Owner); err != nil {
			return res, fmt.Errorf("%w: owner %s does not exist", ErrInvalidInput, req.Owner)
		}
	}
	quota, warnings, err := s.prepareBucket(req)
	if err != nil {
		return res, err
	}
	res.Quota, res.QuotaBytes, res.Warnings = quotaText(quota), quota, warnings
	return res, s.createBucket(req.Name, quota, req.Owner)
}

// BucketInfo is one bucket with its customer, usage and access.
// UsagePercent is nil without a quota; Access is nil when the gateway does not list the bucket.
type BucketInfo struct {
	models.Bucket
	Customer     string  `json:"customer"`
	UsagePercent *int    `json:"usagePercent"`
	Access       *Access `json:"access"`
}

// GetBucket returns one bucket from the merged list, with its policy and public ACL grants.
func (s *Service) GetBucket(name string) (BucketInfo, error) {
	buckets, err := s.ListBuckets()
	if err != nil {
		return BucketInfo{}, err
	}
	for _, b := range buckets {
		if b.Name != name {
			continue
		}
		info := BucketInfo{Bucket: b, Customer: CustomerOf(s.Cfg.Limits.Naming, name)}
		if p := UsagePercent(b); p >= 0 {
			info.UsagePercent = &p
		}
		if access, err := s.BucketAccess(name); err == nil {
			info.Access = &access
		} else if !IsNotFound(err) {
			return info, err
		}
		return info, nil
	}
	return BucketInfo{}, fmt.Errorf("%w: %s", ErrBucketNotFound, name)
}

func (s *Service) createBucket(name string, quota int64, owner string) error {
	if err := s.createDataset(name, quota); err != nil {
		return err
	}
	if owner == "" {
		return nil
	}
	if err := s.changeOwner(name, owner); err != nil {
		if rbErr := s.destroyDataset(name); rbErr != nil {
			return fmt.Errorf("failed to set bucket owner: %w (rollback failed, dataset %s left in place: %v)", err, name, rbErr)
		}
		return fmt.Errorf("failed to set bucket owner, bucket creation rolled back: %w", err)
	}
	return nil
}

// ChangeOwner gives a bucket to another user. The gateway replaces the ACL
// and deletes the bucket policy. With keepPolicy the policy is applied again
// (a public policy as the public-read template for the new owner, any other
// policy unchanged) and a public read ACL grant comes back as the canned
// public-read ACL; other public grants (write) are not restored. The returned
// warnings say what was lost.
func (s *Service) ChangeOwner(bucket, owner string, keepPolicy bool) ([]string, error) {
	if !validAccessKey(owner) {
		return nil, fmt.Errorf("%w: invalid owner access key", ErrInvalidInput)
	}
	if _, err := s.Users.GetUser(owner); err != nil {
		return nil, fmt.Errorf("%w: owner %s does not exist", ErrInvalidInput, owner)
	}
	access, err := s.BucketAccess(bucket)
	if err != nil {
		return nil, err
	}
	policy := access.Policy
	if keepPolicy && access.PolicyPublic {
		if policy, err = GeneratePublicPolicy(bucket, owner); err != nil {
			return nil, err
		}
	}
	if err := s.changeOwner(bucket, owner); err != nil {
		return nil, err
	}
	var warnings []string
	switch {
	case access.Policy != "" && keepPolicy:
		if err := s.do("gateway: apply the policy of "+bucket+" again", func() error { return s.VGW.SetBucketPolicy(bucket, policy) }); err != nil {
			return nil, fmt.Errorf("owner changed but the policy could not be applied again: %w", err)
		}
	case access.Policy != "":
		warnings = append(warnings, "the bucket policy was deleted by the owner change")
	}
	// Public read is restored with the canned ACL; public write is not, on purpose.
	readACL, otherACL := false, false
	for _, g := range access.ACLPublicGrants {
		if g.Permission == "READ" {
			readACL = true
		} else {
			otherACL = true
		}
	}
	switch {
	case keepPolicy && readACL:
		if err := s.do("gateway: set the ACL of "+bucket+" to public-read", func() error { return s.VGW.SetBucketCannedACL(bucket, "public-read") }); err != nil {
			return warnings, fmt.Errorf("owner changed but the public read ACL could not be applied again: %w", err)
		}
	case len(access.ACLPublicGrants) > 0 && !keepPolicy:
		warnings = append(warnings, "the public ACL grants were removed by the owner change")
	}
	if keepPolicy && otherACL {
		warnings = append(warnings, "public write ACL grants were not restored")
	}
	if access.Public && (!keepPolicy || !access.PolicyPublic && !readACL) {
		warnings = append(warnings, "the bucket was public and is private now")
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
	if err := s.do("gateway: set public-read policy on "+name+" (owner "+owner+")", func() error { return s.VGW.SetBucketPolicy(name, policy) }); err != nil {
		return fmt.Errorf("failed to make bucket public: %w", err)
	}
	return nil
}

// MakePrivate removes the bucket policy and resets an ACL that grants all users
// to the canned "private" ACL. It reports false when there was nothing to remove.
func (s *Service) MakePrivate(name string) (bool, error) {
	access, err := s.BucketAccess(name)
	if err != nil {
		return false, err
	}
	if access.Policy != "" {
		if err := s.do("gateway: delete the policy of "+name, func() error { return s.VGW.DeleteBucketPolicy(name) }); err != nil {
			return false, err
		}
	}
	if len(access.ACLPublicGrants) > 0 {
		if err := s.do("gateway: set the ACL of "+name+" to private", func() error { return s.VGW.SetBucketCannedACL(name, "private") }); err != nil {
			return false, err
		}
	}
	return access.Policy != "" || len(access.ACLPublicGrants) > 0, nil
}

func checkRole(role string) error {
	if role != "admin" && role != "user" && role != "userplus" {
		return fmt.Errorf("%w: role must be admin, user, or userplus", ErrInvalidInput)
	}
	return nil
}

// CreateUser creates a gateway account.
func (s *Service) CreateUser(req models.UserCreateRequest) error {
	if !validAccessKey(req.Access) || req.Secret == "" {
		return fmt.Errorf("%w: access and secret are required", ErrInvalidInput)
	}
	if err := checkRole(req.Role); err != nil {
		return err
	}
	return s.do(fmt.Sprintf("gateway: create user %s (role %s)", req.Access, req.Role), func() error { return s.VGW.CreateUser(req) })
}

// UpdateUser changes the secret and/or role of an account.
func (s *Service) UpdateUser(req models.UserUpdateRequest) error {
	if req.Role != "" {
		if err := checkRole(req.Role); err != nil {
			return err
		}
	}
	return s.do("gateway: update user "+req.Access, func() error { return s.VGW.UpdateUser(req) })
}

// ErrUserOwnsBuckets is returned when a user to delete still owns buckets.
var ErrUserOwnsBuckets = errors.New("user owns buckets")

// DeleteUser deletes a gateway account. A user that still owns buckets is
// refused: the gateway would leave them owned by an account that does not exist.
func (s *Service) DeleteUser(access string) error {
	owners, err := s.VGW.ListBucketOwners()
	if err != nil {
		return err
	}
	var owned []string
	for _, o := range owners {
		if o.Owner == access {
			owned = append(owned, o.Name)
		}
	}
	if len(owned) > 0 {
		return fmt.Errorf("%w: %s owns %s; change their owner first", ErrUserOwnsBuckets, access, strings.Join(owned, ", "))
	}
	return s.do("gateway: delete user "+access, func() error { return s.VGW.DeleteUser(access) })
}

func (s *Service) changeOwner(bucket, owner string) error {
	return s.do("gateway: change owner of "+bucket+" to "+owner, func() error { return s.VGW.ChangeBucketOwner(bucket, owner) })
}
