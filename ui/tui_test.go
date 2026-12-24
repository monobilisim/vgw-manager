package ui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/monobilisim/vgw-manager/internal/fake"
	"github.com/monobilisim/vgw-manager/services"
)

var driveTimeout = 5 * time.Second

// quitSeen is set when a command returned tea.Quit.
var quitSeen bool

// drive runs a command and feeds the resulting messages back into the model, like the tea runtime.
func drive(t *testing.T, m *model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(driveTimeout):
		t.Fatalf("command did not finish in %s", driveTimeout)
	}
	switch msg := msg.(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			drive(t, m, c)
		}
	case tea.QuitMsg:
		quitSeen = true
	default:
		if strings.Contains(strings.ToLower(fmt.Sprintf("%T", msg)), "blink") {
			return
		}
		_, next := m.Update(msg)
		drive(t, m, next)
	}
}

func press(t *testing.T, m *model, keys ...string) {
	t.Helper()
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		case "right":
			msg = tea.KeyMsg{Type: tea.KeyRight}
		case "backspace":
			msg = tea.KeyMsg{Type: tea.KeyBackspace}
		case "space":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		_, cmd := m.Update(msg)
		drive(t, m, cmd)
	}
}

func typeText(t *testing.T, m *model, s string) {
	t.Helper()
	for _, r := range s {
		press(t, m, string(r))
	}
}

func clear(t *testing.T, m *model, n int) {
	for range n {
		press(t, m, "backspace")
	}
}

func newTestModel(t *testing.T, width int, opts ...func(*fake.World, **services.Service)) (*model, *fake.World) {
	t.Helper()
	planDelay = 0
	quitSeen = false
	dir := t.TempDir()
	w := fake.Demo(dir)
	svc, stop, err := w.Service(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	for _, o := range opts {
		o(w, &svc)
	}
	m := newModel(svc)
	m.host = "demo"
	m.Update(tea.WindowSizeMsg{Width: width, Height: 32})
	drive(t, m, m.Init())
	return m, w
}

func plain(m *model) string { return ansi.Strip(m.View()) }

func checkWidth(t *testing.T, view string, width int) {
	t.Helper()
	for _, l := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(l); w > width {
			t.Errorf("line wider than %d (%d): %q", width, w, ansi.Strip(l))
		}
	}
}

// dump writes the screen to $VGW_DUMP/<name>.txt (with colours) for a look.
func dump(name string, m *model) {
	if dir := os.Getenv("VGW_DUMP"); dir != "" {
		_ = os.WriteFile(dir+"/"+name+".txt", []byte(m.View()), 0o644)
	}
}

func want(t *testing.T, m *model, parts ...string) {
	t.Helper()
	p := plain(m)
	for _, s := range parts {
		if !strings.Contains(p, s) {
			t.Errorf("missing %q in\n%s", s, p)
		}
	}
}

func TestBucketsScreen(t *testing.T) {
	for _, width := range []int{80, 120} {
		m, _ := newTestModel(t, width)
		dump(fmt.Sprintf("buckets-%d", width), m)
		checkWidth(t, m.View(), width)
		want(t, m, "gateway ok", "pool", "9 buckets", "2 without quota", "2 above 80%", "2 public", "gateway only", "acme-prod", "81%")
	}
}

func TestEveryTabOpens(t *testing.T) {
	m, _ := newTestModel(t, 80)
	for _, tab := range []string{"2", "3", "4", "1"} {
		press(t, m, tab)
		dump("tab"+tab, m)
		checkWidth(t, m.View(), 80)
	}
	press(t, m, "2")
	want(t, m, "ACCESS KEY", "SECRET", "Xq3vN8pL", "no bucket", "1 without bucket")
	press(t, m, "3")
	want(t, m, "crit", "beta-backup", "no quota", "no ZFS dataset", "no owner", "public")
	press(t, m, "4")
	want(t, m, "QUOTA", "usageWarnPercent", "acme, beta, gamma", "allowedNetworks")
}

func TestNarrowTerminal(t *testing.T) {
	m, _ := newTestModel(t, 60)
	checkWidth(t, m.View(), 60)
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 20})
	want(t, m, "terminal too narrow")
}

func TestQuitAndBack(t *testing.T) {
	m, _ := newTestModel(t, 80)
	press(t, m, "enter")
	want(t, m, "Buckets › acme-backup", "ACCESS")
	press(t, m, "q")
	if quitSeen {
		t.Fatal("q in details must not quit")
	}
	press(t, m, "esc")
	if m.buckets.detail != "" {
		t.Fatal("esc must go back to the list")
	}
	press(t, m, "q")
	if !quitSeen {
		t.Fatal("q on the main screen must quit")
	}
}

