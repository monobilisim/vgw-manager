package services

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestPolicyPrincipals(t *testing.T) {
	tests := []struct {
		name   string
		policy string
		public bool
		users  string
	}{
		{
			name:   "wildcard principal",
			policy: `{"Statement":[{"Effect":"Allow","Principal":"*"}]}`,
			public: true,
		},
		{
			name:   "wildcard aws principal",
			policy: `{"Statement":[{"Effect":"Allow","Principal":{"AWS":"*"}}]}`,
			public: true,
		},
		{
			name:   "wildcard principal list",
			policy: `{"Statement":[{"Effect":"Allow","Principal":{"AWS":["alice","*"]}}]}`,
			public: true,
			users:  "alice",
		},
		{
			name:   "named principal",
			policy: `{"Statement":[{"Effect":"Allow","Principal":["alice"]},{"Effect":"Allow","Principal":{"AWS":["alice","bob"]}}]}`,
			public: false,
			users:  "alice,bob",
		},
		{
			name:   "wildcard deny",
			policy: `{"Statement":[{"Effect":"Deny","Principal":["*","alice"]}]}`,
			public: false,
		},
		{
			name:   "invalid policy",
			policy: `{"Statement":`,
			public: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			public, users, err := policyPrincipals(tt.policy)
			if tt.name == "invalid policy" {
				if err == nil {
					t.Fatal("expected invalid policy error")
				}
				return
			}
			if err != nil {
				t.Fatalf("policyPrincipals() error = %v", err)
			}
			if public != tt.public || strings.Join(users, ",") != tt.users {
				t.Fatalf("policyPrincipals() = %v %v, want %v %q", public, users, tt.public, tt.users)
			}
		})
	}
}

func TestValidateBucketNameAndAccessKey(t *testing.T) {
	badNames := []string{
		"",
		"../../etc",
		"foo/bar",
		"foo@snap",
		"-option",
		".hidden",
		"trailingdot.",
		"double..dot",
		"UPPER",
		"with space",
		strings.Repeat("a", 64),
	}
	for _, name := range badNames {
		if err := validateBucketName(name); err == nil {
			t.Errorf("validateBucketName(%q) accepted invalid name", name)
		}
	}
	if err := validateBucketName("my-bucket.1"); err != nil {
		t.Errorf("validateBucketName rejected valid name: %v", err)
	}

	badKeys := []string{"", `quote"key`, "back\\slash", "ctrl\x01"}
	for _, key := range badKeys {
		if validAccessKey(key) {
			t.Errorf("validAccessKey(%q) accepted invalid key", key)
		}
	}
	if !validAccessKey("AKIAEXAMPLE123") {
		t.Error("validAccessKey rejected valid key")
	}
}

const (
	listBucketsXML = `<ListBucketsResult><Buckets><Name>acme-api</Name><Owner>acme</Owner></Buckets>` +
		`<Buckets><Name>acme-logs</Name><Owner></Owner></Buckets>` +
		`<Buckets><Name>acme-web</Name><Owner>acme</Owner></Buckets></ListBucketsResult>`
	privateACL = `<AccessControlPolicy><Owner><ID>acme</ID></Owner><AccessControlList><Grant>` +
		`<Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="CanonicalUser"><ID>acme</ID></Grantee>` +
		`<Permission>FULL_CONTROL</Permission></Grant></AccessControlList></AccessControlPolicy>`
	publicACL = `<AccessControlPolicy><Owner><ID>root</ID></Owner><AccessControlList><Grant>` +
		`<Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="Group"><URI>http://acs.amazonaws.com/groups/global/AllUsers</URI></Grantee>` +
		`<Permission>READ</Permission></Grant></AccessControlList></AccessControlPolicy>`
	publicPolicy = `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject"}]}`
)

