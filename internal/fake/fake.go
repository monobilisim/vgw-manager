// Package fake is an in-memory VersityGW and zfs for the TUI tests and the demo.
// Nothing in it talks to a real system.
package fake

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

// Bucket is one bucket of the fake world. A bucket without Dataset exists only
// in the gateway; Quota 0 means no quota.
type Bucket struct {
	Name      string
	Owner     string
	Dataset   bool
	Quota     int64
	Used      int64
	Policy    string
	ACLPublic []string // permissions granted to AllUsers
}

// World holds the buckets and users. It answers zfs commands (Run) and
// VersityGW requests (ServeHTTP) from the same state.
type World struct {
	mu        sync.Mutex
	Base      string // zfsPoolBase
	MountDir  string // mountBase; the directories are simulated, nothing is created there
	PoolSize  int64
	UsersPath string
	// Latency delays every gateway request; zfs commands wait a quarter of it.
	Latency time.Duration
	// Down makes every gateway request fail with 503.
	Down bool

	buckets map[string]*Bucket
	users   map[string]models.User
}

// New returns an empty world that keeps its users.json in dir.
func New(dir string) *World {
	return &World{
		Base:      "tank/s3/buckets",
		MountDir:  "/tank/s3/buckets",
		PoolSize:  100 << 40,
		UsersPath: filepath.Join(dir, "users.json"),
		buckets:   map[string]*Bucket{},
		users:     map[string]models.User{},
	}
}

// AddUser adds an account and rewrites users.json.
func (w *World) AddUser(u models.User) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.users[u.Access] = u
	w.saveUsers()
}

// AddBucket adds a bucket. Its directory looks empty unless Used > 0.
func (w *World) AddBucket(b Bucket) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buckets[b.Name] = &b
}

// ListDir answers the bucket emptiness check from the simulated directories.
func (w *World) ListDir(dir string) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	name, ok := strings.CutPrefix(dir, w.MountDir+"/")
	b := w.buckets[name]
	if !ok || b == nil || !b.Dataset {
		return nil, fmt.Errorf("open %s: no such file or directory", dir)
	}
	if b.Used > 0 {
		return []string{"object"}, nil
	}
	return nil, nil
}

// Bucket returns a copy of one bucket.
func (w *World) Bucket(name string) (Bucket, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	b, ok := w.buckets[name]
	if !ok {
		return Bucket{}, false
	}
	return *b, true
}

func (w *World) saveUsers() {
	data, _ := json.MarshalIndent(models.UsersJSON{AccessAccounts: w.users}, "", "  ")
	_ = os.WriteFile(w.UsersPath, data, 0o600)
}

// Service writes a config file into dir, starts the fake gateway and returns a
// Service wired to it. stop shuts the gateway down.
func (w *World) Service(dir string) (svc *services.Service, stop func(), err error) {
	srv := httptest.NewServer(w)
	cfgPath := filepath.Join(dir, "vgw-manager.yaml")
	cfg := config.Default()
	cfg.AdminAccess, cfg.AdminSecret = "admin", "demo-secret"
	cfg.EndpointURL = srv.URL
	cfg.UsersJSONPath = w.UsersPath
	cfg.ZFSPoolBase = w.Base
	cfg.MountBase = w.MountDir
	cfg.Limits.Naming.Customers = []string{"acme", "beta", "gamma"}
	data, err := yaml.Marshal(cfg)
	if err == nil {
		err = os.WriteFile(cfgPath, data, 0o600)
	}
	if err != nil {
		srv.Close()
		return nil, nil, err
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		srv.Close()
		return nil, nil, err
	}
	svc = services.New(loaded)
	svc.ZFS = w
	svc.ListDir = w.ListDir
	return svc, srv.Close, nil
}

func (w *World) delay(d time.Duration) {
	if d > 0 {
		time.Sleep(d)
	}
}

// Run answers the zfs commands vgw-manager uses.
func (w *World) Run(args ...string) ([]byte, error) {
	w.delay(w.Latency / 4)
	w.mu.Lock()
	defer w.mu.Unlock()
	fail := func(format string, a ...any) ([]byte, error) {
		return []byte(fmt.Sprintf(format, a...)), fmt.Errorf("exit status 1")
	}
	path := args[len(args)-1]
	name := strings.TrimPrefix(path, w.Base+"/")
	b := w.buckets[name]
	if path != w.Base && (b == nil || !b.Dataset) && args[0] != "create" && args[0] != "list" {
		return fail("cannot open '%s': dataset does not exist\n", path)
	}
	switch args[0] {
	case "list":
		return []byte(w.list()), nil
	case "get":
		return []byte("yes\n"), nil
	case "create":
		if b != nil && b.Dataset {
			return fail("cannot create '%s': dataset already exists\n", path)
		}
		nb := &Bucket{Name: name, Dataset: true}
		if b != nil { // the gateway already had a directory of that name
			nb.Owner = b.Owner
		}
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-o" {
				if q, ok := strings.CutPrefix(args[i+1], "quota="); ok {
					nb.Quota, _ = strconv.ParseInt(q, 10, 64)
				}
			}
		}
		w.buckets[name] = nb
		return nil, nil
	case "set":
		v, _ := strings.CutPrefix(args[1], "quota=")
		if v == "none" {
			b.Quota = 0
		} else {
			b.Quota, _ = strconv.ParseInt(v, 10, 64)
		}
		return nil, nil
	case "destroy":
		delete(w.buckets, name)
		return nil, nil
	}
	return fail("unknown zfs command %q\n", args[0])
}