func TestFormTakesQ(t *testing.T) {
	m, _ := newTestModel(t, 80)
	press(t, m, "n")
	typeText(t, m, "acme-q")
	if quitSeen || m.overlay == nil {
		t.Fatal("q must be typed into the form, not quit")
	}
	if v := m.overlay.(*form).val("name"); v != "acme-q" {
		t.Fatalf("name = %q", v)
	}
	press(t, m, "esc")
	if m.overlay != nil {
		t.Fatal("esc must close the form")
	}
}

func TestNewBucketLimits(t *testing.T) {
	m, world := newTestModel(t, 80)
	press(t, m, "n")
	typeText(t, m, "xyz-a")
	want(t, m, "customer identifier")
	clear(t, m, 5)
	typeText(t, m, "acme-new")
	want(t, m, "✓ customer acme")
	press(t, m, "tab")
	clear(t, m, 3)
	typeText(t, m, "40T")
	dump("form-limit", m)
	want(t, m, "above the maximum 30 TiB")
	clear(t, m, 3)
	typeText(t, m, "2T")
	press(t, m, "tab", "tab")
	typeText(t, m, "acme")
	dump("form-ok", m)
	checkWidth(t, m.View(), 80)
	want(t, m, "will run", "zfs      create -o", "mountpoint=", "quota=2199023255552", "change owner of acme-new to acme")
	if strings.Contains(plain(m), "error") {
		t.Fatalf("form should be valid:\n%s", plain(m))
	}
	press(t, m, "enter")
	want(t, m, "bucket acme-new created (quota 2T, owner acme)")
	if b, ok := world.Bucket("acme-new"); !ok || b.Owner != "acme" || b.Quota != 2<<40 {
		t.Fatalf("bucket not created: %+v", b)
	}
}

func TestProvisionShowsSecret(t *testing.T) {
	m, _ := newTestModel(t, 80)
	press(t, m, ":")
	typeText(t, m, "prov")
	press(t, m, "enter")
	want(t, m, "Provision user and bucket", "access key")
	typeText(t, m, "beta-new")
	dump("provision", m)
	want(t, m, "create user beta-new", "change owner of beta-new to beta-new")
	press(t, m, "enter")
	want(t, m, "Created beta-new", "secret", "c copy access + secret")
	var copied string
	copyToClipboard = func(s string) { copied = s }
	press(t, m, "c")
	if !strings.HasPrefix(copied, "Access Key: beta-new\nSecret Key: ") {
		t.Fatalf("copied %q", copied)
	}
}

func TestCopyCopiesTheSelectedRow(t *testing.T) {
	m, _ := newTestModel(t, 80)
	var copied string
	copyToClipboard = func(s string) { copied = s }
	press(t, m, "2", "G", "c")
	if !strings.HasPrefix(copied, "Access Key: old-test\n") {
		t.Fatalf("copied %q", copied)
	}
	press(t, m, "/")
	typeText(t, m, "beta")
	press(t, m, "enter", "c")
	if !strings.HasPrefix(copied, "Access Key: beta\n") {
		t.Fatalf("filtered copy %q", copied)
	}
}

func TestInlineQuota(t *testing.T) {
	m, _ := newTestModel(t, 80)
	m.buckets.selectName(m, "acme-logo")
	press(t, m, "e")
	clear(t, m, 2)
	typeText(t, m, "1T")
	want(t, m, "quota 1T is below the used space 1.6T of acme-logo")
	clear(t, m, 2)
	typeText(t, m, "3T")
	dump("quota-inline", m)
	want(t, m, "acme-logo  quota 2T → 3T", "will run", "set quota=3298534883328")
	press(t, m, "enter")
	want(t, m, "quota of acme-logo: 2T → 3T")
}

func TestDeleteNeedsName(t *testing.T) {
	m, w := newTestModel(t, 80)
	m.buckets.selectName(m, "acme-prod")
	press(t, m, "d")
	want(t, m, "acme-prod is not empty (9.1T used)")
	m.buckets.selectName(m, "beta-archive")
	press(t, m, "d")
	dump("confirm-delete", m)
	want(t, m, "Delete bucket beta-archive?", "Type beta-archive to confirm", "destroy")
	press(t, m, "enter")
	if _, ok := w.Bucket("beta-archive"); !ok {
		t.Fatal("deleted without the name")
	}
	typeText(t, m, "beta-archive")
	press(t, m, "enter")
	if _, ok := w.Bucket("beta-archive"); ok {
		t.Fatal("bucket not deleted")
	}
	want(t, m, "bucket beta-archive deleted")
}

