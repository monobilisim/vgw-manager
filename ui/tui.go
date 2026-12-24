// Package ui is the terminal interface of vgw-manager.
package ui

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

// Run starts the TUI and blocks until the user quits.
func Run(svc *services.Service) error {
	_, err := tea.NewProgram(newModel(svc), tea.WithAltScreen()).Run()
	return err
}

const (
	tabBuckets = iota
	tabUsers
	tabAudit
	tabSettings
)

var tabNames = []string{"Buckets", "Users", "Audit", "Settings"}

// planDelay waits for typing to pause before a form is dry-run.
var planDelay = 250 * time.Millisecond

type model struct {
	svc           *services.Service
	host          string
	width, height int
	tab           int

	filter    textinput.Model
	filtering bool
	overlay   overlay
	status    string
	statusErr bool
	warnings  []string
	planSeq   atomic.Int64

	pool    *models.Bucket
	buckets bucketsTab
	users   usersTab
	audit   auditTab
	setting settingsTab
}

func newModel(svc *services.Service) *model {
	f := textinput.New()
	f.Prompt = "/"
	f.Placeholder = "filter"
	host, _ := os.Hostname()
	if u, err := url.Parse(svc.Cfg.EndpointURL); host == "" && err == nil {
		host = u.Host
	}
	m := &model{svc: svc, host: host, filter: f, width: 80, height: 24}
	m.setting.init(svc.Cfg)
	return m
}

func (m *model) Init() tea.Cmd {
	return m.reloadAll()
}

// zfsMsg carries the pool and its datasets; they come first because zfs is local and fast.
type zfsMsg struct {
	pool    models.Bucket
	buckets []models.Bucket
	err     error
}

// gatewayMsg tells whether the gateway answers the admin bucket list.
type gatewayMsg struct{ err error }

// bucketsMsg is the merged list with owners and public state.
type bucketsMsg struct {
	buckets []models.Bucket
	err     error
}

type usersMsg struct {
	users []models.User
	err   error
}

func (m *model) reloadAll() tea.Cmd {
	m.buckets.loading, m.users.loading = true, true
	cmds := []tea.Cmd{m.loadZFS(), m.loadGateway(), m.loadUsers()}
	if m.audit.findings != nil || m.audit.err != nil {
		cmds = append(cmds, m.runAudit())
	}
	return tea.Batch(cmds...)
}

func (m *model) loadZFS() tea.Cmd {
	return func() tea.Msg {
		pool, buckets, err := m.svc.ListZFS()
		return zfsMsg{pool, buckets, err}
	}
}

func (m *model) loadGateway() tea.Cmd {
	return func() tea.Msg {
		_, err := m.svc.VGW.ListBucketOwners()
		return gatewayMsg{err}
	}
}

func (m *model) loadBuckets() tea.Cmd {
	return func() tea.Msg {
		bs, err := m.svc.ListBuckets()
		return bucketsMsg{bs, err}
	}
}

func (m *model) loadUsers() tea.Cmd {
	return func() tea.Msg {
		us, err := m.svc.Users.ListUsers()
		return usersMsg{us, err}
	}
}

// actionMsg ends a change made from a form or a confirmation.
type actionMsg struct {
	status   string
	warnings []string
	err      error
	// show, when set, replaces the closed overlay (a new secret, a dry-run plan).
	show   overlay
	reload bool
	// after runs in Update when the change succeeded.
	after func()
}

// change runs a change in the background. In dry-run mode it runs on a fresh
// dry-run copy of the service and shows the plan instead of changing anything.
func (m *model) change(title string, do func(s *services.Service) (status string, warnings []string, show overlay, err error)) tea.Cmd {
	return func() tea.Msg {
		s := m.svc
		if s.IsDryRun() {
			s = s.DryRun()
		}
		status, warnings, show, err := do(s)
		if err != nil {
			return actionMsg{err: err}
		}
		if s.IsDryRun() {
			body := renderPlan(s.Planned(), "would run", m.width)
			for _, w := range warnings {
				body += "\n" + sAmber.Render("warn   ") + w
			}
			return actionMsg{status: "dry run: nothing changed", show: &textView{title: title + " (dry run)", body: body}}
		}
		return actionMsg{status: status, warnings: warnings, show: show, reload: true}
	}
}

