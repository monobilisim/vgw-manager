// Package config loads vgw-manager settings and limits.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/monobilisim/vgw-manager/size"
)

// DefaultConfigPath is used when neither --config nor VGW_CONFIG_PATH is set.
const DefaultConfigPath = "/etc/vgw-manager.yaml"

// Config holds runtime configuration values.
type Config struct {
	AdminAccess   string `yaml:"adminAccess"`
	AdminSecret   string `yaml:"adminSecret"`
	EndpointURL   string `yaml:"endpointURL"`
	Region        string `yaml:"region"`
	UsersJSONPath string `yaml:"usersJSONPath"`
	ZFSPoolBase   string `yaml:"zfsPoolBase"`
	MountBase     string `yaml:"mountBase"`

	APIListen    string `yaml:"apiListen"`
	APIToken     string `yaml:"apiToken,omitempty"`
	APITokenFile string `yaml:"apiTokenFile,omitempty"`
	// APIAllowedNetworks limits API clients to these networks (CIDR).
	APIAllowedNetworks []string `yaml:"apiAllowedNetworks,omitempty"`
	// APIAllowRemote was replaced by APIAllowedNetworks; Validate refuses it.
	APIAllowRemote bool `yaml:"apiAllowRemote,omitempty"`

	Limits Limits `yaml:"limits"`

	path string
	// fileValues keeps the file's value of every field an environment variable overrode, for Save.
	fileValues map[string]string
}

type Limits struct {
	Quota    QuotaLimits   `yaml:"quota"`
	Naming   NamingLimits  `yaml:"naming"`
	Warnings WarningLimits `yaml:"warnings"`
}

type QuotaLimits struct {
	// Required refuses buckets without a quota.
	Required bool       `yaml:"required"`
	Min      size.Value `yaml:"min"`
	Max      size.Value `yaml:"max"`
	// Default is used when no quota is given. Empty means the user must give one.
	Default size.Value `yaml:"default"`
}

type NamingLimits struct {
	// Customers lists customer identifiers; bucket names must start with "<customer>-".
	Customers []string `yaml:"customers"`
	// Pattern is a regular expression the whole name must match.
	Pattern string `yaml:"pattern"`
	// Enforce is "error" (refuse) or "warn" (create and warn).
	Enforce string `yaml:"enforce"`
}

type WarningLimits struct {
	UsageWarnPercent int `yaml:"usageWarnPercent"`
	UsageCritPercent int `yaml:"usageCritPercent"`
	// PoolFreePercent warns when the bucket pool has less free space than this.
	PoolFreePercent int `yaml:"poolFreePercent"`
}

// Default returns the built-in configuration.
func Default() *Config {
	return &Config{
		EndpointURL:   "http://localhost:7070",
		Region:        "local",
		UsersJSONPath: "/tank/s3/accounts/users.json",
		ZFSPoolBase:   "tank/s3/buckets",
		MountBase:     "/tank/s3/buckets",
		APIListen:     "127.0.0.1:8080",
		Limits: Limits{
			Quota: QuotaLimits{Required: true, Min: 1 << 40, Max: 30 << 40, Default: 1 << 40},
			Naming: NamingLimits{
				Pattern: `^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`,
				Enforce: "error",
			},
			Warnings: WarningLimits{UsageWarnPercent: 80, UsageCritPercent: 95, PoolFreePercent: 15},
		},
	}
}

var envVars = []struct {
	name  string
	field func(*Config) *string
}{
	{"VGW_ADMIN_ACCESS", func(c *Config) *string { return &c.AdminAccess }},
	{"VGW_ADMIN_SECRET", func(c *Config) *string { return &c.AdminSecret }},
	{"VGW_ENDPOINT_URL", func(c *Config) *string { return &c.EndpointURL }},
	{"VGW_REGION", func(c *Config) *string { return &c.Region }},
	{"VGW_USERS_JSON_PATH", func(c *Config) *string { return &c.UsersJSONPath }},
	{"VGW_ZFS_POOL_BASE", func(c *Config) *string { return &c.ZFSPoolBase }},
	{"VGW_MOUNT_BASE", func(c *Config) *string { return &c.MountBase }},
	{"VGW_API_LISTEN", func(c *Config) *string { return &c.APIListen }},
	{"VGW_API_TOKEN", func(c *Config) *string { return &c.APIToken }},
}