func TestMakePublicNeedsName(t *testing.T) {
	m, w := newTestModel(t, 80)
	m.buckets.selectName(m, "beta-archive")
	press(t, m, "p")
	dump("confirm-public", m)
	want(t, m, "Make beta-archive public?", "Anyone who knows the URL", "public-read policy")
	typeText(t, m, "beta-archive")
	press(t, m, "enter")
	if b, _ := w.Bucket("beta-archive"); b.Policy == "" {
		t.Fatal("policy not set")
	}
}

func TestOwnerChangeKeepsPolicy(t *testing.T) {
	m, w := newTestModel(t, 80)
	m.buckets.selectName(m, "acme-prod")
	press(t, m, "o")
	dump("owner-change", m)
	want(t, m, "Change owner of acme-prod", "has a policy (public read)", "[x]", "apply the policy and public read ACL again")
	typeText(t, m, "acme")
	want(t, m, "apply the policy of acme-prod again")
	press(t, m, "enter")
	if b, _ := w.Bucket("acme-prod"); b.Owner != "acme" || b.Policy == "" {
		t.Fatalf("owner change: %+v", b)
	}
	m.buckets.selectName(m, "beta-media")
	press(t, m, "o")
	want(t, m, "has public ACL grants")
	typeText(t, m, "gamma")
	want(t, m, "set the ACL of beta-media to public-read")
	press(t, m, "enter")
	if b, _ := w.Bucket("beta-media"); b.Owner != "gamma" || len(b.ACLPublic) != 1 {
		t.Fatalf("public read ACL not restored: %+v", b)
	}
}

func TestBucketDetailAccess(t *testing.T) {
	m, _ := newTestModel(t, 80)
	m.buckets.selectName(m, "acme-prod")
	press(t, m, "enter")
	dump("detail-policy", m)
	want(t, m, "public", "2 statements", "anyone (*)", "s3:GetObject", "no public grants")
	press(t, m, "v")
	want(t, m, `"Principal": "*"`, "c copy json")
	press(t, m, "esc", "esc")
	m.buckets.selectName(m, "beta-media")
	press(t, m, "enter")
	dump("detail-acl", m)
	want(t, m, "policy       none", "AllUsers: read", "public via acl")
}

func TestSettingsSave(t *testing.T) {
	m, _ := newTestModel(t, 80)
	press(t, m, "4", "down", "down", "enter")
	clear(t, m, 3)
	typeText(t, m, "50T")
	press(t, m, "enter")
	press(t, m, "down", "enter")
	clear(t, m, 2)
	typeText(t, m, "60T")
	press(t, m, "enter")
	want(t, m, "default is outside")
	press(t, m, "esc", "s")
	dump("settings-save", m)
	want(t, m, "Save 1 change to", "max 30T → 50T")
	press(t, m, "y")
	want(t, m, "saved to")
	data, _ := os.ReadFile(m.svc.Cfg.Path())
	if !strings.Contains(string(data), "max: 50TiB") {
		t.Fatalf("not saved:\n%s", data)
	}
}

func TestAuditGoesToItem(t *testing.T) {
	m, _ := newTestModel(t, 80)
	press(t, m, "3")
	for i, f := range m.audit.rows(m) {
		if f.Target == "beta-backup" {
			m.audit.list.cursor = i
		}
	}
	press(t, m, "enter")
	want(t, m, "Buckets › beta-backup")
}

func TestDryRun(t *testing.T) {
	m, w := newTestModel(t, 80, func(_ *fake.World, s **services.Service) { *s = (*s).DryRun() })
	want(t, m, "DRY RUN")
	m.buckets.selectName(m, "beta-archive")
	press(t, m, "d")
	typeText(t, m, "beta-archive")
	press(t, m, "enter")
	dump("dry-run", m)
	want(t, m, "would run", "destroy")
	if _, ok := w.Bucket("beta-archive"); !ok {
		t.Fatal("dry run deleted the bucket")
	}
}

func TestGatewayDown(t *testing.T) {
	m, _ := newTestModel(t, 80, func(w *fake.World, _ **services.Service) { w.Down = true })
	dump("gateway-down", m)
	want(t, m, "gateway unreachable", "503", "r retries", "acme-prod")
}

func TestDeleteUserWithBucketsIsRefused(t *testing.T) {
	m, w := newTestModel(t, 80)
	press(t, m, "2")
	press(t, m, "d") // acme owns acme-backup and acme-logo
	if m.overlay != nil {
		t.Fatal("no confirmation for a user that owns buckets")
	}
	want(t, m, "acme owns acme-backup, acme-logo; change their owner first")
	press(t, m, "G", "d")
	want(t, m, "Delete user old-test?")
	typeText(t, m, "old-test")
	press(t, m, "enter")
	want(t, m, "user old-test deleted")
	_ = w
}