// planMsg is the result of a dry run started by preview.
type planMsg struct {
	seq  int64
	plan []string
	err  error
}

type planner interface{ setPlan(planMsg) }

// preview dry-runs do after typing pauses; only the newest request is applied.
func (m *model) preview(do func(s *services.Service) error) tea.Cmd {
	seq := m.planSeq.Add(1)
	run := func() tea.Msg {
		if m.planSeq.Load() != seq {
			return nil
		}
		d := m.svc.DryRun()
		err := do(d)
		return planMsg{seq: seq, plan: d.Planned(), err: err}
	}
	if planDelay == 0 {
		return run
	}
	return tea.Tick(planDelay, func(time.Time) tea.Msg { return run() })
}

func (m *model) flash(s string, isErr bool) {
	m.status, m.statusErr, m.warnings = s, isErr, nil
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case zfsMsg:
		if msg.err == nil {
			m.pool = &msg.pool
		}
		m.buckets.handleZFS(msg)
		return m, nil
	case gatewayMsg:
		m.buckets.gwErr = msg.err
		m.buckets.gwChecked = true
		if msg.err != nil {
			m.buckets.loading = false
			return m, nil
		}
		return m, m.loadBuckets()
	case bucketsMsg:
		m.buckets.handleFull(msg)
		return m, nil
	case usersMsg:
		m.users.loading = false
		m.users.err = msg.err
		if msg.err == nil {
			m.users.items = msg.users
		}
		return m, nil
	case accessMsg:
		m.buckets.handleAccess(msg)
		return m, m.buckets.afterAccess(m, msg.name)
	case auditMsg:
		m.audit.handle(msg)
		return m, nil
	case deleteCheckMsg:
		return m, m.buckets.handleDeleteCheck(m, msg)
	case planMsg:
		if msg.seq != m.planSeq.Load() {
			return m, nil
		}
		if p, ok := m.overlay.(planner); ok {
			p.setPlan(msg)
		} else if q := m.buckets.quota; q != nil {
			q.setPlan(msg)
		}
		return m, nil
	case actionMsg:
		return m, m.handleAction(msg)
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	if m.filtering {
		var cmd tea.Cmd
		m.filter, cmd = m.filter.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *model) handleAction(msg actionMsg) tea.Cmd {
	if msg.err != nil {
		text := errText(msg.err)
		switch o := m.overlay.(type) {
		case *form:
			o.pending = false
			o.submitErr = text
		default:
			m.overlay = nil
			m.flash(text, true)
		}
		if q := m.buckets.quota; q != nil {
			q.pending = false
			q.planErr = msg.err
		}
		return nil
	}
	if msg.after != nil {
		msg.after()
	}
	m.overlay = msg.show
	m.buckets.quota = nil
	m.flash(msg.status, false)
	m.warnings = msg.warnings
	if msg.reload {
		m.buckets.access = map[string]*accessState{}
		return m.reloadAll()
	}
	return nil
}

func (m *model) key(msg tea.KeyMsg) tea.Cmd {
	k := msg.String()
	if k == "ctrl+c" {
		return tea.Quit
	}
	if o := m.overlay; o != nil {
		closed, cmd := o.update(m, msg)
		if closed && m.overlay == o {
			m.overlay = nil
		}
		return cmd
	}
	if m.buckets.quota != nil {
		return m.buckets.quota.key(m, msg)
	}
	if m.filtering {
		switch k {
		case "esc":
			m.filtering = false
			m.filter.SetValue("")
			m.filter.Blur()
		case "enter":
			m.filtering = false
			m.filter.Blur()
		default:
			var cmd tea.Cmd
			m.filter, cmd = m.filter.Update(msg)
			m.resetCursor()
			return cmd
		}
		return nil
	}
	if m.tab == tabSettings && m.setting.editing {
		return m.setting.key(m, msg)
	}
	m.flash("", false)
	switch k {
	case "q":
		if m.inDetail() {
			m.flash("q quits from the list; esc goes back", false)
			return nil
		}
		return tea.Quit
	case "1", "2", "3", "4":
		return m.switchTab(int(k[0] - '1'))
	case "tab":
		return m.switchTab((m.tab + 1) % len(tabNames))
	case "shift+tab":
		return m.switchTab((m.tab + len(tabNames) - 1) % len(tabNames))
	case "/":
		if m.tab == tabSettings {
			return nil
		}
		m.filtering = true
		m.filter.Focus()
		return textinput.Blink
	case ":":
		m.overlay = newPalette(m)
		return textinput.Blink
	case "r":
		if m.tab == tabAudit {
			return m.runAudit()
		}
		return m.reloadAll()
	case "?":
		m.overlay = &textView{title: "Keys", body: helpText}
		return nil
	case "esc":
		if m.filter.Value() != "" && !m.inDetail() {
			m.filter.SetValue("")
			m.resetCursor()
			return nil
		}
	}
	switch m.tab {
	case tabBuckets:
		return m.buckets.key(m, msg)
	case tabUsers:
		return m.users.key(m, msg)
	case tabAudit:
		return m.audit.key(m, msg)
	case tabSettings:
		return m.setting.key(m, msg)
	}
	return nil
}

func (m *model) inDetail() bool {
	return m.tab == tabBuckets && m.buckets.detail != "" || m.tab == tabUsers && m.users.detail != ""
}

func (m *model) switchTab(t int) tea.Cmd {
	if t == m.tab {
		return nil
	}
	m.tab = t
	m.filter.SetValue("")
	m.filtering = false
	if t == tabAudit && m.audit.findings == nil && !m.audit.loading && m.audit.err == nil {
		return m.runAudit()
	}
	return nil
}

func (m *model) resetCursor() {
	m.buckets.list = list{}
	m.users.list = list{}
	m.audit.list = list{}
}

func (m *model) matches(s ...string) bool {
	f := strings.ToLower(m.filter.Value())
	if f == "" {
		return true
	}
	for _, x := range s {
		if strings.Contains(strings.ToLower(x), f) {
			return true
		}
	}
	return false
}

const minWidth = 60

func (m *model) View() string {
	w := m.width
	if w < minWidth {
		return fmt.Sprintf("terminal too narrow: vgw-manager needs %d columns (now %d)", minWidth, w)
	}
	compact := m.height < 14
	var top []string
	if !compact {
		top = append(top, m.headerView())
	}
	top = append(top, m.tabsView(), "")
	footer := m.footerView()
	bodyH := max(3, m.height-len(top)-lipgloss.Height(footer))

	var body string
	if m.overlay != nil {
		body = m.overlay.view(m, w, bodyH)
	} else {
		switch m.tab {
		case tabBuckets:
			body = m.buckets.view(m, w, bodyH)
		case tabUsers:
			body = m.users.view(m, w, bodyH)
		case tabAudit:
			body = m.audit.view(m, w, bodyH)
		case tabSettings:
			body = m.setting.view(m, w, bodyH)
		}
	}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if len(lines) > bodyH {
		lines = lines[:bodyH]
	}
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, w, "…")
	}
	for len(lines) < bodyH {
		lines = append(lines, "")
	}
	return strings.Join(top, "\n") + "\n" + strings.Join(lines, "\n") + "\n" + footer
}

