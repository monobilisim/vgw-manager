package services

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/monobilisim/vgw-manager/models"
)

func writeFile(p, body string) error { return os.WriteFile(p, []byte(body), 0o600) }

func TestListDatasets(t *testing.T) {
	svc, z, _ := newTestService(t)
	bs, err := svc.ListDatasets()
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) != 2 || bs[0].Name != "acme-logs" || bs[1].Name != "acme-web" {
		t.Fatalf("buckets: %+v", bs)
	}
	web := bs[1]
	if web.QuotaBytes != 1<<40 || web.UsedBytes != 512<<30 || web.Quota != "1T" || web.Used != "512G" || !web.Dataset {
		t.Errorf("acme-web: %+v", web)
	}
	if bs[0].QuotaBytes != 0 || bs[0].Quota != "none" {
		t.Errorf("acme-logs quota: %+v", bs[0])
	}
	if got := z.calls[0]; !slices.Contains(got, "-Hp") || got[len(got)-1] != "tank/s3/buckets" {
		t.Errorf("list args: %v", got)
	}
}

func TestCreateBucketArgs(t *testing.T) {
	svc, z, gw := newTestService(t)
	if _, err := svc.CreateBucket(models.BucketCreateRequest{Name: "acme-new", Quota: "2T", Owner: "acme"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"create", "-o", "mountpoint=/tank/s3/buckets/acme-new", "-o", "quota=2199023255552", "--", "tank/s3/buckets/acme-new"}
	if got := z.ran("create"); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Fatalf("create args: %v", got)
	}
	if m := gw.mutations(); len(m) != 1 || !strings.HasPrefix(m[0], "PATCH /change-bucket-owner/?") {
		t.Fatalf("gateway requests: %v", gw.reqs)
	}
}

func TestCreateBucketRollsBackWhenOwnerFails(t *testing.T) {
	svc, z, gw := newTestService(t)
	gw.resp["PATCH /change-bucket-owner/"] = fakeResp{500, "<Error><Code>InternalError</Code></Error>"}
	// After create, the new dataset must look mounted and empty for the rollback destroy.
	dir := t.TempDir()
	z.out["create"] = ""
	created := false
	z.hook = func(args []string) {
		if args[0] == "create" {
			created = true
		}
		if created {
			z.out["list"] = "tank/s3/buckets/acme-new\t" + dir + "\t0\t0\t0\tyes\n"
		}
	}
	_, err := svc.CreateBucket(models.BucketCreateRequest{Name: "acme-new", Quota: "1T", Owner: "acme"})
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("err = %v", err)
	}
	if got := z.ran("destroy"); len(got) != 1 || got[0][2] != "tank/s3/buckets/acme-new" {
		t.Fatalf("destroy calls: %v", got)
	}
}

func TestDestroyDatasetRefusals(t *testing.T) {
	svc, z, _ := newTestService(t)
	dir := t.TempDir()
	z.out["list"] = "tank/s3/buckets/acme-web\t" + dir + "\t0\t0\t0\tyes\n"

	z.out["get"] = "no\n"
	if _, err := svc.DeleteBucket("acme-web"); err == nil || !strings.Contains(err.Error(), "not mounted") {
		t.Fatalf("unmounted: %v", err)
	}
	z.out["get"] = "yes\n"
	os.WriteFile(dir+"/object", nil, 0o644)
	if _, err := svc.DeleteBucket("acme-web"); !errors.Is(err, ErrBucketNotEmpty) {
		t.Fatalf("not empty: %v", err)
	}
	if len(z.ran("destroy")) != 0 {
		t.Fatal("destroy must not run")
	}
	os.Remove(dir + "/object")
	if via, err := svc.DeleteBucket("acme-web"); err != nil || via != "zfs" {
		t.Fatalf("empty: %v %v", via, err)
	}
}

func TestProvisionRollsBackUser(t *testing.T) {
	svc, z, gw := newTestService(t)
	z.fail["create"] = true
	_, err := svc.Provision(ProvisionRequest{Access: "acme2", Role: "user", Bucket: "acme-two", Quota: "1T"})
	if err == nil || !strings.Contains(err.Error(), "user creation rolled back") {
		t.Fatalf("err = %v", err)
	}
	if m := gw.mutations(); len(m) != 2 || !strings.HasPrefix(m[0], "PATCH /create-user") || !strings.HasPrefix(m[1], "PATCH /delete-user?access=acme2") {
		t.Fatalf("gateway requests: %v", m)
	}
}

func TestSetQuota(t *testing.T) {
	svc, z, _ := newTestService(t)
	c, err := svc.SetQuota("acme-web", "2T", false)
	if err != nil || c.Old != 1<<40 || c.New != 2<<40 {
		t.Fatalf("set: %+v %v", c, err)
	}
	want := []string{"set", "quota=2199023255552", "--", "tank/s3/buckets/acme-web"}
	if got := z.ran("set"); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Fatalf("set args: %v", got)
	}

	for _, in := range []string{"100G", "31T"} {
		if _, err := svc.SetQuota("acme-web", in, false); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", in, err)
		}
	}
	if _, err := svc.SetQuota("acme-web", "", true); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("unlimited with required: %v", err)
	}
	if _, err := svc.SetQuota("acme-missing", "1T", false); !errors.Is(err, ErrBucketNotFound) {
		t.Errorf("missing: %v", err)
	}
	if len(z.ran("set")) != 1 {
		t.Fatalf("refused changes ran zfs set: %v", z.ran("set"))
	}

	svc.Cfg.Limits.Quota.Min = 0
	_, err = svc.SetQuota("acme-web", "100G", false)
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "quota 100G is below the used space 512G of acme-web; writes would stop") {
		t.Fatalf("below usage: %v", err)
	}
	if _, err := svc.DryRun().SetQuota("acme-web", "100G", false); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("dry run below usage: %v", err)
	}
	if len(z.ran("set")) != 1 {
		t.Fatalf("below usage ran zfs set: %v", z.ran("set"))
	}
	svc.Cfg.Limits.Quota.Required = false
	if _, err := svc.SetQuota("acme-web", "", true); err != nil {
		t.Fatal(err)
	}
	if got := z.ran("set"); got[len(got)-1][1] != "quota=none" {
		t.Fatalf("unlimited: %v", got)
	}
}
