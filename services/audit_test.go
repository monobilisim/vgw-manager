package services

import (
	"fmt"
	"strings"
	"testing"
)

func TestAudit(t *testing.T) {
	svc, z, gw := newTestService(t)
	svc.Cfg.Limits.Naming.Customers = []string{"acme"}
	row := func(name string, quota, used int64, mounted string) string {
		return fmt.Sprintf("tank/s3/buckets/%s\t/tank/s3/buckets/%s\t%d\t%d\t%d\t%s\n", name, name, quota, used, quota-used, mounted)
	}
	z.out["list"] = zfsList +
		row("acme-full", 1<<40, 980<<30, "yes") +
		row("acme-hot", 1<<40, 850<<30, "yes") +
		row("acme-big", 40<<40, 0, "yes") +
		row("acme-small", 500<<30, 0, "yes") +
		row("acme-off", 1<<40, 0, "no") +
		row("bad_name", 1<<40, 0, "yes")
	gw.resp["PATCH /list-buckets"] = fakeResp{200, `<ListBucketsResult>` +
		`<Buckets><Name>acme-web</Name><Owner>acme</Owner></Buckets>` +
		`<Buckets><Name>acme-logs</Name><Owner></Owner></Buckets>` +
		`<Buckets><Name>acme-api</Name><Owner>acme</Owner></Buckets>` +
		`<Buckets><Name>acme-full</Name><Owner>ghost</Owner></Buckets>` +
		`<Buckets><Name>acme-hot</Name><Owner>acme</Owner></Buckets>` +
		`<Buckets><Name>acme-big</Name><Owner>root</Owner></Buckets>` +
		`<Buckets><Name>acme-small</Name><Owner>acme</Owner></Buckets>` +
		`<Buckets><Name>acme-off</Name><Owner>acme</Owner></Buckets>` +
		`<Buckets><Name>initech-x</Name><Owner>acme</Owner></Buckets>` +
		`</ListBucketsResult>`}
	for _, b := range []string{"acme-api", "acme-full", "acme-hot", "acme-big", "acme-small", "acme-off", "initech-x"} {
		gw.resp["GET /"+b+"?policy"] = fakeResp{404, "NoSuchBucketPolicy"}
		gw.resp["GET /"+b+"?acl"] = fakeResp{200, privateACL}
	}
	gw.resp["GET /acme-web?policy"] = fakeResp{200, `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject"},` +
		`{"Effect":"Allow","Principal":{"AWS":["acme","globex"]},"Action":"s3:GetObject"}]}`}
	gw.resp["GET /acme-web?acl"] = fakeResp{200, privateACL}
	gw.resp["GET /acme-logs?policy"] = fakeResp{404, "NoSuchBucketPolicy"}
	gw.resp["GET /acme-logs?acl"] = fakeResp{200, publicACL}

	findings, err := svc.Audit()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range findings {
		got = append(got, f.Severity.String()+" "+f.Target+": "+f.Message)
	}
	all := strings.Join(got, "\n")
	want := []string{
		"crit acme-api: no ZFS dataset",
		"crit initech-x: no ZFS dataset",
		"crit acme-logs: no quota",
		"crit acme-full: 95% of quota used",
		"warn acme-hot: 83% of quota used",
		"warn acme-big: quota 40 TiB is above the maximum 30 TiB",
		"warn acme-small: quota 500 GiB is below the minimum 1 TiB",
		"warn acme-off: dataset is not mounted",
		"warn bad_name: dataset is not listed by the gateway",
		"warn acme-logs: no owner",
		"warn acme-full: owner ghost does not exist",
		"info acme-big: owned by the admin account",
		"warn initech-x: name \"initech-x\" must start with a customer identifier",
		"info acme-web: public: policy allows everyone",
		"info acme-logs: public: ACL grants READ to all users",
		"info globex: role userplus can create buckets",
		"info globex: owns no bucket, policy gives access to acme-web",
		"info tank/s3/buckets: bucket quotas add up to",
	}
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(all, "bad_name: no owner") || strings.Contains(all, "acme: owns no bucket") {
		t.Errorf("unexpected findings:\n%s", all)
	}
	if len(findings) != len(want) {
		t.Errorf("got %d findings, want %d:\n%s", len(findings), len(want), all)
	}
	for i := 1; i < len(findings); i++ {
		if findings[i].Severity > findings[i-1].Severity {
			t.Fatalf("not sorted by severity:\n%s", all)
		}
	}
	if gw.mutations() != nil || len(z.calls) != 1 {
		t.Errorf("audit changed something: %v %v", gw.mutations(), z.calls)
	}
}

func TestExitCode(t *testing.T) {
	if c := ExitCode(nil); c != 0 {
		t.Errorf("empty: %d", c)
	}
	if c := ExitCode([]Finding{{Severity: Info}}); c != 0 {
		t.Errorf("info: %d", c)
	}
	if c := ExitCode([]Finding{{Severity: Info}, {Severity: Warn}}); c != 1 {
		t.Errorf("warn: %d", c)
	}
	if c := ExitCode([]Finding{{Severity: Warn}, {Severity: Crit}}); c != 2 {
		t.Errorf("crit: %d", c)
	}
}