func (m *model) headerView() string {
	parts := []string{sBold.Render("vgw-manager")}
	if m.host != "" {
		parts = append(parts, m.host)
	}
	parts = append(parts, m.svc.Cfg.ZFSPoolBase)
	b := &m.buckets
	switch {
	case b.gwErr != nil:
		parts = append(parts, sRed.Render("gateway unreachable"))
	case b.gwChecked:
		parts = append(parts, "gateway "+sGreen.Render("ok"))
	default:
		parts = append(parts, sDim.Render("gateway …"))
	}
	if m.pool != nil {
		parts = append(parts, "pool "+short(m.pool.AvailBytes)+" free")
	}
	line := strings.Join(parts, sDim.Render(" · "))
	if !m.svc.IsDryRun() {
		return ansi.Truncate(line, m.width, "…")
	}
	tag := sAmber.Bold(true).Render("DRY RUN") + sAmber.Render(" · nothing changes")
	if m.width < 90 {
		tag = sAmber.Bold(true).Render("DRY RUN")
	}
	room := m.width - ansi.StringWidth(tag) - 2
	line = ansi.Truncate(line, room, "…")
	return line + strings.Repeat(" ", max(2, m.width-ansi.StringWidth(line)-ansi.StringWidth(tag))) + tag
}

func (m *model) tabsView() string {
	var parts []string
	for i, n := range tabNames {
		lbl := fmt.Sprintf("%d %s", i+1, n)
		if i == m.tab {
			parts = append(parts, sTitle.Underline(true).Render(lbl))
		} else {
			parts = append(parts, sDim.Render(lbl))
		}
	}
	s := strings.Join(parts, "   ")
	if m.filtering || m.filter.Value() != "" {
		s += "   " + m.filter.View()
	}
	return ansi.Truncate(s, m.width, "…")
}

