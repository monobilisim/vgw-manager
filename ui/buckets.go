package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

type bucketsTab struct {
	loading   bool
	zfsErr    error
	gwErr     error
	fullErr   error
	gwChecked bool
	// zfsItems arrive first; items is the merged list with owners and public state.
	zfsItems []models.Bucket
	items    []models.Bucket
	full     bool

	list   list
	sort   int
	detail string
	access map[string]*accessState
	// ownerAfterAccess opens the owner form once this bucket's access is read.
	ownerAfterAccess string
	quota            *quotaEdit
}

var sortNames = []string{"name", "usage", "no quota first"}

type accessState struct {
	access  *services.Access
	err     error
	loading bool
}

type accessMsg struct {
	name   string
	access services.Access
	err    error
}

func (t *bucketsTab) handleZFS(msg zfsMsg) {
	t.zfsErr = msg.err
	if msg.err == nil {
		t.zfsItems = msg.buckets
	}
	if msg.err != nil && t.gwErr != nil {
		t.loading = false
	}
}

func (t *bucketsTab) handleFull(msg bucketsMsg) {
	t.loading = false
	t.fullErr = msg.err
	if msg.err == nil {
		t.items, t.full = msg.buckets, true
	}
}

// all is the best list known: merged when the gateway answered, else the datasets.
func (t *bucketsTab) all() []models.Bucket {
	if t.full && t.gwErr == nil {
		return t.items
	}
	return t.zfsItems
}

func (t *bucketsTab) known() bool { return t.full && t.gwErr == nil }

func (t *bucketsTab) find(name string) *models.Bucket {
	for i, b := range t.all() {
		if b.Name == name {
			return &t.all()[i]
		}
	}
	return nil
}

func (t *bucketsTab) rows(m *model) []models.Bucket {
	var rows []models.Bucket
	for _, b := range t.all() {
		if m.matches(b.Name, b.Owner) {
			rows = append(rows, b)
		}
	}
	switch t.sort {
	case 1:
		slices.SortStableFunc(rows, func(a, b models.Bucket) int { return services.UsagePercent(b) - services.UsagePercent(a) })
	case 2:
		rank := func(b models.Bucket) int {
			if services.UsagePercent(b) < 0 {
				return 0
			}
			return 1
		}
		slices.SortStableFunc(rows, func(a, b models.Bucket) int { return rank(a) - rank(b) })
	}
	return rows
}

func (t *bucketsTab) selected(m *model) *models.Bucket {
	if t.detail != "" {
		return t.find(t.detail)
	}
	rows := t.rows(m)
	if t.list.cursor < len(rows) {
		b := rows[t.list.cursor]
		return &b
	}
	return nil
}

// selectName moves the cursor to a bucket (used by Audit and Users).
func (t *bucketsTab) selectName(m *model, name string) {
	for i, b := range t.rows(m) {
		if b.Name == name {
			t.list.cursor = i
		}
	}
}

func (m *model) usageStyle(pct int) lipgloss.Style {
	w := m.svc.Cfg.Limits.Warnings
	switch {
	case pct < 0, w.UsageCritPercent > 0 && pct >= w.UsageCritPercent:
		return sRed
	case w.UsageWarnPercent > 0 && pct >= w.UsageWarnPercent:
		return sAmber
	}
	return sDim
}

func (m *model) loadAccess(name string) tea.Cmd {
	t := &m.buckets
	if t.access == nil {
		t.access = map[string]*accessState{}
	}
	if a := t.access[name]; a != nil && (a.loading || a.access != nil) {
		return nil
	}
	t.access[name] = &accessState{loading: true}
	return func() tea.Msg {
		a, err := m.svc.BucketAccess(name)
		return accessMsg{name, a, err}
	}
}

func (t *bucketsTab) handleAccess(msg accessMsg) {
	if t.access == nil {
		t.access = map[string]*accessState{}
	}
	st := &accessState{err: msg.err}
	if msg.err == nil {
		st.access = &msg.access
	}
	t.access[msg.name] = st
}

