package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "vgw-manager.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadExample(t *testing.T) {
	c, err := Load("../vgw-manager.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.AdminAccess != "changeme-access" || c.ZFSPoolBase != "tank/s3/buckets" {
		t.Errorf("unexpected values: %+v", c)
	}
	if c.Limits.Quota.Max != 30<<40 || c.Limits.Naming.Enforce != "error" {
		t.Errorf("default limits not applied: %+v", c.Limits)
	}
}

func TestLoadMissing(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("explicit missing file: expected error")
	}
}

func TestEnvOverridesAndSave(t *testing.T) {
	p := write(t, "adminAccess: file-access\nadminSecret: file-secret\nlimits:\n  quota:\n    required: false\n    max: 10T\n")
	t.Setenv("VGW_ADMIN_SECRET", "env-secret")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.AdminSecret != "env-secret" || c.AdminAccess != "file-access" {
		t.Fatalf("env override: %+v", c)
	}
	if c.Limits.Quota.Required || c.Limits.Quota.Max != 10<<40 || c.Limits.Quota.Min != 1<<40 {
		t.Fatalf("limits: %+v", c.Limits.Quota)
	}
	c.Limits.Naming.Customers = []string{"acme"}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", st.Mode(), err)
	}
	data, _ := os.ReadFile(p)
	if strings.Contains(string(data), "env-secret") || !strings.Contains(string(data), "file-secret") {
		t.Fatalf("saved env value:\n%s", data)
	}
	t.Setenv("VGW_ADMIN_SECRET", "")
	again, err := Load(p)
	if err != nil || len(again.Limits.Naming.Customers) != 1 || again.Limits.Quota.Required {
		t.Fatalf("reload: %+v %v", again.Limits, err)
	}
}

func TestValidate(t *testing.T) {
	bad := map[string]string{
		"allow remote":  "apiAllowRemote: true\n",
		"bad cidr":      "apiAllowedNetworks: [10.0.0.0/33]\n",
		"bad pattern":   "limits:\n  naming:\n    pattern: \"[\"\n",
		"bad enforce":   "limits:\n  naming:\n    enforce: maybe\n",
		"min above max": "limits:\n  quota:\n    min: 2T\n    max: 1T\n",
		"bad endpoint":  "endpointURL: nope\n",
	}
	for name, extra := range bad {
		c, err := Load(write(t, "adminAccess: a\nadminSecret: s\n"+extra))
		if err != nil {
			t.Fatalf("%s: load: %v", name, err)
		}
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	c, _ := Load(write(t, "adminAccess: a\nadminSecret: s\napiAllowRemote: true\n"))
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "apiAllowedNetworks") {
		t.Errorf("allow remote message: %v", err)
	}
}

func TestToken(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	os.WriteFile(tokenFile, []byte("from-file\n"), 0o600)
	c := &Config{APITokenFile: tokenFile}
	if tok, err := c.Token(); err != nil || tok != "from-file" {
		t.Fatalf("token file: %q %v", tok, err)
	}
	c.APIToken = "inline"
	if tok, _ := c.Token(); tok != "inline" {
		t.Fatalf("inline token: %q", tok)
	}
}