func (m *model) footerView() string {
	var hints string
	switch {
	case m.overlay != nil:
		hints = m.overlay.hints(m)
	case m.buckets.quota != nil:
		hints = m.buckets.quota.hints(m)
	case m.filtering:
		hints = "type to filter · enter keep · esc clear"
	case m.tab == tabSettings && m.setting.editing:
		hints = m.setting.hints(m)
	default:
		switch m.tab {
		case tabBuckets:
			hints = m.buckets.hints(m)
		case tabUsers:
			hints = m.users.hints(m)
		case tabAudit:
			hints = m.audit.hints(m)
		case tabSettings:
			hints = m.setting.hints(m)
		}
		global := "/ filter · r refresh · : actions · ? help · q quit"
		if m.tab == tabAudit {
			global = "/ filter · r run again · : actions · ? help · q quit"
		}
		if m.tab == tabSettings {
			global = ": actions · ? help · q quit"
		}
		if ansi.StringWidth(hints+" · "+global) <= m.width {
			hints += " · " + global
		} else {
			hints = packHints(hints, m.width) + "\n" + packHints(global, m.width)
		}
	}
	lines := strings.Split(hints, "\n")
	for i, l := range lines {
		lines[i] = packHints(l, m.width)
	}
	hints = strings.Join(lines, "\n")
	var out []string
	if m.status != "" {
		st := sGreen
		if m.statusErr {
			st = sRed
		}
		out = append(out, wrap(st.Render(m.status), m.width, 0))
	}
	for _, w := range m.warnings {
		out = append(out, wrap(sAmber.Render("warn  ")+w, m.width, 6))
	}
	for _, l := range strings.Split(hints, "\n") {
		out = append(out, sDim.Render(ansi.Truncate(l, m.width, "…")))
	}
	return strings.Join(out, "\n")
}

// packHints breaks "a · b · c" into lines no wider than width, between items.
func packHints(hints string, width int) string {
	var lines []string
	cur := ""
	for _, item := range strings.Split(hints, " · ") {
		switch {
		case cur == "":
			cur = item
		case ansi.StringWidth(cur+" · "+item) <= width:
			cur += " · " + item
		default:
			lines = append(lines, cur)
			cur = item
		}
	}
	return strings.Join(append(lines, cur), "\n")
}

// copyToClipboard uses the local clipboard when there is one and OSC 52 for remote terminals (jump hosts).
var copyToClipboard = func(s string) {
	_ = clipboard.WriteAll(s)
	termenv.DefaultOutput().Copy(s)
}

// credentials is what c copies for a user, the same text as before.
func credentials(u models.User) string {
	return fmt.Sprintf("Access Key: %s\nSecret Key: %s", u.Access, u.Secret)
}

const helpText = `Global
  1-4, tab        switch tab
  :               all actions by name
  /               filter the current list (esc clears)
  r               refresh
  ?               this help
  esc             back
  q               quit from a list (in forms q is typed)
  ctrl+c          quit from anywhere

Buckets
  enter           details: dataset, quota, owner, access (policy and ACL)
  n               new bucket; the owner can be an existing or a new user (provision)
  e               change the quota in place
  o               change owner
  p / P           make public (type the name) / make private
  d               delete (empty buckets only, type the name)
  s               sort: name, usage, no quota first
  v               in details: the raw policy JSON (c copies it)

Users
  enter           details and the buckets the user owns
  n               new user
  e               edit secret or role
  c               copy access key + secret
  d               delete (type the name)

Audit
  enter           go to the bucket or user
  f               fix: quota for quota findings, owner for owner findings
  c / w / i       show or hide crit, warn, info

Settings
  enter           edit the selected limit
  s               save to the config file (shows the changes first)
  esc             discard unsaved changes

Quotas are ZFS quotas: hard limits, writes fail when a bucket is full.`