func (t *bucketsTab) view(m *model, width, height int) string {
	all := t.all()
	switch {
	case t.loading && all == nil && t.zfsErr == nil:
		return sDim.Render("loading buckets…")
	case all == nil && t.zfsErr != nil && t.gwErr != nil:
		return sRed.Render("Buckets could not be loaded") + "\n" + wrap("zfs: "+t.zfsErr.Error(), width, 0) + "\n" +
			wrap("gateway: "+t.gwErr.Error(), width, 0) + "\n\n" + sDim.Render("Check zfsPoolBase and endpointURL in "+m.svc.Cfg.Path()+". Press r to retry.")
	}
	editor := ""
	if t.quota != nil {
		editor = "\n\n" + t.quota.view(m, width)
	}
	if t.detail != "" {
		if b := t.find(t.detail); b != nil {
			return m.bucketDetail(b, width) + editor
		}
		t.detail = ""
	}
	rows := t.rows(m)
	top := t.summary(m, len(rows), width)
	if len(rows) == 0 {
		if m.filter.Value() != "" {
			return top + "\n\n" + sDim.Render(fmt.Sprintf("No bucket matches %q. esc clears the filter.", m.filter.Value()))
		}
		return top + "\n\n" + sDim.Render("No buckets yet. Press n to create one; a quota is required.")
	}
	barW := 10
	pubTitle, pubW := "PUBLIC", 6
	if width < 100 {
		barW, pubTitle, pubW = 6, "PUB", 3
	}
	cols := []column{
		{title: "NAME", max: 30},
		{title: "OWNER", max: 16},
		{title: "QUOTA", width: 6, right: true},
		{title: "USAGE", width: barW + 12},
		{title: pubTitle, width: pubW},
	}
	unknown := cs("…", sDim)
	if t.gwErr != nil {
		unknown = cs("?", sDim)
	}
	var cells [][]cell
	for _, b := range rows {
		owner, pub := unknown, unknown
		if t.known() {
			owner, pub = c(b.Owner), c("")
			if b.Owner == "" {
				owner = cs("none", sAmber)
			}
			if b.Public {
				pub = c(strings.ToLower(pubTitle))
			}
		}
		pct := services.UsagePercent(b)
		var quota, usage cell
		switch {
		case !b.Dataset:
			quota, usage = c("-"), cs("gateway only", sAmber)
		case pct < 0:
			quota = cs("none", sRed)
			usage = c(strings.Repeat(" ", barW) + " " + fit(short(b.UsedBytes), 6, true))
		default:
			st := m.usageStyle(pct)
			pctSt := st
			if w := m.svc.Cfg.Limits.Warnings.UsageWarnPercent; w > 0 && pct < w {
				pctSt = sPlain
			}
			quota = c(short(b.QuotaBytes))
			usage = cparts(append(bar(pct, barW, st), c(" "+fit(short(b.UsedBytes), 6, true)+" "), cs(fit(fmt.Sprintf("%d%%", pct), 4, true), pctSt))...)
		}
		cells = append(cells, []cell{c(b.Name), owner, quota, usage, pub})
	}
	tableH := height - lipgloss.Height(top) - lipgloss.Height(editor)
	return top + "\n" + renderTable(cols, cells, &t.list, width, tableH) + editor
}

func (t *bucketsTab) summary(m *model, shown, width int) string {
	all := t.all()
	parts := []string{plural(len(all), "bucket")}
	if shown != len(all) {
		parts[0] = fmt.Sprintf("%d of %d buckets", shown, len(all))
	}
	noQuota, high, public := 0, 0, 0
	warn := m.svc.Cfg.Limits.Warnings.UsageWarnPercent
	for _, b := range all {
		switch p := services.UsagePercent(b); {
		case p < 0:
			noQuota++
		case warn > 0 && p >= warn:
			high++
		}
		if b.Public {
			public++
		}
	}
	if noQuota > 0 {
		parts = append(parts, sRed.Render(fmt.Sprintf("%d without quota", noQuota)))
	}
	if high > 0 {
		parts = append(parts, sAmber.Render(fmt.Sprintf("%d above %d%%", high, warn)))
	}
	if t.known() && public > 0 {
		parts = append(parts, fmt.Sprintf("%d public", public))
	}
	switch {
	case t.loading && t.known():
		parts = append(parts, sDim.Render("refreshing…"))
	case t.loading:
		parts = append(parts, sDim.Render("loading owners and access…"))
	}
	if t.sort != 0 {
		parts = append(parts, sDim.Render("sorted by "+sortNames[t.sort]))
	}
	s := strings.Join(parts, sDim.Render(" · "))
	if t.gwErr != nil {
		s += "\n" + wrap(sRed.Render("gateway unreachable: ")+strings.TrimSpace(t.gwErr.Error())+". Owners and public state are unknown. r retries.", width, 0)
	} else if t.fullErr != nil {
		s += "\n" + wrap(sRed.Render("owners and access could not be read: ")+t.fullErr.Error(), width, 0)
	}
	if t.zfsErr != nil {
		s += "\n" + wrap(sRed.Render("zfs list failed: ")+t.zfsErr.Error(), width, 0)
	}
	return s
}

