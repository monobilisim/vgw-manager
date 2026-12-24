package services

import (
	"errors"
	"testing"

	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/models"
)

func TestCheckName(t *testing.T) {
	l := config.NamingLimits{Customers: []string{"acme", "globex"}, Pattern: config.Default().Limits.Naming.Pattern, Enforce: "error"}
	for _, name := range []string{"acme-stage-web", "globex-01"} {
		if _, err := CheckName(l, name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"initech-stage", "acme-web-", "acme.web", "Acme_X"} {
		if _, err := CheckName(l, name); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: expected error, got %v", name, err)
		}
	}
	l.Enforce = "warn"
	if w, err := CheckName(l, "initech-stage"); err != nil || len(w) == 0 {
		t.Fatalf("warn mode: %v %v", w, err)
	}
	if c := CustomerOf(l, "globex-01"); c != "globex" {
		t.Errorf("CustomerOf = %q", c)
	}
}

func TestCheckS3Name(t *testing.T) {
	for _, name := range []string{"abc-", "1.2.3.4", "a", "x/y"} {
		if err := checkS3Name(name); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if err := checkS3Name("acme-web.1"); err != nil {
		t.Error(err)
	}
}

func TestResolveQuota(t *testing.T) {
	l := config.QuotaLimits{Required: true, Min: 1 << 40, Max: 30 << 40}
	tests := []struct {
		input     string
		unlimited bool
		want      int64
		ok        bool
	}{
		{"2T", false, 2 << 40, true},
		{"2TB", false, 2 << 40, true},
		{"30TiB", false, 30 << 40, true},
		{"", false, 0, false},
		{"", true, 0, false},
		{"500G", false, 0, false},
		{"31T", false, 0, false},
		{"0", false, 0, false},
		{"lots", false, 0, false},
	}
	for _, tt := range tests {
		got, err := ResolveQuota(l, tt.input, tt.unlimited)
		if tt.ok != (err == nil) || got != tt.want {
			t.Errorf("ResolveQuota(%q, %v) = %d, %v", tt.input, tt.unlimited, got, err)
		}
		if err != nil && !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ResolveQuota(%q): error is not ErrInvalidInput: %v", tt.input, err)
		}
	}
	l.Default = 1 << 40
	if q, err := ResolveQuota(l, "", false); err != nil || q != 1<<40 {
		t.Errorf("default: %v %v", q, err)
	}
	l.Required = false
	if q, err := ResolveQuota(l, "", true); err != nil || q != 0 {
		t.Errorf("unlimited allowed: %v %v", q, err)
	}
}

func TestUsagePercent(t *testing.T) {
	if p := UsagePercent(models.Bucket{Dataset: true, QuotaBytes: 100, UsedBytes: 85}); p != 85 {
		t.Errorf("got %d", p)
	}
	if p := UsagePercent(models.Bucket{Dataset: true}); p != -1 {
		t.Errorf("no quota: %d", p)
	}
}

func TestLimitsStopBeforeChanges(t *testing.T) {
	svc, z, gw := newTestService(t)
	svc.Cfg.Limits.Naming.Customers = []string{"acme"}
	bad := []models.BucketCreateRequest{
		{Name: "initech-web", Quota: "1T"},
		{Name: "acme-web2", Quota: "100G"},
		{Name: "acme-web2", Quota: "40T"},
		{Name: "acme-web2", Unlimited: true},
		{Name: "acme-web", Quota: "1T"}, // dataset exists
		{Name: "acme-web2", Quota: "1T", Owner: "ghost"},
	}
	for _, req := range bad {
		if _, err := svc.CreateBucket(req); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%+v: %v", req, err)
		}
	}
	if _, err := svc.Provision(ProvisionRequest{Access: "acme2", Role: "user", Bucket: "acme-web2", Quota: "40T"}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("provision: %v", err)
	}
	if len(z.ran("create")) != 0 || len(gw.mutations()) != 0 {
		t.Fatalf("changes made: zfs %v gateway %v", z.ran("create"), gw.mutations())
	}

	if _, err := svc.CreateBucket(models.BucketCreateRequest{Name: "acme-web2"}); err != nil {
		t.Fatalf("default quota: %v", err)
	}
	if got := z.ran("create"); len(got) != 1 || got[0][4] != "quota=1099511627776" {
		t.Fatalf("create: %v", got)
	}
}