func (w *World) list() string {
	var used int64
	for _, b := range w.buckets {
		if b.Dataset {
			used += b.Used
		}
	}
	free := w.PoolSize - used
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s\t/%s\t0\t%d\t%d\tyes\n", w.Base, w.Base, used, free)
	for _, n := range w.names() {
		b := w.buckets[n]
		if !b.Dataset {
			continue
		}
		avail := free
		if b.Quota > 0 {
			avail = min(free, max(0, b.Quota-b.Used))
		}
		fmt.Fprintf(&sb, "%s/%s\t%s\t%d\t%d\t%d\tyes\n", w.Base, n, filepath.Join(w.MountDir, n), b.Quota, b.Used, avail)
	}
	return sb.String()
}

func (w *World) names() []string {
	names := make([]string, 0, len(w.buckets))
	for n := range w.buckets {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

type account struct {
	Access    string `xml:"Access"`
	Secret    string `xml:"Secret"`
	Role      string `xml:"Role"`
	UserID    int    `xml:"UserID"`
	GroupID   int    `xml:"GroupID"`
	ProjectID int    `xml:"ProjectID"`
}

type mutableProps struct {
	Secret *string `xml:"Secret"`
	Role   string  `xml:"Role"`
}

const allUsers = "http://acs.amazonaws.com/groups/global/AllUsers"

// ServeHTTP answers the admin API and the S3 bucket calls vgw-manager makes.
func (w *World) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w.delay(w.Latency)
	body, _ := io.ReadAll(r.Body)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Down {
		http.Error(rw, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	fail := func(code int, s3code string) {
		rw.WriteHeader(code)
		fmt.Fprintf(rw, "<Error><Code>%s</Code></Error>", s3code)
	}
	switch r.URL.Path {
	case "/list-buckets":
		var sb strings.Builder
		sb.WriteString("<ListBucketsResult>")
		for _, n := range w.names() {
			fmt.Fprintf(&sb, "<Buckets><Name>%s</Name><Owner>%s</Owner></Buckets>", n, w.buckets[n].Owner)
		}
		sb.WriteString("</ListBucketsResult>")
		io.WriteString(rw, sb.String())
		return
	case "/create-user":
		var a account
		if xml.Unmarshal(body, &a) != nil || a.Access == "" {
			fail(400, "InvalidRequest")
			return
		}
		if _, ok := w.users[a.Access]; ok {
			fail(409, "UserAlreadyExists")
			return
		}
		w.users[a.Access] = models.User(a)
		w.saveUsers()
		return
	case "/update-user":
		u, ok := w.users[q.Get("access")]
		if !ok {
			fail(404, "NoSuchUser")
			return
		}
		var p mutableProps
		_ = xml.Unmarshal(body, &p)
		if p.Secret != nil {
			u.Secret = *p.Secret
		}
		if p.Role != "" {
			u.Role = p.Role
		}
		w.users[u.Access] = u
		w.saveUsers()
		return
	case "/delete-user":
		if _, ok := w.users[q.Get("access")]; !ok {
			fail(404, "NoSuchUser")
			return
		}
		delete(w.users, q.Get("access"))
		w.saveUsers()
		return
	case "/change-bucket-owner/":
		b := w.buckets[q.Get("bucket")]
		if b == nil {
			fail(404, "NoSuchBucket")
			return
		}
		// Like VersityGW: the new ACL replaces the old one and the policy is gone.
		b.Owner, b.Policy, b.ACLPublic = q.Get("owner"), "", nil
		return
	}
	b := w.buckets[strings.Trim(r.URL.Path, "/")]
	if b == nil {
		fail(404, "NoSuchBucket")
		return
	}
	_, isPolicy := q["policy"]
	_, isACL := q["acl"]
	switch {
	case isPolicy && r.Method == http.MethodGet:
		if b.Policy == "" {
			fail(404, "NoSuchBucketPolicy")
			return
		}
		io.WriteString(rw, b.Policy)
	case isPolicy && r.Method == http.MethodPut:
		b.Policy = string(body)
	case isPolicy && r.Method == http.MethodDelete:
		b.Policy = ""
		rw.WriteHeader(http.StatusNoContent)
	case isACL && r.Method == http.MethodGet:
		var sb strings.Builder
		fmt.Fprintf(&sb, "<AccessControlPolicy><Owner><ID>%s</ID></Owner><AccessControlList>", b.Owner)
		if b.Owner != "" {
			fmt.Fprintf(&sb, "<Grant><Grantee><ID>%s</ID></Grantee><Permission>FULL_CONTROL</Permission></Grant>", b.Owner)
		}
		for _, p := range b.ACLPublic {
			fmt.Fprintf(&sb, "<Grant><Grantee><URI>%s</URI></Grantee><Permission>%s</Permission></Grant>", allUsers, p)
		}
		sb.WriteString("</AccessControlList></AccessControlPolicy>")
		io.WriteString(rw, sb.String())
	case isACL && r.Method == http.MethodPut:
		switch r.Header.Get("X-Amz-Acl") {
		case "private":
			b.ACLPublic = nil
		case "public-read":
			b.ACLPublic = []string{"READ"}
		}
	case r.Method == http.MethodDelete:
		if b.Used > 0 {
			fail(409, "BucketNotEmpty")
			return
		}
		delete(w.buckets, b.Name)
		rw.WriteHeader(http.StatusNoContent)
	default:
		fail(400, "NotImplemented")
	}
}
