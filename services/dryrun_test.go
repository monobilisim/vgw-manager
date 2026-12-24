package services

import (
	"testing"

	"github.com/monobilisim/vgw-manager/models"
)

func TestDryRunChangesNothing(t *testing.T) {
	base, z, gw := newTestService(t)
	gatewayWithBuckets(gw)
	dir := t.TempDir()
	z.out["list"] = zfsList + "tank/s3/buckets/acme-empty\t" + dir + "\t1099511627776\t0\t1099511627776\tyes\n"
	svc := base.DryRun()

	steps := map[string]func() error{
		"create": func() error {
			_, err := svc.CreateBucket(models.BucketCreateRequest{Name: "acme-new", Quota: "2T", Owner: "acme"})
			return err
		},
		"delete":  func() error { _, err := svc.DeleteBucket("acme-empty"); return err },
		"quota":   func() error { _, err := svc.SetQuota("acme-web", "3T", false); return err },
		"owner":   func() error { _, err := svc.ChangeOwner("acme-web", "globex", true); return err },
		"public":  func() error { return svc.MakePublic("acme-api", "") },
		"private": func() error { _, err := svc.MakePrivate("acme-logs"); return err },
		"user": func() error {
			return svc.CreateUser(models.UserCreateRequest{Access: "initech", Secret: "x", Role: "user"})
		},
		"deluser": func() error { _, err := svc.DeleteUser("acme"); return err },
		"provision": func() error {
			_, err := svc.Provision(ProvisionRequest{Access: "acme2", Role: "user", Bucket: "acme-two"})
			return err
		},
	}
	for name, step := range steps {
		before := len(svc.Planned())
		if err := step(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if len(svc.Planned()) == before {
			t.Errorf("%s: nothing planned", name)
		}
	}
	for _, sub := range []string{"create", "destroy", "set"} {
		if c := z.ran(sub); len(c) != 0 {
			t.Errorf("zfs %s ran: %v", sub, c)
		}
	}
	if m := gw.mutations(); len(m) != 0 {
		t.Errorf("gateway changed: %v", m)
	}
	if base.IsDryRun() || base.Planned() != nil {
		t.Error("the base service must stay a real one")
	}
}
