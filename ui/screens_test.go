package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/internal/fake"
	"github.com/monobilisim/vgw-manager/services"
)

// TestScreens writes coloured screens of the demo data to $VGW_SCREENS for
// screenshots (freeze turns them into PNG). It is skipped otherwise.
func TestScreens(t *testing.T) {
	dir := os.Getenv("VGW_SCREENS")
	if dir == "" {
		t.Skip("VGW_SCREENS not set")
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	copyToClipboard = func(string) {}
	// The demo config lives in a temp dir; the screens show the real default path.
	save := func(name string, m *model) {
		v := strings.ReplaceAll(m.View(), m.svc.Cfg.Path(), config.DefaultConfigPath)
		_ = os.WriteFile(filepath.Join(dir, name+".ans"), []byte(v), 0o644)
	}
	sized := func(m *model, w, h int) { m.Update(tea.WindowSizeMsg{Width: w, Height: h}) }

	// loading: datasets shown, owners still coming
	{
		d := t.TempDir()
		world := fake.Demo(d)
		svc, stop, _ := world.Service(d)
		defer stop()
		m := newModel(svc)
		m.host = "s3-demo"
		sized(m, 100, 30)
		m.buckets.loading, m.users.loading = true, true
		save("00-loading", m)
		pool, bs, _ := svc.ListZFS()
		m.Update(zfsMsg{pool, bs, nil})
		m.buckets.loading = true
		save("01-loading-owners", m)
	}
	m, _ := newTestModel(t, 100)
	m.host = "s3-demo"
	sized(m, 100, 30)
	save("02-buckets", m)
	sized(m, 80, 26)
	save("03-buckets-80", m)
	sized(m, 100, 30)

	m.buckets.selectName(m, "acme-prod")
	press(t, m, "enter")
	save("04-detail-policy", m)
	press(t, m, "v")
	save("05-policy-json", m)
	press(t, m, "esc", "esc")
	m.buckets.selectName(m, "beta-media")
	press(t, m, "enter")
	save("06-detail-acl", m)
	press(t, m, "esc")

	press(t, m, "n")
	typeText(t, m, "acme-arsiv")
	press(t, m, "tab")
	clear(t, m, 2)
	typeText(t, m, "40T")
	save("07-new-bucket-limit", m)
	clear(t, m, 3)
	typeText(t, m, "2T")
	press(t, m, "tab", "tab")
	typeText(t, m, "acme")
	save("08-new-bucket", m)
	press(t, m, "esc")

	press(t, m, ":")
	save("09-actions", m)
	typeText(t, m, "prov")
	press(t, m, "enter")
	typeText(t, m, "beta-yedek")
	press(t, m, "tab", "tab", "tab", "tab", "tab")
	save("10-provision", m)
	press(t, m, "enter")
	save("11-provision-done", m)
	press(t, m, "esc")

	m.buckets.selectName(m, "acme-logo")
	press(t, m, "e")
	clear(t, m, 2)
	typeText(t, m, "3T")
	save("12-quota-inline", m)
	press(t, m, "esc")

	m.buckets.selectName(m, "acme-prod")
	press(t, m, "o")
	typeText(t, m, "acme")
	save("13-owner-change", m)
	press(t, m, "esc")

	m.buckets.selectName(m, "beta-archive")
	press(t, m, "p")
	typeText(t, m, "beta-arch")
	save("14-confirm-public", m)
	press(t, m, "esc")
	m.buckets.selectName(m, "acme-prod")
	press(t, m, "d")
	save("15-delete-not-empty", m)

	press(t, m, "2")
	save("16-users", m)
	m.users.list.cursor = 1
	press(t, m, "enter")
	save("17-user-detail", m)
	press(t, m, "esc", "d")
	save("18-delete-user-refused", m)
	press(t, m, "esc")

	press(t, m, "3")
	save("19-audit", m)

	press(t, m, "4", "down", "down", "enter")
	clear(t, m, 3)
	typeText(t, m, "20T")
	press(t, m, "enter")
	save("20-settings-unsaved", m)
	press(t, m, "s")
	save("21-settings-save", m)
	press(t, m, "n")

	dry, w := newTestModel(t, 100, func(_ *fake.World, s **services.Service) { *s = (*s).DryRun() })
	dry.host = "s3-demo"
	_ = w
	save("22-dry-run", dry)
	dry.buckets.selectName(dry, "beta-archive")
	press(t, dry, "d")
	typeText(t, dry, "beta-archive")
	press(t, dry, "enter")
	save("23-dry-run-plan", dry)

	down, _ := newTestModel(t, 100, func(w *fake.World, _ **services.Service) { w.Down = true })
	down.host = "s3-demo"
	save("24-gateway-down", down)

	n, _ := newTestModel(t, 80)
	n.host = "s3-demo"
	sized(n, 80, 26)
	n.buckets.selectName(n, "acme-prod")
	press(t, n, "enter")
	save("26-detail-80", n)
	press(t, n, "esc", "n")
	typeText(t, n, "acme-arsiv")
	press(t, n, "tab", "tab", "right")
	save("27-provision-80", n)
	press(t, n, "esc", "2")
	save("28-users-80", n)
	press(t, n, "3")
	save("29-audit-80", n)

	x, _ := newTestModel(t, 100)
	x.host = "s3-demo"
	sized(x, 100, 30)
	x.buckets.selectName(x, "acme-logo")
	press(t, x, "e")
	clear(t, x, 2)
	typeText(t, x, "1T")
	save("30-quota-below-used", x)
	press(t, x, "esc")
	x.buckets.selectName(x, "beta-media")
	press(t, x, "o")
	typeText(t, x, "gamma")
	save("31-owner-change-acl", x)

	help, _ := newTestModel(t, 100)
	help.host = "s3-demo"
	sized(help, 100, 30)
	press(t, help, "?")
	save("25-help", help)
}
