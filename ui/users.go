package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

type usersTab struct {
	loading bool
	err     error
	items   []models.User
	list    list
	detail  string
	owned   list // cursor in the detail's bucket list
}

func (t *usersTab) rows(m *model) []models.User {
	var rows []models.User
	for _, u := range t.items {
		if m.matches(u.Access, u.Role) {
			rows = append(rows, u)
		}
	}
	return rows
}

func (t *usersTab) selected(m *model) *models.User {
	if t.detail != "" {
		for i, u := range t.items {
			if u.Access == t.detail {
				return &t.items[i]
			}
		}
		return nil
	}
	rows := t.rows(m)
	if t.list.cursor < len(rows) {
		return &rows[t.list.cursor]
	}
	return nil
}

// ownedBy maps users to the buckets they own; nil while owners are unknown.
func (m *model) ownedBy() map[string][]string {
	if !m.buckets.known() {
		return nil
	}
	out := map[string][]string{}
	for _, b := range m.buckets.items {
		if b.Owner != "" {
			out[b.Owner] = append(out[b.Owner], b.Name)
		}
	}
	return out
}

func (t *usersTab) view(m *model, width, height int) string {
	switch {
	case t.err != nil:
		return sRed.Render("Users could not be loaded") + "\n" + wrap(t.err.Error(), width, 0) + "\n\n" +
			sDim.Render("vgw-manager reads "+m.svc.Cfg.UsersJSONPath+" (usersJSONPath). Press r to retry.")
	case t.loading && t.items == nil:
		return sDim.Render("loading users…")
	}
	if t.detail != "" {
		if u := t.selected(m); u != nil {
			return m.userDetail(u, width)
		}
		t.detail = ""
	}
	owned := m.ownedBy()
	rows := t.rows(m)
	parts := []string{plural(len(t.items), "user")}
	if len(rows) != len(t.items) {
		parts[0] = fmt.Sprintf("%d of %d users", len(rows), len(t.items))
	}
	if owned != nil {
		none := 0
		for _, u := range t.items {
			if u.Role != "admin" && len(owned[u.Access]) == 0 {
				none++
			}
		}
		if none > 0 {
			parts = append(parts, sAmber.Render(fmt.Sprintf("%d without bucket", none)))
		}
	}
	top := strings.Join(parts, sDim.Render(" · "))
	if len(rows) == 0 {
		if m.filter.Value() != "" {
			return top + "\n\n" + sDim.Render(fmt.Sprintf("No user matches %q. esc clears the filter.", m.filter.Value()))
		}
		return top + "\n\n" + sDim.Render("No users yet. Press n to create one.")
	}
	cols := []column{{title: "ACCESS KEY", max: 20}, {title: "ROLE", width: 8}}
	wide := width >= 110
	if wide {
		cols = append(cols, column{title: "UID", width: 5, right: true}, column{title: "GID", width: 5, right: true})
	}
	cols = append(cols, column{title: "BUCKETS", max: 28}, column{title: "SECRET"})
	var cells [][]cell
	for _, u := range rows {
		bk := cs("…", sDim)
		if owned != nil {
			names := owned[u.Access]
			switch {
			case len(names) > 0:
				bk = c(fmt.Sprintf("%d  %s", len(names), strings.Join(names, ", ")))
			case u.Role == "admin":
				bk = c("0")
			default:
				bk = cs("no bucket", sAmber)
			}
		}
		row := []cell{c(u.Access), c(u.Role)}
		if wide {
			row = append(row, c(itoa(u.UserID)), c(itoa(u.GroupID)))
		}
		cells = append(cells, append(row, bk, cs(u.Secret, sDim)))
	}
	return top + "\n" + renderTable(cols, cells, &t.list, width, height-1)
}

