package services

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/models"
)

// APIError is a non-2xx answer from the VersityGW endpoint.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("API error (status %d): %s", e.StatusCode, e.Body)
}

func hasStatus(err error, code int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == code
}

// IsNotFound reports whether err is a 404 from VersityGW (no such bucket or policy).
func IsNotFound(err error) bool {
	return hasStatus(err, http.StatusNotFound)
}

// VersityGWService talks to the VersityGW admin and S3 APIs as the admin account.
type VersityGWService struct {
	endpoint string
	access   string
	secret   string
	region   string
	client   *http.Client
}

// NewVersityGWService creates a client for the configured gateway.
func NewVersityGWService(c *config.Config) *VersityGWService {
	return &VersityGWService{
		endpoint: c.EndpointURL,
		access:   c.AdminAccess,
		secret:   c.AdminSecret,
		region:   c.Region,
		client:   &http.Client{Timeout: 30 * time.Second},
	}
}

// buildURL joins the endpoint with an admin path and URL-encodes query
// parameters, so values containing "&", "=", "#", or spaces cannot alter
// the signed request.
func (s *VersityGWService) buildURL(path string, params map[string]string) string {
	u, err := url.Parse(s.endpoint)
	if err != nil {
		return s.endpoint + path
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + path
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Account represents a VersityGW account (matching the versitygw auth.Account structure)
type Account struct {
	Access    string `xml:"Access"`
	Secret    string `xml:"Secret"`
	Role      string `xml:"Role"`
	UserID    int    `xml:"UserID"`
	GroupID   int    `xml:"GroupID"`
	ProjectID int    `xml:"ProjectID,omitempty"`
}

// CreateUser creates a new user via VersityGW admin API
func (s *VersityGWService) CreateUser(req models.UserCreateRequest) error {
	acc := Account{
		Access:    req.Access,
		Secret:    req.Secret,
		Role:      req.Role,
		UserID:    req.UserID,
		GroupID:   req.GroupID,
		ProjectID: req.ProjectID,
	}

	accxml, err := xml.Marshal(acc)
	if err != nil {
		return fmt.Errorf("failed to marshal user data: %w", err)
	}

	url := s.buildURL("/create-user", nil)
	httpReq, err := http.NewRequest(http.MethodPatch, url, bytes.NewBuffer(accxml))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	if _, err := s.signAndSend(httpReq, accxml); err != nil {
		return err
	}

	return nil
}

// mutableProps mirrors versitygw auth.MutableProps: omitted fields are left
// unchanged, so a role or secret update keeps the user's UID/GID/project.
type mutableProps struct {
	XMLName xml.Name `xml:"MutableProps"`
	Secret  *string  `xml:"Secret,omitempty"`
	Role    string   `xml:"Role,omitempty"`
}

// UpdateUser changes the secret and/or role of an existing user via VersityGW admin API
func (s *VersityGWService) UpdateUser(req models.UserUpdateRequest) error {
	props := mutableProps{Role: req.Role}
	if req.Secret != "" {
		props.Secret = &req.Secret
	}

	propsXML, err := xml.Marshal(props)
	if err != nil {
		return fmt.Errorf("failed to marshal user data: %w", err)
	}

	url := s.buildURL("/update-user", map[string]string{"access": req.Access})
	httpReq, err := http.NewRequest(http.MethodPatch, url, bytes.NewBuffer(propsXML))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	if _, err := s.signAndSend(httpReq, propsXML); err != nil {
		return err
	}

	return nil
}

// DeleteUser deletes a user via VersityGW admin API
func (s *VersityGWService) DeleteUser(access string) error {
	url := s.buildURL("/delete-user", map[string]string{"access": access})
	httpReq, err := http.NewRequest(http.MethodPatch, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	// Delete usually doesn't need body, but VGW might check signature. Empty body for signature.
	if _, err := s.signAndSend(httpReq, []byte{}); err != nil {
		return err
	}

	return nil
}

// signAndSend signs the request with AWS V4 signature, sends it, and returns the response body
func (s *VersityGWService) signAndSend(httpReq *http.Request, payload []byte) ([]byte, error) {
	signer := v4.NewSigner()
	hashedPayload := sha256.Sum256(payload)
	hexPayload := hex.EncodeToString(hashedPayload[:])

	httpReq.Header.Set("X-Amz-Content-Sha256", hexPayload)

	err := signer.SignHTTP(httpReq.Context(), aws.Credentials{
		AccessKeyID:     s.access,
		SecretAccessKey: s.secret,
	}, httpReq, hexPayload, "s3", s.region, time.Now())
	if err != nil {
		return nil, fmt.Errorf("failed to sign request: %w", err)
	}

	resp, err := s.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 400 {
		return body, &APIError{StatusCode: resp.StatusCode, Body: string(body)}
	}

	return body, nil
}

// ChangeBucketOwner changes the owner of a bucket
func (s *VersityGWService) ChangeBucketOwner(bucket, owner string) error {
	if err := validateBucketName(bucket); err != nil {
		return err
	}
	if !validAccessKey(owner) {
		return fmt.Errorf("%w: invalid owner access key", ErrInvalidInput)
	}
	url := s.buildURL("/change-bucket-owner/", map[string]string{"bucket": bucket, "owner": owner})
	httpReq, err := http.NewRequest(http.MethodPatch, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	_, err = s.signAndSend(httpReq, []byte{})
	return err
}

// SetBucketPolicy sets the S3 bucket policy
func (s *VersityGWService) SetBucketPolicy(bucket string, policy string) error {
	if err := validateBucketName(bucket); err != nil {
		return err
	}
	// S3 PutBucketPolicy: PUT /<bucket>?policy
	// Body: policy JSON
	url := fmt.Sprintf("%s/%s?policy", s.endpoint, bucket)
	httpReq, err := http.NewRequest(http.MethodPut, url, bytes.NewBufferString(policy))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	if _, err := s.signAndSend(httpReq, []byte(policy)); err != nil {
		return fmt.Errorf("failed to set bucket policy: %w", err)
	}

	return nil
}

// GeneratePublicPolicy generates a bucket policy for public read access and
// owner full access. Inputs are validated because they are interpolated into
// a JSON document: a quote in the owner key would allow injecting arbitrary
// policy statements.
func GeneratePublicPolicy(bucket, owner string) (string, error) {
	if err := validateBucketName(bucket); err != nil {
		return "", err
	}
	if !validAccessKey(owner) {
		return "", fmt.Errorf("%w: invalid owner access key", ErrInvalidInput)
	}
	return fmt.Sprintf(`{
    "Version": "2012-10-17",
    "Statement": [
        {
            "Sid": "PublicRead",
            "Effect": "Allow",
            "Principal": "*",
            "Action": "s3:GetObject",
            "Resource": "arn:aws:s3:::%s/*"
        },
        {
            "Sid": "UserWriteDelete",
            "Effect": "Allow",
            "Principal": {
                "AWS": "%s"
            },
            "Action": [
                "s3:ListMultipartUploadParts",
                "s3:PutObject",
                "s3:AbortMultipartUpload",
                "s3:DeleteObject",
                "s3:GetBucketLocation",
                "s3:GetObject",
                "s3:ListBucket",
                "s3:ListBucketMultipartUploads"
            ],
            "Resource": [
                "arn:aws:s3:::%s",
                "arn:aws:s3:::%s/*"
            ]
        }
    ]
}`, bucket, owner, bucket, bucket), nil
}

// DeleteBucketPolicy deletes the policy of a bucket (making it private)
func (s *VersityGWService) DeleteBucketPolicy(bucket string) error {
	if err := validateBucketName(bucket); err != nil {
		return err
	}
	url := fmt.Sprintf("%s/%s?policy", s.endpoint, bucket)
	httpReq, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	if _, err := s.signAndSend(httpReq, []byte{}); err != nil {
		return fmt.Errorf("failed to delete bucket policy: %w", err)
	}

	return nil
}

// SetBucketCannedACL replaces a bucket ACL with a canned ACL such as "private".
func (s *VersityGWService) SetBucketCannedACL(bucket, acl string) error {
	if err := validateBucketName(bucket); err != nil {
		return err
	}
	httpReq, err := http.NewRequest(http.MethodPut, fmt.Sprintf("%s/%s?acl", s.endpoint, bucket), nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	httpReq.Header.Set("X-Amz-Acl", acl)
	if _, err := s.signAndSend(httpReq, []byte{}); err != nil {
		return fmt.Errorf("failed to set bucket ACL: %w", err)
	}
	return nil
}

// DeleteBucket deletes a bucket (must be empty)
func (s *VersityGWService) DeleteBucket(bucket string) error {
	if err := validateBucketName(bucket); err != nil {
		return err
	}
	url := fmt.Sprintf("%s/%s", s.endpoint, bucket)
	httpReq, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	if _, err := s.signAndSend(httpReq, []byte{}); err != nil {
		return fmt.Errorf("failed to delete bucket: %w", err)
	}

	return nil
}

// GetBucketPolicy retrieves the policy of a bucket
func (s *VersityGWService) GetBucketPolicy(bucket string) (string, error) {
	if err := validateBucketName(bucket); err != nil {
		return "", err
	}
	url := fmt.Sprintf("%s/%s?policy", s.endpoint, bucket)
	httpReq, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}

	body, err := s.signAndSend(httpReq, []byte{})
	if err != nil {
		return "", err
	}

	return string(body), nil
}

// BucketOwner is one entry of the admin bucket list. Owner is empty when the
// bucket has no ACL, for example after a failed owner assignment.
type BucketOwner struct {
	Name  string `xml:"Name"`
	Owner string `xml:"Owner"`
}

// ListBucketOwners lists every bucket with the owner stored in its ACL
// (admin API PATCH /list-buckets). Unlike GET ?acl it does not report
// ownerless buckets as owned by the root account.
func (s *VersityGWService) ListBucketOwners() ([]BucketOwner, error) {
	httpReq, err := http.NewRequest(http.MethodPatch, s.buildURL("/list-buckets", nil), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := s.signAndSend(httpReq, []byte{})
	if err != nil {
		return nil, err
	}
	var result struct {
		Buckets []BucketOwner `xml:"Buckets"`
	}
	if err := xml.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse list-buckets response: %w", err)
	}
	return result.Buckets, nil
}

// ACLGrant is one grant of a bucket ACL. Grantee is an access key or a group URI.
type ACLGrant struct {
	Grantee    string `json:"grantee"`
	Permission string `json:"permission"`
}

// allUsersURI is the AllUsers group; older gateways show it as the ID "all-users".
const allUsersURI = "http://acs.amazonaws.com/groups/global/AllUsers"

// Public reports whether the grant is to everyone.
func (g ACLGrant) Public() bool {
	return g.Grantee == allUsersURI || g.Grantee == "all-users"
}

// GetBucketACL returns the grants of a bucket ACL (S3 GET ?acl).
func (s *VersityGWService) GetBucketACL(bucket string) ([]ACLGrant, error) {
	if err := validateBucketName(bucket); err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/%s?acl", s.endpoint, bucket), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := s.signAndSend(httpReq, []byte{})
	if err != nil {
		return nil, err
	}
	var acl struct {
		Grants []struct {
			ID         string `xml:"Grantee>ID"`
			URI        string `xml:"Grantee>URI"`
			Permission string `xml:"Permission"`
		} `xml:"AccessControlList>Grant"`
	}
	if err := xml.Unmarshal(body, &acl); err != nil {
		return nil, fmt.Errorf("failed to parse ACL: %w", err)
	}
	grants := make([]ACLGrant, 0, len(acl.Grants))
	for _, g := range acl.Grants {
		grantee := g.ID
		if g.URI != "" {
			grantee = g.URI
		}
		grants = append(grants, ACLGrant{Grantee: grantee, Permission: g.Permission})
	}
	return grants, nil
}