func (m *model) userRole(access string) string {
	for _, u := range m.users.items {
		if u.Access == access {
			return u.Role
		}
	}
	return ""
}

func (m *model) bucketDetail(b *models.Bucket, width int) string {
	var s strings.Builder
	line := func(l, v string) { s.WriteString(label(l) + v + "\n") }
	s.WriteString(sDim.Render("Buckets › ") + sBold.Render(b.Name) + "\n\n")
	if b.Dataset {
		line("dataset", m.svc.Cfg.ZFSPoolBase+"/"+b.Name)
		mp := b.Mountpoint
		if !b.Mounted {
			mp += "  " + sAmber.Render("not mounted")
		}
		line("mountpoint", mp)
	} else {
		line("dataset", sAmber.Render("none")+sDim.Render("  only in the gateway; no quota can be set (created through S3?)"))
	}
	switch {
	case !m.buckets.known():
		line("owner", sDim.Render("unknown"))
	case b.Owner == "":
		line("owner", sAmber.Render("none")+sDim.Render("  o sets one"))
	default:
		role := m.userRole(b.Owner)
		if role == "" && m.users.items != nil {
			line("owner", b.Owner+"  "+sAmber.Render("user does not exist"))
		} else {
			line("owner", b.Owner+sDim.Render("  role "+role))
		}
	}
	if cust := services.CustomerOf(m.svc.Cfg.Limits.Naming, b.Name); cust != "" {
		line("customer", cust)
	}
	if b.Dataset {
		pct := services.UsagePercent(*b)
		if pct < 0 {
			line("quota", sRed.Render("none")+sDim.Render("  e sets one"))
			line("used", short(b.UsedBytes))
		} else {
			st := m.usageStyle(pct)
			line("quota", short(b.QuotaBytes)+sDim.Render("  hard limit: writes fail when full"))
			line("used", short(b.UsedBytes)+"  "+st.Render(fmt.Sprintf("%d%%", pct))+"  "+renderCell(cparts(bar(pct, 10, st)...), 10, false, false))
			line("available", short(b.AvailBytes))
		}
	}
	s.WriteString("\n" + m.accessView(b, width))
	return s.String()
}

func (m *model) accessView(b *models.Bucket, width int) string {
	w := min(width, 50)
	head := func(tag string) string {
		return sHead.Render("ACCESS") + strings.Repeat(" ", max(2, w-6-len(tag))) + tag + "\n"
	}
	st := m.buckets.access[b.Name]
	switch {
	case m.buckets.gwErr != nil:
		return head("") + sDim.Render("gateway unreachable; access unknown") + "\n"
	case st == nil || st.loading:
		return head("") + sDim.Render("reading policy and ACL…") + "\n"
	case services.IsNotFound(st.err):
		return head("") + sDim.Render("the gateway does not list this bucket") + "\n"
	case st.err != nil:
		return head("") + wrap(sRed.Render("could not read access: ")+st.err.Error(), width, 0) + "\n"
	}
	a := st.access
	var s strings.Builder
	if a.Public {
		s.WriteString(head(sAmber.Render("public")))
	} else {
		s.WriteString(head("private"))
	}
	if a.Policy == "" {
		s.WriteString(label("policy") + "none\n")
	} else {
		stmts := policyStatements(a.Policy)
		s.WriteString(label("policy") + plural(len(stmts), "statement") + "\n")
		for _, l := range stmts {
			s.WriteString("  " + fit(l[0], 11, false) + fit(l[1], 14, false) + " " + fit(l[2], 16, false) + " " + l[3] + "\n")
		}
	}
	owner := "no owner"
	if b.Owner != "" {
		owner = "owner " + b.Owner + ": full control"
	}
	s.WriteString(label("acl") + owner + "\n")
	if len(a.ACLPublicGrants) == 0 {
		s.WriteString(label("") + sDim.Render("no public grants") + "\n")
	}
	for _, g := range a.ACLPublicGrants {
		s.WriteString(label("") + "AllUsers: " + strings.ToLower(g.Permission) + sAmber.Render("   public via acl") + "\n")
	}
	return s.String()
}