func (m *model) userDetail(u *models.User, width int) string {
	var s strings.Builder
	s.WriteString(sDim.Render("Users › ") + sBold.Render(u.Access) + "\n\n")
	s.WriteString(label("access key") + u.Access + "\n")
	s.WriteString(label("secret") + wrap(u.Secret, width, 13) + "\n")
	s.WriteString(label("role") + u.Role)
	if u.Role != "user" {
		s.WriteString(sDim.Render("  can create buckets through S3, without a dataset or quota"))
	}
	s.WriteString("\n" + label("uid / gid") + fmt.Sprintf("%d / %d", u.UserID, u.GroupID) + "\n")
	s.WriteString(label("project id") + itoa(u.ProjectID) + "\n\n")
	s.WriteString(sHead.Render("BUCKETS") + "\n")
	owned := m.ownedBy()
	switch {
	case owned == nil:
		s.WriteString(sDim.Render("owners not loaded") + "\n")
	case len(owned[u.Access]) == 0:
		s.WriteString(sDim.Render("none. n in Buckets creates one with this owner.") + "\n")
	default:
		names := owned[u.Access]
		m.users.owned.cursor = min(m.users.owned.cursor, len(names)-1)
		cols := []column{{title: "NAME", max: 24}, {title: "QUOTA", width: 6, right: true}, {title: "USE", width: 5, right: true}}
		var cells [][]cell
		for _, n := range names {
			b := m.buckets.find(n)
			q, use := c("-"), c("")
			if b != nil && b.Dataset {
				q = c(quotaText(b.QuotaBytes))
				if p := services.UsagePercent(*b); p >= 0 {
					use = cs(fmt.Sprintf("%d%%", p), m.usageStyle(p))
				} else {
					q = cs("none", sRed)
				}
			}
			cells = append(cells, []cell{c(n), q, use})
		}
		s.WriteString(renderTable(cols, cells, &m.users.owned, min(width, 44), len(names)+1) + "\n")
	}
	return s.String()
}

func (t *usersTab) hints(m *model) string {
	if t.detail != "" {
		return "enter open bucket · c copy · e edit · d delete · esc back"
	}
	return "enter details · n new · e edit · c copy · d delete"
}

func (t *usersTab) key(m *model, msg tea.KeyMsg) tea.Cmd {
	k := msg.String()
	if t.detail != "" {
		names := m.ownedBy()[t.detail]
		if t.owned.nav(k, len(names)) {
			return nil
		}
		switch k {
		case "esc":
			t.detail = ""
			return nil
		case "enter":
			if t.owned.cursor < len(names) {
				return m.openBucket(names[t.owned.cursor])
			}
			return nil
		}
	} else if t.list.nav(k, len(t.rows(m))) {
		return nil
	}
	u := t.selected(m)
	switch k {
	case "enter":
		if u != nil {
			t.detail, t.owned = u.Access, list{}
		}
	case "n":
		return m.openForm(m.newUserForm())
	}
	if u == nil {
		return nil
	}
	switch k {
	case "c":
		copyToClipboard(credentials(*u))
		m.flash("copied access key and secret of "+u.Access, false)
	case "e":
		return m.openForm(m.editUserForm(*u))
	case "d":
		return m.deleteUser(*u)
	}
	return nil
}

// openBucket shows a bucket's details on the Buckets tab.
func (m *model) openBucket(name string) tea.Cmd {
	if m.buckets.find(name) == nil {
		m.flash("bucket "+name+" is not in the list", true)
		return nil
	}
	m.switchTab(tabBuckets)
	m.buckets.detail = name
	m.buckets.selectName(m, name)
	return m.loadAccess(name)
}

func (m *model) openUser(access string) {
	m.switchTab(tabUsers)
	m.users.detail, m.users.owned = access, list{}
}

func (m *model) secretView(title string, u models.User) overlay {
	body := label("access key") + u.Access + "\n" + label("secret") + u.Secret + "\n" + label("role") + u.Role + "\n"
	return &textView{title: title, body: body, copy: credentials(u), copyWhat: "access + secret"}
}

