package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// action is one entry of the : list. Every change the TUI can make is here by name.
type action struct {
	name, key string
	run       func(m *model) tea.Cmd
}

func (m *model) actions() []action {
	out := []action{
		{"New bucket", "n in Buckets", func(m *model) tea.Cmd { m.switchTab(tabBuckets); return m.openForm(m.newBucketForm(false)) }},
		{"Provision user and bucket", "n in Buckets, owner new user", func(m *model) tea.Cmd { m.switchTab(tabBuckets); return m.openForm(m.newBucketForm(true)) }},
		{"New user", "n in Users", func(m *model) tea.Cmd { m.switchTab(tabUsers); return m.openForm(m.newUserForm()) }},
	}
	if b := m.buckets.selected(m); b != nil {
		name := b.Name
		with := func(f func(m *model) tea.Cmd) func(m *model) tea.Cmd {
			return func(m *model) tea.Cmd {
				if m.buckets.find(name) == nil {
					return nil
				}
				return f(m)
			}
		}
		out = append(out,
			action{"Change quota of " + name, "e", with(func(m *model) tea.Cmd { m.switchTab(tabBuckets); return m.editQuota(m.buckets.find(name)) })},
			action{"Change owner of " + name, "o", with(func(m *model) tea.Cmd { m.switchTab(tabBuckets); return m.changeOwner(m.buckets.find(name)) })},
			action{"Make " + name + " public", "p", with(func(m *model) tea.Cmd { return m.makePublic(m.buckets.find(name), "") })},
			action{"Make " + name + " private", "P", with(func(m *model) tea.Cmd { return m.makePrivate(m.buckets.find(name)) })},
			action{"Delete bucket " + name, "d", with(func(m *model) tea.Cmd { return m.deleteBucket(m.buckets.find(name)) })},
			action{"Show bucket " + name, "enter", with(func(m *model) tea.Cmd { return m.openBucket(name) })},
		)
	}
	if u := m.users.selected(m); u != nil {
		user := *u
		out = append(out,
			action{"Edit user " + user.Access, "e in Users", func(m *model) tea.Cmd { return m.openForm(m.editUserForm(user)) }},
			action{"Copy access key and secret of " + user.Access, "c in Users", func(m *model) tea.Cmd {
				copyToClipboard(credentials(user))
				m.flash("copied access key and secret of "+user.Access, false)
				return nil
			}},
			action{"Delete user " + user.Access, "d in Users", func(m *model) tea.Cmd { return m.deleteUser(user) }},
		)
	}
	out = append(out,
		action{"Run audit", "3, r", func(m *model) tea.Cmd { m.switchTab(tabAudit); return m.runAudit() }},
		action{"Edit limits", "4", func(m *model) tea.Cmd { m.switchTab(tabSettings); return nil }},
		action{"Refresh", "r", func(m *model) tea.Cmd { return m.reloadAll() }},
		action{"Help", "?", func(m *model) tea.Cmd { m.overlay = &textView{title: "Keys", body: helpText}; return nil }},
		action{"Quit", "q", func(m *model) tea.Cmd { return tea.Quit }},
	)
	return out
}

// fuzzy reports whether the letters of q appear in s in order.
func fuzzy(s, q string) bool {
	s, q = strings.ToLower(s), strings.ToLower(q)
	for _, r := range q {
		i := strings.IndexRune(s, r)
		if i < 0 {
			return false
		}
		s = s[i+1:]
	}
	return true
}

type palette struct {
	input textinput.Model
	all   []action
	list  list
}

func newPalette(m *model) *palette {
	in := textinput.New()
	in.Prompt = ": "
	in.Placeholder = "type to find an action"
	in.Focus()
	return &palette{input: in, all: m.actions()}
}

func (p *palette) shown() []action {
	var out []action
	for _, a := range p.all {
		if fuzzy(a.name, p.input.Value()) {
			out = append(out, a)
		}
	}
	return out
}

func (p *palette) update(m *model, msg tea.KeyMsg) (bool, tea.Cmd) {
	shown := p.shown()
	switch msg.String() {
	case "esc":
		return true, nil
	case "up", "ctrl+p":
		p.list.move(-1, len(shown))
		return false, nil
	case "down", "ctrl+n", "tab":
		p.list.move(1, len(shown))
		return false, nil
	case "enter":
		if p.list.cursor < len(shown) {
			m.overlay = nil
			return false, shown[p.list.cursor].run(m)
		}
		return false, nil
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	p.list = list{}
	return false, cmd
}

func (p *palette) view(m *model, width, height int) string {
	shown := p.shown()
	cols := []column{{title: "ACTION"}, {title: "KEY", width: min(30, width/3)}}
	var cells [][]cell
	for _, a := range shown {
		cells = append(cells, []cell{c(a.name), cs(a.key, sDim)})
	}
	s := p.input.View() + "\n\n"
	if len(shown) == 0 {
		return s + sDim.Render("No action matches.")
	}
	return s + renderTable(cols, cells, &p.list, min(width, 80), height-2)
}

func (p *palette) hints(m *model) string {
	return "type to filter · ↑↓ choose · enter run · esc close"
}