func (t *bucketsTab) hints(m *model) string {
	pub := "p public"
	if b := t.selected(m); b != nil && b.Public {
		pub = "P private"
	}
	if t.detail != "" {
		h := "e quota · o owner · " + pub + " · d delete"
		if st := t.access[t.detail]; st != nil && st.access != nil && st.access.Policy != "" {
			h += " · v policy"
		}
		return h + " · esc back"
	}
	return "enter details · n new · e quota · o owner · " + pub + " · d delete · s sort"
}

func (t *bucketsTab) key(m *model, msg tea.KeyMsg) tea.Cmd {
	k := msg.String()
	if t.detail == "" && t.list.nav(k, len(t.rows(m))) {
		return nil
	}
	b := t.selected(m)
	switch k {
	case "enter":
		if t.detail == "" && b != nil {
			t.detail = b.Name
			return m.loadAccess(b.Name)
		}
	case "esc":
		t.detail = ""
	case "s":
		t.sort = (t.sort + 1) % len(sortNames)
	case "n":
		return m.openForm(m.newBucketForm(false))
	case "v":
		if b != nil {
			if st := t.access[b.Name]; st != nil && st.access != nil && st.access.Policy != "" {
				m.overlay = &textView{title: "Policy of " + b.Name, body: prettyJSON(st.access.Policy), copy: st.access.Policy, copyWhat: "json"}
			}
		}
	}
	if b == nil {
		return nil
	}
	switch k {
	case "e":
		return m.editQuota(b)
	case "o":
		return m.changeOwner(b)
	case "p":
		return m.makePublic(b, "")
	case "P":
		return m.makePrivate(b)
	case "d":
		return m.deleteBucket(b)
	}
	return nil
}

func (m *model) openForm(f *form) tea.Cmd {
	m.overlay = f
	return f.init(m)
}

func (m *model) userExists(access string) bool {
	for _, u := range m.users.items {
		if u.Access == access {
			return true
		}
	}
	return false
}

// userMatches lists users starting with prefix, for the owner field.
func (m *model) userMatches(prefix string) []string {
	var out []string
	for _, u := range m.users.items {
		if strings.HasPrefix(u.Access, prefix) {
			out = append(out, u.Access)
		}
	}
	return out
}

func (m *model) bucketExists(name string) bool {
	for _, b := range m.buckets.zfsItems {
		if b.Name == name {
			return true
		}
	}
	for _, b := range m.buckets.items {
		if b.Name == name {
			return true
		}
	}
	return false
}

