package models

// User represents a VersityGW user account
type User struct {
	Access    string `json:"access"`
	Secret    string `json:"secret"`
	Role      string `json:"role"`
	UserID    int    `json:"userID"`
	GroupID   int    `json:"groupID"`
	ProjectID int    `json:"projectID,omitempty"`
}

// UsersJSON represents the structure of users.json
type UsersJSON struct {
	AccessAccounts map[string]User `json:"accessAccounts"`
}

// Bucket is a bucket as seen by ZFS and VersityGW. Quota, Used and Available
// are for display; the *Bytes fields hold exact values (0 quota = none).
// Dataset is false for buckets that exist only in VersityGW.
type Bucket struct {
	Name        string   `json:"name"`
	Mountpoint  string   `json:"mountpoint"`
	Quota       string   `json:"quota"`
	Used        string   `json:"used"`
	Available   string   `json:"available"`
	QuotaBytes  int64    `json:"quotaBytes"`
	UsedBytes   int64    `json:"usedBytes"`
	AvailBytes  int64    `json:"availableBytes"`
	Owner       string   `json:"owner"`
	PolicyUsers []string `json:"policyUsers,omitempty"`
	Public      bool     `json:"public"`
	Dataset     bool     `json:"dataset"`
	Mounted     bool     `json:"mounted"`
}

// BucketCreateRequest represents the data needed to create a new bucket.
// Quota is a size such as "2T"; empty means limits.quota.default.
// Unlimited asks for no quota, which limits.quota.required refuses.
type BucketCreateRequest struct {
	Name      string
	Quota     string
	Unlimited bool
	Owner     string
}

// UserCreateRequest represents the data needed to create a new user
type UserCreateRequest struct {
	Access    string
	Secret    string
	Role      string
	UserID    int
	GroupID   int
	ProjectID int
}

// UserUpdateRequest represents a secret and/or role change for an existing user.
// Empty fields are left unchanged on the gateway.
type UserUpdateRequest struct {
	Access string
	Secret string
	Role   string
}