// gatewayWithBuckets answers like a gateway holding acme-web (public policy),
// acme-logs (no owner, public ACL) and acme-api (no dataset, private).
func gatewayWithBuckets(gw *fakeGW) {
	gw.resp["PATCH /list-buckets"] = fakeResp{200, listBucketsXML}
	gw.resp["GET /acme-web?policy"] = fakeResp{200, publicPolicy}
	gw.resp["GET /acme-logs?policy"] = fakeResp{404, "NoSuchBucketPolicy"}
	gw.resp["GET /acme-api?policy"] = fakeResp{404, "NoSuchBucketPolicy"}
	gw.resp["GET /acme-web?acl"] = fakeResp{200, privateACL}
	gw.resp["GET /acme-logs?acl"] = fakeResp{200, publicACL}
	gw.resp["GET /acme-api?acl"] = fakeResp{200, privateACL}
}

func TestListBucketsOwnersAndPublic(t *testing.T) {
	svc, _, gw := newTestService(t)
	gatewayWithBuckets(gw)
	bs, err := svc.ListBuckets()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, b := range bs {
		got[b.Name] = fmt.Sprintf("owner=%q public=%v dataset=%v", b.Owner, b.Public, b.Dataset)
	}
	want := map[string]string{
		"acme-api":  `owner="acme" public=false dataset=false`,
		"acme-logs": `owner="" public=true dataset=true`,
		"acme-web":  `owner="acme" public=true dataset=true`,
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: %s, want %s", name, got[name], w)
		}
	}
}

func TestChangeOwnerPolicy(t *testing.T) {
	svc, _, gw := newTestService(t)
	gatewayWithBuckets(gw)

	warnings, err := svc.ChangeOwner("acme-web", "globex", true)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("keep policy: %v %v", warnings, err)
	}
	m := gw.mutations()
	if len(m) != 2 || !strings.HasPrefix(m[1], "PUT /acme-web?policy") || !strings.Contains(gw.bodies[len(gw.bodies)-1], `"AWS": "globex"`) {
		t.Fatalf("policy not applied for the new owner: %v", m)
	}

	gw.reqs = nil
	warnings, err = svc.ChangeOwner("acme-web", "globex", false)
	if err != nil || len(warnings) != 2 || len(gw.mutations()) != 1 {
		t.Fatalf("drop policy: %v %v %v", warnings, err, gw.mutations())
	}

	gw.reqs = nil
	warnings, err = svc.ChangeOwner("acme-logs", "globex", true)
	if m := gw.mutations(); err != nil || len(warnings) != 0 || len(m) != 2 || !strings.HasPrefix(m[1], "PUT /acme-logs?acl") {
		t.Fatalf("public read acl not restored: %v %v %v", warnings, err, m)
	}

	gw.resp["GET /acme-logs?acl"] = fakeResp{200, strings.Replace(publicACL, "READ", "WRITE", 1)}
	gw.reqs = nil
	warnings, err = svc.ChangeOwner("acme-logs", "globex", true)
	if err != nil || len(warnings) != 2 || len(gw.mutations()) != 1 {
		t.Fatalf("public write acl must not come back: %v %v %v", warnings, err, gw.mutations())
	}
	if _, err := svc.ChangeOwner("acme-api", "ghost", true); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("missing owner: %v", err)
	}
}

func TestMakePublicNeedsOwner(t *testing.T) {
	svc, _, gw := newTestService(t)
	gatewayWithBuckets(gw)
	if err := svc.MakePublic("acme-logs", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ownerless bucket: %v", err)
	}
	if err := svc.MakePublic("acme-api", ""); err != nil {
		t.Fatal(err)
	}
	if body := gw.bodies[len(gw.bodies)-1]; !strings.Contains(body, `"AWS": "acme"`) {
		t.Fatalf("policy owner: %s", body)
	}
}

func TestDeleteUserOwningBuckets(t *testing.T) {
	svc, _, gw := newTestService(t)
	gatewayWithBuckets(gw)
	err := svc.DeleteUser("acme")
	if !errors.Is(err, ErrUserOwnsBuckets) || !strings.Contains(err.Error(), "acme-api, acme-web") || !strings.Contains(err.Error(), "change their owner first") {
		t.Fatalf("user with buckets: %v", err)
	}
	if m := gw.mutations(); len(m) != 0 {
		t.Fatalf("refused delete must not change anything: %v", m)
	}
	if err := svc.DeleteUser("globex"); err != nil || len(gw.mutations()) != 1 {
		t.Fatalf("user without buckets: %v %v", err, gw.mutations())
	}
}