// newBucketForm creates a bucket. With "new user" as owner it provisions the
// user too (the old Provision form); provision opens it that way.
func (m *model) newBucketForm(provision bool) *form {
	q := m.svc.Cfg.Limits.Quota
	def := ""
	if q.Default > 0 {
		def = short(int64(q.Default))
	}
	owner := choiceField("owner", "owner", "existing user", "new user", "none")
	title := "New bucket"
	if provision {
		owner.choice = 1
		title = "Provision user and bucket"
	}
	f := &form{
		title:  title,
		action: "create",
		fields: []*field{
			textField("name", "name", "", "a-z 0-9 -, 3-63"),
			textField("quota", "quota", def, quotaRules(m)),
			owner,
			textField("user", "user", "", "access key of an existing user"),
			textField("access", "access key", "", "default: bucket name"),
			choiceField("role", "role", "user", "userplus", "admin"),
			textField("secret", "secret", "", "generated if empty"),
			toggleField("more", "more", false, "uid, gid, project id"),
			textField("uid", "uid", "0", ""),
			textField("gid", "gid", "0", ""),
			textField("project", "project id", "0", ""),
		},
	}
	isNew := func(f *form) bool { return f.choice("owner") == "new user" }
	f.get("user").hidden = func(f *form) bool { return f.choice("owner") != "existing user" }
	for _, k := range []string{"access", "role", "secret", "more"} {
		f.get(k).hidden = func(f *form) bool { return !isNew(f) }
	}
	for _, k := range []string{"uid", "gid", "project"} {
		f.get(k).hidden = func(f *form) bool { return !isNew(f) || !f.on("more") }
	}
	for _, k := range []string{"uid", "gid", "project"} {
		f.get(k).input.Width = 10
	}
	access := func(f *form) string {
		if a := f.val("access"); a != "" {
			return a
		}
		return f.val("name")
	}
	f.check = func(f *form) []issue {
		var out []issue
		name := f.val("name")
		switch {
		case name == "":
			out = append(out, f.required("name", "name is required"))
		case m.bucketExists(name):
			out = append(out, issue{"name", sevErr, "a bucket named " + name + " already exists"})
		default:
			warns, err := services.CheckName(m.svc.Cfg.Limits.Naming, name)
			if err != nil {
				out = append(out, issue{"name", sevErr, errText(err)})
			} else if c := services.CustomerOf(m.svc.Cfg.Limits.Naming, name); c != "" {
				out = append(out, issue{"name", sevOK, "customer " + c})
			}
			for _, w := range warns {
				out = append(out, issue{"name", sevWarn, w})
			}
		}
		if n, err := services.ResolveQuota(q, f.val("quota"), false); err != nil {
			out = append(out, issue{"quota", sevErr, errText(err) + " (Settings › quota)"})
		} else if m.pool != nil && n > m.pool.AvailBytes {
			out = append(out, issue{"quota", sevWarn, "quota " + short(n) + " is more than the " + short(m.pool.AvailBytes) + " free in the pool"})
		}
		switch f.choice("owner") {
		case "existing user":
			u := f.val("user")
			switch {
			case u == "":
				out = append(out, f.required("user", "enter the owner's access key"))
			case m.users.items != nil && !m.userExists(u):
				msg := "no user named " + u
				if ms := m.userMatches(u); len(ms) > 0 {
					msg += "; did you mean " + strings.Join(ms[:min(4, len(ms))], ", ")
				}
				out = append(out, issue{"user", sevErr, msg})
			}
		case "new user":
			if a := access(f); a != "" && m.userExists(a) {
				out = append(out, issue{"access", sevErr, "user " + a + " already exists; choose existing user"})
			}
			for _, k := range []string{"uid", "gid", "project"} {
				if _, err := atoi(f.val(k)); err != nil {
					out = append(out, issue{k, sevErr, "must be a whole number"})
				}
			}
		case "none":
			out = append(out, issue{"owner", sevWarn, "without an owner only the admin account can use the bucket"})
		}
		return out
	}
	request := func(f *form) (models.BucketCreateRequest, services.ProvisionRequest) {
		req := models.BucketCreateRequest{Name: f.val("name"), Quota: f.val("quota")}
		if f.choice("owner") == "existing user" {
			req.Owner = f.val("user")
		}
		uid, _ := atoi(f.val("uid"))
		gid, _ := atoi(f.val("gid"))
		pid, _ := atoi(f.val("project"))
		p := services.ProvisionRequest{Access: access(f), Secret: f.val("secret"), Role: f.choice("role"),
			UserID: uid, GroupID: gid, ProjectID: pid, Bucket: req.Name, Quota: req.Quota}
		return req, p
	}
	f.plan = func(f *form) func(s *services.Service) error {
		req, p := request(f)
		if isNew(f) {
			return func(s *services.Service) error { _, err := s.Provision(p); return err }
		}
		return func(s *services.Service) error { _, err := s.CreateBucket(req); return err }
	}
	f.submit = func(f *form) tea.Cmd {
		req, p := request(f)
		if isNew(f) {
			return m.change("Provision", func(s *services.Service) (string, []string, overlay, error) {
				sum, err := s.Provision(p)
				if err != nil {
					return "", nil, nil, err
				}
				body := label("bucket") + sum.Bucket + sDim.Render("  quota ") + quotaText(sum.QuotaBytes) + sDim.Render("  owner ") + sum.Owner + "\n" +
					label("access key") + sum.Access + sDim.Render("  role ") + sum.Role + "\n" +
					label("secret") + sum.Secret + "\n" + label("") + sDim.Render("also in Users › "+sum.Access) + "\n"
				show := &textView{title: "Created " + sum.Bucket, body: body, copyWhat: "access + secret",
					copy: credentials(models.User{Access: sum.Access, Secret: sum.Secret})}
				return "bucket " + sum.Bucket + " and user " + sum.Access + " created", sum.Warnings, show, nil
			})
		}
		return m.change("New bucket", func(s *services.Service) (string, []string, overlay, error) {
			res, err := s.CreateBucket(req)
			if err != nil {
				return "", nil, nil, err
			}
			st := "bucket " + res.Name + " created (quota " + quotaText(res.QuotaBytes)
			if res.Owner != "" {
				st += ", owner " + res.Owner
			}
			return st + ")", res.Warnings, nil, nil
		})
	}
	return f
}