// Load reads the config file over the defaults, then applies environment variables.
// The file is the path argument, else VGW_CONFIG_PATH, else DefaultConfigPath; only a
// missing default file is not an error.
func Load(path string) (*Config, error) {
	c := Default()
	explicit := path != ""
	if !explicit {
		path = os.Getenv("VGW_CONFIG_PATH")
		explicit = path != ""
	}
	if !explicit {
		path = DefaultConfigPath
	}
	c.path = path

	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist) && !explicit:
	case err != nil:
		return nil, fmt.Errorf("failed to load config file %s: %w", path, err)
	default:
		if err := yaml.Unmarshal(data, c); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}

	c.fileValues = map[string]string{}
	for _, e := range envVars {
		if v := os.Getenv(e.name); v != "" {
			c.fileValues[e.name] = *e.field(c)
			*e.field(c) = v
		}
	}
	return c, nil
}

// Path is the file the config was loaded from and Save writes to.
func (c *Config) Path() string { return c.path }

// Token returns the API bearer token from apiToken (or VGW_API_TOKEN) or apiTokenFile, or "" when none is set.
func (c *Config) Token() (string, error) {
	if c.APIToken != "" || c.APITokenFile == "" {
		return c.APIToken, nil
	}
	b, err := os.ReadFile(c.APITokenFile)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// Validate checks the configuration values.
func (c *Config) Validate() error {
	if c.AdminAccess == "" || c.AdminSecret == "" {
		return fmt.Errorf("adminAccess and adminSecret are required")
	}
	if _, err := url.ParseRequestURI(c.EndpointURL); err != nil {
		return fmt.Errorf("invalid endpointURL: %w", err)
	}
	for name, v := range map[string]string{"region": c.Region, "usersJSONPath": c.UsersJSONPath, "zfsPoolBase": c.ZFSPoolBase, "mountBase": c.MountBase} {
		if v == "" {
			return fmt.Errorf("%s is required", name)
		}
	}
	if c.APIAllowRemote {
		return fmt.Errorf("apiAllowRemote was removed: list the client networks in apiAllowedNetworks instead")
	}
	for _, n := range c.APIAllowedNetworks {
		if _, _, err := net.ParseCIDR(n); err != nil {
			return fmt.Errorf("invalid network %q in apiAllowedNetworks", n)
		}
	}
	return c.Limits.Validate()
}

// Validate checks that the limits are usable.
func (l Limits) Validate() error {
	if _, err := regexp.Compile(l.Naming.Pattern); err != nil {
		return fmt.Errorf("invalid limits.naming.pattern: %w", err)
	}
	if l.Naming.Enforce != "error" && l.Naming.Enforce != "warn" {
		return fmt.Errorf("limits.naming.enforce must be error or warn")
	}
	q := l.Quota
	if q.Max > 0 && q.Min > q.Max {
		return fmt.Errorf("limits.quota.min is above limits.quota.max")
	}
	if q.Default > 0 && (q.Default < q.Min || q.Max > 0 && q.Default > q.Max) {
		return fmt.Errorf("limits.quota.default is outside limits.quota.min and max")
	}
	return nil
}

// Save writes the config back to its file (mode 0600, it holds secrets).
// Values that came from environment variables are not written.
func (c *Config) Save() error {
	out := *c
	for _, e := range envVars {
		if v, ok := c.fileValues[e.name]; ok {
			*e.field(&out) = v
		}
	}
	data, err := yaml.Marshal(&out)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(c.path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(c.path, 0o600)
}