func (m *model) newUserForm() *form {
	f := &form{
		title:  "New user",
		action: "create user",
		fields: []*field{
			textField("access", "access key", "", "user name"),
			textField("secret", "secret", "", "generated if empty"),
			choiceField("role", "role", "user", "userplus", "admin"),
			textField("uid", "uid", "0", ""),
			textField("gid", "gid", "0", ""),
			textField("project", "project id", "0", ""),
		},
	}
	f.get("secret").input.Width = 40
	f.check = func(f *form) []issue {
		var out []issue
		a := f.val("access")
		switch {
		case a == "":
			out = append(out, f.required("access", "access key is required"))
		case m.userExists(a):
			out = append(out, issue{"access", sevErr, "user " + a + " already exists"})
		}
		if r := f.choice("role"); r != "user" {
			out = append(out, issue{"role", sevWarn, r + " can create buckets through S3, without a dataset or quota"})
		}
		for _, k := range []string{"uid", "gid", "project"} {
			if _, err := atoi(f.val(k)); err != nil {
				out = append(out, issue{k, sevErr, "must be a whole number"})
			}
		}
		return out
	}
	request := func(f *form) models.UserCreateRequest {
		uid, _ := atoi(f.val("uid"))
		gid, _ := atoi(f.val("gid"))
		pid, _ := atoi(f.val("project"))
		return models.UserCreateRequest{Access: f.val("access"), Secret: f.val("secret"), Role: f.choice("role"), UserID: uid, GroupID: gid, ProjectID: pid}
	}
	f.plan = func(f *form) func(s *services.Service) error {
		req := request(f)
		if req.Secret == "" {
			req.Secret = "generated"
		}
		return func(s *services.Service) error { return s.CreateUser(req) }
	}
	f.submit = func(f *form) tea.Cmd {
		req := request(f)
		if req.Secret == "" {
			req.Secret = services.GenerateSecretKey()
		}
		return m.change("New user", func(s *services.Service) (string, []string, overlay, error) {
			if err := s.CreateUser(req); err != nil {
				return "", nil, nil, err
			}
			u := models.User{Access: req.Access, Secret: req.Secret, Role: req.Role}
			return "user " + req.Access + " created", nil, m.secretView("Created user "+req.Access, u), nil
		})
	}
	return f
}

func (m *model) editUserForm(u models.User) *form {
	role := choiceField("role", "role", "user", "userplus", "admin")
	for i, o := range role.options {
		if o == u.Role {
			role.choice = i
		}
	}
	f := &form{
		title:  "Edit user " + u.Access,
		action: "save",
		fields: []*field{
			toggleField("generate", "new secret", false, "generate a random secret"),
			textField("secret", "secret", u.Secret, ""),
			role,
		},
	}
	f.get("secret").input.Width = 50
	f.get("secret").hidden = func(f *form) bool { return f.on("generate") }
	changes := func(f *form) models.UserUpdateRequest {
		req := models.UserUpdateRequest{Access: u.Access}
		if f.on("generate") {
			req.Secret = "generated"
		} else if s := f.val("secret"); s != u.Secret {
			req.Secret = s
		}
		if r := f.choice("role"); r != u.Role {
			req.Role = r
		}
		return req
	}
	f.check = func(f *form) []issue {
		req := changes(f)
		switch {
		case !f.on("generate") && f.val("secret") == "":
			return []issue{{"secret", sevErr, "the secret cannot be empty"}}
		case req.Secret == "" && req.Role == "":
			return []issue{f.required("", "nothing changed")}
		}
		if req.Secret != "" {
			return []issue{{"", sevWarn, "clients using the old secret stop working"}}
		}
		return nil
	}
	f.plan = func(f *form) func(s *services.Service) error {
		req := changes(f)
		return func(s *services.Service) error { return s.UpdateUser(req) }
	}
	f.submit = func(f *form) tea.Cmd {
		req := changes(f)
		if f.on("generate") {
			req.Secret = services.GenerateSecretKey()
		}
		return m.change("Edit user", func(s *services.Service) (string, []string, overlay, error) {
			if err := s.UpdateUser(req); err != nil {
				return "", nil, nil, err
			}
			var show overlay
			if req.Secret != "" {
				nu := u
				nu.Secret = req.Secret
				if req.Role != "" {
					nu.Role = req.Role
				}
				show = m.secretView("Updated user "+u.Access, nu)
			}
			return "user " + u.Access + " updated", nil, show, nil
		})
	}
	return f
}

func (m *model) deleteUser(u models.User) tea.Cmd {
	access := u.Access
	detail := access + " owns no bucket."
	if names := m.ownedBy()[access]; len(names) > 0 {
		detail = fmt.Sprintf("%s owns %s: %s. Those buckets stay, but their owner will not exist.", access, plural(len(names), "bucket"), strings.Join(names, ", "))
	} else if m.ownedBy() == nil {
		detail = "Owners are not loaded; buckets this user owns stay, without an existing owner."
	}
	tc := newTypeConfirm("Delete user "+access+"?", detail+" The secret stops working at once.", access, "delete user", func() tea.Cmd {
		return m.change("Delete user", func(s *services.Service) (string, []string, overlay, error) {
			warns, err := s.DeleteUser(access)
			return "user " + access + " deleted", warns, nil, err
		})
	})
	tc.waiting = true
	m.users.detail = ""
	m.overlay = tc
	return m.preview(func(s *services.Service) error { _, err := s.DeleteUser(access); return err })
}