func quotaRules(m *model) string {
	q := m.svc.Cfg.Limits.Quota
	var parts []string
	if q.Required {
		parts = append(parts, "required")
	}
	if q.Min > 0 {
		parts = append(parts, "min "+short(int64(q.Min)))
	}
	if q.Max > 0 {
		parts = append(parts, "max "+short(int64(q.Max)))
	}
	return strings.Join(parts, " · ")
}

// quotaEdit changes a quota in place, under the list or the details.
type quotaEdit struct {
	name         string
	old, used    int64
	input        textinput.Model
	issue        *issue
	confirmLower bool
	pending      bool
	planBox
}

func (m *model) editQuota(b *models.Bucket) tea.Cmd {
	if !b.Dataset {
		m.flash(b.Name+" has no ZFS dataset; a quota needs one", true)
		return nil
	}
	in := textinput.New()
	in.Prompt = ""
	in.Width = 10
	if b.QuotaBytes > 0 {
		in.SetValue(short(b.QuotaBytes))
	}
	in.CursorEnd()
	in.Focus()
	q := &quotaEdit{name: b.Name, old: b.QuotaBytes, used: b.UsedBytes, input: in}
	m.buckets.quota = q
	return tea.Batch(textinput.Blink, q.changed(m))
}

func (q *quotaEdit) changed(m *model) tea.Cmd {
	q.issue, q.confirmLower = nil, false
	n, err := services.ResolveQuota(m.svc.Cfg.Limits.Quota, q.input.Value(), false)
	switch {
	case strings.TrimSpace(q.input.Value()) == "":
		q.issue = &issue{sev: sevErr, text: "enter a quota, e.g. 2T"}
	case err != nil:
		q.issue = &issue{sev: sevErr, text: errText(err)}
	case n < q.used:
		q.issue = &issue{sev: sevErr, text: short(n) + " is below the " + short(q.used) + " already used; writes would fail at once"}
	case n < q.used+q.used/20:
		q.issue = &issue{sev: sevWarn, text: "only " + short(n-q.used) + " above the used space"}
	}
	if q.issue != nil && q.issue.sev == sevErr {
		q.clearPlan()
		return nil
	}
	q.waiting = true
	name, val := q.name, q.input.Value()
	return m.preview(func(s *services.Service) error { _, err := s.SetQuota(name, val, false); return err })
}

func (q *quotaEdit) key(m *model, msg tea.KeyMsg) tea.Cmd {
	if q.pending {
		return nil
	}
	switch msg.String() {
	case "esc":
		m.buckets.quota = nil
		return nil
	case "enter":
		if q.issue != nil && q.issue.sev == sevErr || q.planErr != nil || q.waiting {
			return nil
		}
		n, _ := services.ResolveQuota(m.svc.Cfg.Limits.Quota, q.input.Value(), false)
		if q.old > 0 && n < q.old && !q.confirmLower {
			q.confirmLower = true
			return nil
		}
		q.pending = true
		name, val := q.name, q.input.Value()
		return m.change("Quota of "+name, func(s *services.Service) (string, []string, overlay, error) {
			res, err := s.SetQuota(name, val, false)
			if err != nil {
				return "", nil, nil, err
			}
			return fmt.Sprintf("quota of %s: %s → %s", name, quotaText(res.Old), short(res.New)), res.Warnings, nil, nil
		})
	}
	before := q.input.Value()
	var cmd tea.Cmd
	q.input, cmd = q.input.Update(msg)
	if q.input.Value() == before {
		return cmd
	}
	return tea.Batch(cmd, q.changed(m))
}

func quotaText(n int64) string {
	if n == 0 {
		return "none"
	}
	return short(n)
}

func (q *quotaEdit) view(m *model, width int) string {
	l := m.svc.Cfg.Limits.Quota
	info := "used " + short(q.used)
	if l.Min > 0 {
		info += " · min " + short(int64(l.Min))
	}
	if l.Max > 0 {
		info += " · max " + short(int64(l.Max))
	}
	s := sBold.Render(q.name) + "  quota " + quotaText(q.old) + " → " + q.input.View() + "  " + sDim.Render(info) + "\n"
	if q.issue != nil {
		st, tag := sRed, "error  "
		if q.issue.sev == sevWarn {
			st, tag = sAmber, "warn   "
		}
		s += wrap(st.Render(tag)+q.issue.text, width, 7) + "\n"
	}
	if q.confirmLower {
		s += sAmber.Render("lowering the quota: press enter again to apply") + "\n"
	}
	s += q.planBox.render(m, width)
	if q.pending {
		s += sDim.Render("working…") + "\n"
	}
	return s
}

