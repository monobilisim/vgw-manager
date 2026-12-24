package services

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/monobilisim/vgw-manager/config"
)

// fakeZFS answers zfs commands by subcommand and records every call.
type fakeZFS struct {
	calls [][]string
	out   map[string]string // subcommand -> output
	fail  map[string]bool   // subcommand -> return an error
	hook  func(args []string)
}

func (f *fakeZFS) Run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	if f.hook != nil {
		f.hook(args)
	}
	if f.fail[args[0]] {
		return []byte("zfs failed"), fmt.Errorf("exit status 1")
	}
	return []byte(f.out[args[0]]), nil
}

// ran returns the calls of one subcommand.
func (f *fakeZFS) ran(sub string) [][]string {
	var out [][]string
	for _, c := range f.calls {
		if c[0] == sub {
			out = append(out, c)
		}
	}
	return out
}

// fakeGW is a VersityGW stand-in. Responses are keyed by "METHOD /path?query" or
// "METHOD /path"; unknown requests answer 200 with an empty body.
type fakeGW struct {
	mu     sync.Mutex
	reqs   []string
	bodies []string
	resp   map[string]fakeResp
}

type fakeResp struct {
	status int
	body   string
}

func (g *fakeGW) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	b, _ := io.ReadAll(r.Body)
	g.reqs = append(g.reqs, key+"?"+r.URL.RawQuery)
	g.bodies = append(g.bodies, string(b))
	res, ok := g.resp[key+"?"+strings.TrimSuffix(r.URL.RawQuery, "=")]
	if !ok {
		res, ok = g.resp[key]
	}
	if ok {
		w.WriteHeader(res.status)
		io.WriteString(w, res.body)
	}
}

// mutations returns the requests that would change gateway state.
func (g *fakeGW) mutations() []string {
	var out []string
	for _, r := range g.reqs {
		if !strings.HasPrefix(r, "GET ") && !strings.HasPrefix(r, "PATCH /list-") {
			out = append(out, r)
		}
	}
	return out
}

const zfsList = "tank/s3/buckets\t/tank/s3/buckets\t0\t3298534883328\t7696581394432\tyes\n" +
	"tank/s3/buckets/acme-web\t/tank/s3/buckets/acme-web\t1099511627776\t549755813888\t549755813888\tyes\n" +
	"tank/s3/buckets/acme-logs\t/tank/s3/buckets/acme-logs\t0\t1073741824\t7696581394432\tyes\n"

// newTestService returns a Service wired to a fake zfs and a fake gateway.
func newTestService(t *testing.T) (*Service, *fakeZFS, *fakeGW) {
	t.Helper()
	gw := &fakeGW{resp: map[string]fakeResp{"PATCH /list-buckets": {200, "<ListBucketsResult></ListBucketsResult>"}}}
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	cfg := config.Default()
	cfg.AdminAccess, cfg.AdminSecret, cfg.EndpointURL = "root", "secret", srv.URL
	cfg.UsersJSONPath = writeUsers(t, `{"accessAccounts":{"acme":{"access":"acme","secret":"s","role":"user"},"globex":{"access":"globex","secret":"s","role":"userplus"}}}`)
	z := &fakeZFS{out: map[string]string{"list": zfsList, "get": "yes\n"}, fail: map[string]bool{}}
	svc := New(cfg)
	svc.ZFS = z
	return svc, z, gw
}

func writeUsers(t *testing.T, body string) string {
	t.Helper()
	p := t.TempDir() + "/users.json"
	if err := writeFile(p, body); err != nil {
		t.Fatal(err)
	}
	return p
}
