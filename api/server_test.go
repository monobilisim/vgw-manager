package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/services"
)

const tok = "0123456789abcdef0123456789abcdef"

type fakeZFS struct{ changes []string }

func (f *fakeZFS) Run(args ...string) ([]byte, error) {
	switch args[0] {
	case "list":
		return []byte("tank/s3/buckets\t/tank/s3/buckets\t0\t0\t10995116277760\tyes\n" +
			"tank/s3/buckets/acme-web\t/tank/s3/buckets/acme-web\t1099511627776\t0\t1099511627776\tyes\n"), nil
	case "get":
		return []byte("yes\n"), nil
	}
	f.changes = append(f.changes, strings.Join(args, " "))
	return nil, nil
}

// newTestService returns a service whose gateway lists acme-web (owner acme, no policy).
func newTestService(t *testing.T) (*services.Service, *fakeZFS, *[]string) {
	t.Helper()
	var gwChanges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSuffix(r.URL.RawQuery, "=")
		switch {
		case r.URL.Path == "/list-buckets":
			io.WriteString(w, `<ListBucketsResult><Buckets><Name>acme-web</Name><Owner>acme</Owner></Buckets></ListBucketsResult>`)
		case r.Method == http.MethodGet && q == "policy":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && q == "acl":
			io.WriteString(w, `<AccessControlPolicy></AccessControlPolicy>`)
		default:
			gwChanges = append(gwChanges, r.Method+" "+r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	users := filepath.Join(t.TempDir(), "users.json")
	os.WriteFile(users, []byte(`{"accessAccounts":{"acme":{"access":"acme","secret":"s","role":"user"}}}`), 0o600)
	cfg := config.Default()
	cfg.AdminAccess, cfg.AdminSecret, cfg.EndpointURL, cfg.UsersJSONPath = "root", "secret", srv.URL, users
	svc := services.New(cfg)
	z := &fakeZFS{}
	svc.ZFS = z
	return svc, z, &gwChanges
}

func do(h http.Handler, method, path, remote, auth, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remote
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAccess(t *testing.T) {
	svc, _, _ := newTestService(t)

	h := Handler(svc, Options{Token: tok})
	if c := do(h, "GET", "/healthz", "1.2.3.4:1", "", "").Code; c != 200 {
		t.Errorf("healthz: %d", c)
	}
	if c := do(h, "GET", "/v1/buckets", "1.2.3.4:1", "", "").Code; c != 401 {
		t.Errorf("no token: %d", c)
	}
	if c := do(h, "GET", "/v1/buckets", "1.2.3.4:1", "Bearer "+tok, "").Code; c != 200 {
		t.Errorf("token: %d", c)
	}

	h = Handler(svc, Options{AllowedNetworks: []string{"100.64.0.0/10"}})
	if c := do(h, "GET", "/healthz", "8.8.8.8:1", "", "").Code; c != 403 {
		t.Errorf("outside network: %d", c)
	}
	if c := do(h, "GET", "/v1/buckets", "100.88.0.5:1", "", "").Code; c != 200 {
		t.Errorf("inside network: %d", c)
	}

	h = Handler(svc, Options{Token: tok, AllowedNetworks: []string{"10.0.0.0/8"}})
	if c := do(h, "GET", "/v1/buckets", "10.0.0.5:1", "", "").Code; c != 401 {
		t.Errorf("inside network without token: %d", c)
	}
	if c := do(h, "GET", "/v1/buckets", "8.8.8.8:1", "Bearer "+tok, "").Code; c != 403 {
		t.Errorf("token from outside network: %d", c)
	}
}

func TestCheck(t *testing.T) {
	ok := []Options{
		{Listen: "127.0.0.1:8080", Token: tok},
		{Listen: "10.0.0.1:8080", AllowedNetworks: []string{"10.0.0.0/8"}},
		{Listen: "0.0.0.0:8080", Token: tok, AllowedNetworks: []string{"10.0.0.0/8"}},
	}
	bad := []Options{
		{Listen: "127.0.0.1:8080"},
		{Listen: "0.0.0.0:8080", Token: tok},
		{Listen: "127.0.0.1:8080", Token: "short"},
		{Listen: "10.0.0.1:8080", AllowedNetworks: []string{"nope"}},
		{Listen: "nope", Token: tok},
	}
	for _, o := range ok {
		if err := o.Check(); err != nil {
			t.Errorf("%+v: %v", o, err)
		}
	}
	for _, o := range bad {
		if err := o.Check(); err == nil {
			t.Errorf("%+v: expected error", o)
		}
	}
}

func TestEndpoints(t *testing.T) {
	svc, z, gw := newTestService(t)
	h := Handler(svc, Options{Token: tok})
	auth := "Bearer " + tok
	tests := []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/v1/buckets/acme-web", "", 200},
		{"GET", "/v1/buckets/acme-none", "", 404},
		{"GET", "/v1/buckets?noquota=true", "", 200},
		{"GET", "/v1/audit", "", 200},
		{"POST", "/v1/buckets", `{"name":"acme-new","quota":"40T"}`, 400},
		{"POST", "/v1/buckets", `{"name":"acme-new","quota":"100G"}`, 400},
		{"POST", "/v1/buckets", `{"name":"acme-web"}`, 400},
		{"PUT", "/v1/buckets/acme-web/quota", `{"quota":"40T"}`, 400},
		{"PUT", "/v1/buckets/acme-none/quota", `{"quota":"2T"}`, 404},
		{"POST", "/v1/buckets/acme-web/owner", `{"owner":"ghost"}`, 400},
		{"PATCH", "/v1/users/acme", `{}`, 400},
		{"POST", "/v1/provision", `{"access":"acme2","role":"user","bucket":"acme-two","quota":"40T"}`, 400},
		{"POST", "/v1/buckets?dryRun=true", `{"name":"acme-new","quota":"2T","owner":"acme"}`, 200},
		{"PUT", "/v1/buckets/acme-web/quota?dryRun=true", `{"quota":"2T"}`, 200},
		{"POST", "/v1/buckets/acme-web/owner?dryRun=true", `{"owner":"acme"}`, 200},
		{"PATCH", "/v1/users/acme?dryRun=true", `{"newSecret":true}`, 200},
		{"DELETE", "/v1/users/acme", ``, 409},
		{"DELETE", "/v1/users/globex?dryRun=true", ``, 200},
		{"POST", "/v1/provision?dryRun=true", `{"access":"acme2","role":"user","bucket":"acme-two"}`, 200},
	}
	for _, tt := range tests {
		rec := do(h, tt.method, tt.path, "127.0.0.1:1", auth, tt.body)
		if rec.Code != tt.want {
			t.Errorf("%s %s: %d %s", tt.method, tt.path, rec.Code, rec.Body)
		}
		if strings.Contains(tt.path, "dryRun") && !strings.Contains(rec.Body.String(), `"dryRun":true`) {
			t.Errorf("%s %s: not a dry run answer: %s", tt.method, tt.path, rec.Body)
		}
	}
	if len(z.changes) != 0 || len(*gw) != 0 {
		t.Fatalf("changes made: zfs %v gateway %v", z.changes, *gw)
	}

	rec := do(h, "PUT", "/v1/buckets/acme-web/quota", "127.0.0.1:1", auth, `{"quota":"2T"}`)
	if rec.Code != 200 || len(z.changes) != 1 || z.changes[0] != "set quota=2199023255552 -- tank/s3/buckets/acme-web" {
		t.Fatalf("quota: %d %s %v", rec.Code, rec.Body, z.changes)
	}
}