func (q *quotaEdit) hints(m *model) string {
	if m.svc.IsDryRun() {
		return "enter show plan · esc cancel"
	}
	return "enter apply · esc cancel"
}

// changeOwner opens the owner form once the bucket's policy is known, so it can warn about it.
func (m *model) changeOwner(b *models.Bucket) tea.Cmd {
	if !m.buckets.known() {
		m.flash("owners are not loaded yet", true)
		return nil
	}
	st := m.buckets.access[b.Name]
	if st == nil || st.loading {
		m.buckets.ownerAfterAccess = b.Name
		m.flash("reading the access of "+b.Name+"…", false)
		return m.loadAccess(b.Name)
	}
	if st.err != nil && !services.IsNotFound(st.err) {
		m.flash("could not read the access of "+b.Name+": "+st.err.Error(), true)
		return nil
	}
	return m.openForm(m.ownerForm(b, st.access))
}

func (t *bucketsTab) afterAccess(m *model, name string) tea.Cmd {
	if t.ownerAfterAccess != name || m.overlay != nil {
		return nil
	}
	t.ownerAfterAccess = ""
	m.flash("", false)
	if b := t.find(name); b != nil {
		return m.changeOwner(b)
	}
	return nil
}

func (m *model) ownerForm(b *models.Bucket, a *services.Access) *form {
	cur := b.Owner
	if cur == "" {
		cur = "none"
	}
	f := &form{
		title:  "Change owner of " + b.Name,
		action: "change owner",
		fields: []*field{
			textField("owner", "new owner", "", "current: "+cur),
			toggleField("keep", "keep access", true, "apply the same policy again after the change"),
		},
	}
	readACL := false
	if a != nil {
		for _, g := range a.ACLPublicGrants {
			readACL = readACL || g.Permission == "READ"
		}
	}
	hasAccess := a != nil && (a.Policy != "" || len(a.ACLPublicGrants) > 0)
	if hasAccess {
		var what []string
		if a.Policy != "" {
			kind := "a policy"
			if a.PolicyPublic {
				kind = "a policy (public read)"
			}
			what = append(what, kind)
		}
		if len(a.ACLPublicGrants) > 0 {
			what = append(what, "public ACL grants")
		}
		f.note = "! this bucket has " + strings.Join(what, " and ") + ". VersityGW deletes the policy and the ACL when the owner changes."
		if a.Public {
			f.note += " Without keep access, " + b.Name + " will be private."
		}
		hint := "apply the bucket policy and public read ACL again after the change"
		if !readACL {
			hint = "apply the same policy again after the change"
		}
		f.get("keep").hint = hint
	} else {
		f.get("keep").hidden = func(*form) bool { return true }
	}
	f.check = func(f *form) []issue {
		o := f.val("owner")
		var out []issue
		switch {
		case o == "":
			out = append(out, f.required("owner", "enter the new owner's access key"))
		case o == b.Owner:
			out = append(out, issue{"owner", sevErr, o + " already owns " + b.Name})
		case m.users.items != nil && !m.userExists(o):
			msg := "no user named " + o
			if ms := m.userMatches(o); len(ms) > 0 {
				msg += "; did you mean " + strings.Join(ms[:min(4, len(ms))], ", ")
			}
			out = append(out, issue{"owner", sevErr, msg})
		}
		if hasAccess && !f.on("keep") {
			out = append(out, issue{"keep", sevWarn, "the policy and public ACL grants will be gone"})
		}
		if hasAccess && f.on("keep") && a != nil {
			for _, g := range a.ACLPublicGrants {
				if g.Permission != "READ" {
					out = append(out, issue{"keep", sevWarn, "public " + strings.ToLower(g.Permission) + " ACL grants are not restored"})
					break
				}
			}
		}
		return out
	}
	f.plan = func(f *form) func(s *services.Service) error {
		o, keep := f.val("owner"), f.on("keep") || !hasAccess
		return func(s *services.Service) error { _, err := s.ChangeOwner(b.Name, o, keep); return err }
	}
	f.submit = func(f *form) tea.Cmd {
		o, keep := f.val("owner"), f.on("keep") || !hasAccess
		return m.change("Change owner", func(s *services.Service) (string, []string, overlay, error) {
			warns, err := s.ChangeOwner(b.Name, o, keep)
			return "owner of " + b.Name + " is now " + o, warns, nil, err
		})
	}
	return f
}

