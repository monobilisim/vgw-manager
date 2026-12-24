package cli

import (
	"bytes"
	"encoding/json"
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

type fakeZFS struct {
	list  string
	calls []string
}

func (f *fakeZFS) Run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "list":
		return []byte(f.list), nil
	case "get":
		return []byte("yes\n"), nil
	}
	return nil, nil
}

func (f *fakeZFS) changes() []string {
	var out []string
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "list ") && !strings.HasPrefix(c, "get ") {
			out = append(out, c)
		}
	}
	return out
}

// fakeGW holds acme-web (owner acme, public policy) and acme-empty (owner acme).
type fakeGW struct{ changes []string }

func (g *fakeGW) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSuffix(r.URL.RawQuery, "=")
	switch {
	case r.Method == http.MethodPatch && r.URL.Path == "/list-buckets":
		io.WriteString(w, `<ListBucketsResult><Buckets><Name>acme-web</Name><Owner>acme</Owner></Buckets>`+
			`<Buckets><Name>acme-empty</Name><Owner>acme</Owner></Buckets></ListBucketsResult>`)
	case r.Method == http.MethodGet && q == "policy" && r.URL.Path == "/acme-web":
		io.WriteString(w, `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject"}]}`)
	case r.Method == http.MethodGet && q == "policy":
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodGet && q == "acl":
		io.WriteString(w, `<AccessControlPolicy><Owner><ID>acme</ID></Owner><AccessControlList></AccessControlList></AccessControlPolicy>`)
	default:
		g.changes = append(g.changes, r.Method+" "+r.URL.Path)
	}
}

type env struct {
	app *app
	zfs *fakeZFS
	gw  *fakeGW
	out *bytes.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	gw := &fakeGW{}
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	users := filepath.Join(dir, "users.json")
	os.WriteFile(users, []byte(`{"accessAccounts":{"acme":{"access":"acme","secret":"s3cret","role":"user"},"globex":{"access":"globex","secret":"x","role":"userplus"}}}`), 0o600)
	empty := t.TempDir()

	cfg := config.Default()
	cfg.AdminAccess, cfg.AdminSecret, cfg.EndpointURL, cfg.UsersJSONPath = "root", "secret", srv.URL, users
	z := &fakeZFS{list: "tank/s3/buckets\t/tank/s3/buckets\t0\t1099511627776\t10995116277760\tyes\n" +
		"tank/s3/buckets/acme-web\t/tank/s3/buckets/acme-web\t1099511627776\t1073741824\t1098437885952\tyes\n" +
		"tank/s3/buckets/acme-empty\t" + empty + "\t1099511627776\t0\t1099511627776\tyes\n"}
	svc := services.New(cfg)
	svc.ZFS = z
	out := &bytes.Buffer{}
	return &env{app: &app{version: "test", in: strings.NewReader(""), out: out, errOut: io.Discard, cfg: cfg, base: svc}, zfs: z, gw: gw, out: out}
}

func (e *env) run(stdin string, args ...string) int {
	e.app.in = strings.NewReader(stdin)
	e.out.Reset()
	e.app.jsonOut, e.app.dryRun, e.app.yes = false, false, false
	return e.app.run(args)
}

func TestJSONOutput(t *testing.T) {
	cmds := [][]string{
		{"user", "list"},
		{"user", "info", "acme"},
		{"user", "create", "initech"},
		{"user", "update", "acme", "--role", "userplus"},
		{"user", "delete", "globex", "--yes"},
		{"bucket", "list"},
		{"bucket", "info", "acme-web"},
		{"bucket", "create", "acme-new", "--quota", "2T", "--owner", "acme"},
		{"bucket", "quota", "acme-web", "2T"},
		{"bucket", "owner", "acme-web", "globex"},
		{"bucket", "public", "acme-empty", "--yes"},
		{"bucket", "private", "acme-web"},
		{"bucket", "delete", "acme-empty", "--yes"},
		{"provision", "acme-two", "--access", "acme2"},
	}
	for _, args := range cmds {
		e := newEnv(t)
		if code := e.run("", append(args, "--json")...); code != 0 {
			t.Errorf("%v: exit %d", args, code)
			continue
		}
		if !json.Valid(e.out.Bytes()) || e.out.Len() == 0 {
			t.Errorf("%v: invalid JSON: %q", args, e.out.String())
		}
	}

	e := newEnv(t)
	e.run("", "bucket", "info", "acme-web", "--json")
	var info struct {
		Name         string `json:"name"`
		QuotaBytes   int64  `json:"quotaBytes"`
		UsagePercent *int   `json:"usagePercent"`
		Public       bool   `json:"public"`
		Access       struct {
			PolicyPublic bool `json:"policyPublic"`
		} `json:"access"`
	}
	if err := json.Unmarshal(e.out.Bytes(), &info); err != nil || info.QuotaBytes != 1<<40 || info.UsagePercent == nil || !info.Public || !info.Access.PolicyPublic {
		t.Errorf("bucket info: %+v %v", info, err)
	}
}