func (m *model) makePublic(b *models.Bucket, owner string) tea.Cmd {
	if !m.buckets.known() {
		m.flash("public state is not loaded yet", true)
		return nil
	}
	if b.Public {
		m.flash(b.Name+" is already public; P makes it private", true)
		return nil
	}
	if owner == "" {
		owner = b.Owner
	}
	if owner == "" {
		// Ownerless bucket: the policy needs an owner, ask for one (as the old Make Public form did).
		f := &form{title: "Make " + b.Name + " public", action: "continue",
			note:   b.Name + " has no owner. The public-read policy names an owner who can write.",
			fields: []*field{textField("owner", "owner", "", "access key of an existing user")}}
		f.check = func(f *form) []issue {
			if o := f.val("owner"); o == "" {
				return []issue{f.required("owner", "enter an existing user")}
			} else if m.users.items != nil && !m.userExists(o) {
				return []issue{{"owner", sevErr, "no user named " + o}}
			}
			return nil
		}
		f.submit = func(f *form) tea.Cmd { return m.makePublic(b, f.val("owner")) }
		return m.openForm(f)
	}
	name := b.Name
	t := newTypeConfirm("Make "+name+" public?",
		"Anyone who knows the URL can read every object in "+name+". Policy owner: "+owner+". P makes it private again.",
		name, "make public", nil)
	t.run = func() tea.Cmd {
		return m.change("Make public", func(s *services.Service) (string, []string, overlay, error) {
			return name + " is public", nil, nil, s.MakePublic(name, owner)
		})
	}
	m.overlay = t
	t.waiting = true
	return tea.Batch(textinput.Blink, m.preview(func(s *services.Service) error { return s.MakePublic(name, owner) }))
}

func (m *model) makePrivate(b *models.Bucket) tea.Cmd {
	if !m.buckets.known() {
		m.flash("public state is not loaded yet", true)
		return nil
	}
	if !b.Public {
		m.flash(b.Name+" is already private", true)
		return nil
	}
	name := b.Name
	y := &yesNo{title: "Make " + name + " private?", action: "make private",
		detail: "The bucket policy is deleted and an ACL that grants all users is reset to private. Only the owner can read afterwards."}
	y.run = func() tea.Cmd {
		return m.change("Make private", func(s *services.Service) (string, []string, overlay, error) {
			_, err := s.MakePrivate(name)
			return name + " is private", nil, nil, err
		})
	}
	m.overlay = y
	y.waiting = true
	return m.preview(func(s *services.Service) error { _, err := s.MakePrivate(name); return err })
}

// deleteCheckMsg is the dry run of a delete: it tells whether the bucket is empty before asking.
type deleteCheckMsg struct {
	name string
	plan []string
	err  error
}

func (m *model) deleteBucket(b *models.Bucket) tea.Cmd {
	name := b.Name
	m.flash("checking whether "+name+" is empty…", false)
	return func() tea.Msg {
		d := m.svc.DryRun()
		_, err := d.DeleteBucket(name)
		return deleteCheckMsg{name, d.Planned(), err}
	}
}

func (t *bucketsTab) handleDeleteCheck(m *model, msg deleteCheckMsg) tea.Cmd {
	m.flash("", false)
	if msg.err != nil {
		if errors.Is(msg.err, services.ErrBucketNotEmpty) {
			used := ""
			if b := t.find(msg.name); b != nil && b.Dataset {
				used = " (" + short(b.UsedBytes) + " used)"
			}
			m.flash(msg.name+" is not empty"+used+"; only empty buckets can be deleted", true)
		} else {
			m.flash("cannot delete "+msg.name+": "+errText(msg.err), true)
		}
		return nil
	}
	name := msg.name
	detail := "The bucket is removed from the gateway."
	if b := t.find(name); b != nil && b.Dataset {
		detail = "The ZFS dataset " + m.svc.Cfg.ZFSPoolBase + "/" + name + " is destroyed and the bucket is removed from the gateway. It is empty."
	}
	tc := newTypeConfirm("Delete bucket "+name+"?", detail, name, "delete bucket", func() tea.Cmd {
		return m.change("Delete bucket", func(s *services.Service) (string, []string, overlay, error) {
			_, err := s.DeleteBucket(name)
			return "bucket " + name + " deleted", nil, nil, err
		})
	})
	tc.plan = msg.plan
	t.detail = ""
	m.overlay = tc
	return textinput.Blink
}