func TestDryRun(t *testing.T) {
	cmds := [][]string{
		{"bucket", "create", "acme-new", "--quota", "2T", "--owner", "acme"},
		{"bucket", "quota", "acme-web", "3T"},
		{"bucket", "delete", "acme-empty"},
		{"bucket", "owner", "acme-web", "globex"},
		{"bucket", "public", "acme-empty"},
		{"bucket", "private", "acme-web"},
		{"user", "create", "initech"},
		{"user", "delete", "globex"},
		{"provision", "acme-two", "--access", "acme2"},
	}
	for _, args := range cmds {
		e := newEnv(t)
		if code := e.run("", append(args, "--dry-run", "--json")...); code != 0 {
			t.Errorf("%v: exit %d", args, code)
		}
		var res struct {
			DryRun  bool     `json:"dryRun"`
			Actions []string `json:"actions"`
		}
		if err := json.Unmarshal(e.out.Bytes(), &res); err != nil || !res.DryRun || len(res.Actions) == 0 {
			t.Errorf("%v: %q %v", args, e.out.String(), err)
		}
		if c := e.zfs.changes(); len(c) != 0 || len(e.gw.changes) != 0 {
			t.Errorf("%v changed state: zfs %v gateway %v", args, c, e.gw.changes)
		}
	}
	e := newEnv(t)
	if code := e.run("", "bucket", "create", "acme-big", "--quota", "40T", "--dry-run"); code != 1 {
		t.Errorf("dry run over the limit: exit %d", code)
	}
}

func TestConfirm(t *testing.T) {
	e := newEnv(t)
	if code := e.run("no\n", "bucket", "delete", "acme-empty"); code != 1 || len(e.zfs.changes()) != 0 {
		t.Fatalf("declined: exit %d, changes %v", code, e.zfs.changes())
	}
	if code := e.run("yes\n", "bucket", "delete", "acme-empty"); code != 0 || len(e.zfs.changes()) != 1 {
		t.Fatalf("confirmed: exit %d, changes %v", code, e.zfs.changes())
	}
	e.gw.changes = nil
	if code := e.run("", "user", "delete", "globex"); code != 1 || len(e.gw.changes) != 0 {
		t.Fatalf("user delete without yes: exit %d %v", code, e.gw.changes)
	}
}

func TestAuditExitCode(t *testing.T) {
	e := newEnv(t)
	// globex is userplus (info) and owns nothing (warn): exit 1.
	if code := e.run("", "audit"); code != 1 {
		t.Fatalf("exit %d:\n%s", code, e.out.String())
	}
	e.zfs.list += "tank/s3/buckets/acme-free\t/tank/s3/buckets/acme-free\t0\t0\t0\tyes\n"
	if code := e.run("", "audit", "--json"); code != 2 || !json.Valid(e.out.Bytes()) {
		t.Fatalf("crit: exit %d %s", code, e.out.String())
	}
}

// TestCommandTree checks that every operation of the old flag interface has a command.
func TestCommandTree(t *testing.T) {
	root := (&app{}).rootCmd()
	for _, path := range []string{
		"serve", "update", "version", "config show", "config init", "audit", "provision",
		"user list", "user info", "user create", "user update", "user delete",
		"bucket list", "bucket info", "bucket create", "bucket quota", "bucket delete",
		"bucket owner", "bucket public", "bucket private",
	} {
		cmd, rest, err := root.Find(strings.Fields(path))
		if err != nil || len(rest) != 0 || cmd.CommandPath() != "vgw-manager "+path {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, flag := range []string{"config", "json", "dry-run", "yes"} {
		if root.PersistentFlags().Lookup(flag) == nil {
			t.Errorf("missing --%s", flag)
		}
	}
}

func TestTextOutput(t *testing.T) {
	e := newEnv(t)
	e.run("", "bucket", "owner", "acme-web", "globex", "--keep-policy=false")
	if !strings.Contains(e.out.String(), "changed to globex") {
		t.Errorf("owner: %q", e.out.String())
	}
	e.run("", "user", "list")
	if !strings.Contains(e.out.String(), "s3cret") {
		t.Errorf("user list must show secrets: %q", e.out.String())
	}
}
