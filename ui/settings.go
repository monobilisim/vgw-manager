package ui

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/size"
)

type setting struct {
	group, label string
	options      []string // booleans and enums: enter cycles them
	get          func(l *config.Limits) string
	set          func(l *config.Limits, s string) error
}

type settingsTab struct {
	cfg     *config.Config
	saved   config.Limits // as in the file, for the change summary and discard
	items   []setting
	list    list
	editing bool
	editErr string
	input   textinput.Model
}

func cloneLimits(l config.Limits) config.Limits {
	l.Naming.Customers = slices.Clone(l.Naming.Customers)
	return l
}

func sizeSetting(group, lbl string, v func(l *config.Limits) *size.Value) setting {
	return setting{group: group, label: lbl,
		get: func(l *config.Limits) string {
			if *v(l) == 0 {
				return ""
			}
			return short(int64(*v(l)))
		},
		set: func(l *config.Limits, s string) error {
			if s == "" {
				*v(l) = 0
				return nil
			}
			n, err := size.Parse(s)
			if err != nil {
				return err
			}
			*v(l) = size.Value(n)
			return nil
		}}
}

func percentSetting(lbl string, v func(l *config.Limits) *int) setting {
	return setting{group: "warnings", label: lbl,
		get: func(l *config.Limits) string { return strconv.Itoa(*v(l)) },
		set: func(l *config.Limits, s string) error {
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 || n > 100 {
				return fmt.Errorf("%s must be a percentage, 0-100", lbl)
			}
			*v(l) = n
			return nil
		}}
}

func (t *settingsTab) init(cfg *config.Config) {
	t.cfg = cfg
	t.saved = cloneLimits(cfg.Limits)
	t.input = textinput.New()
	t.input.Prompt = ""
	t.input.Width = 40
	t.items = []setting{
		{group: "quota", label: "required", options: []string{"true", "false"},
			get: func(l *config.Limits) string { return strconv.FormatBool(l.Quota.Required) },
			set: func(l *config.Limits, s string) error { l.Quota.Required = s == "true"; return nil }},
		sizeSetting("quota", "min", func(l *config.Limits) *size.Value { return &l.Quota.Min }),
		sizeSetting("quota", "max", func(l *config.Limits) *size.Value { return &l.Quota.Max }),
		sizeSetting("quota", "default", func(l *config.Limits) *size.Value { return &l.Quota.Default }),
		{group: "naming", label: "customers",
			get: func(l *config.Limits) string { return strings.Join(l.Naming.Customers, ", ") },
			set: func(l *config.Limits, s string) error {
				l.Naming.Customers = nil
				for _, p := range strings.Split(s, ",") {
					if p = strings.TrimSpace(p); p != "" {
						l.Naming.Customers = append(l.Naming.Customers, p)
					}
				}
				return nil
			}},
		{group: "naming", label: "pattern",
			get: func(l *config.Limits) string { return l.Naming.Pattern },
			set: func(l *config.Limits, s string) error {
				if _, err := regexp.Compile(s); err != nil {
					return fmt.Errorf("invalid pattern: %v", err)
				}
				l.Naming.Pattern = s
				return nil
			}},
		{group: "naming", label: "enforce", options: []string{"error", "warn"},
			get: func(l *config.Limits) string { return l.Naming.Enforce },
			set: func(l *config.Limits, s string) error { l.Naming.Enforce = s; return nil }},
		percentSetting("usageWarnPercent", func(l *config.Limits) *int { return &l.Warnings.UsageWarnPercent }),
		percentSetting("usageCritPercent", func(l *config.Limits) *int { return &l.Warnings.UsageCritPercent }),
		percentSetting("poolFreePercent", func(l *config.Limits) *int { return &l.Warnings.PoolFreePercent }),
	}
}

// changes lists "label old → new" for every limit that differs from the file.
func (t *settingsTab) changes() []string {
	var out []string
	for _, s := range t.items {
		old, cur := s.get(&t.saved), s.get(&t.cfg.Limits)
		if old != cur {
			if old == "" {
				old = "not set"
			}
			if cur == "" {
				cur = "not set"
			}
			out = append(out, s.label+" "+old+" → "+cur)
		}
	}
	return out
}

// apply sets one limit if the limits stay consistent.
func (t *settingsTab) apply(s setting, v string) error {
	l := cloneLimits(t.cfg.Limits)
	if err := s.set(&l, v); err != nil {
		return err
	}
	if err := l.Validate(); err != nil {
		return err
	}
	t.cfg.Limits = l
	return nil
}

func (t *settingsTab) view(m *model, width, height int) string {
	var b strings.Builder
	b.WriteString(sDim.Render("Limits from ") + t.cfg.Path())
	if n := len(t.changes()); n > 0 {
		b.WriteString("\n" + sAmber.Render(fmt.Sprintf("unsaved: %s", plural(n, "change"))) + sDim.Render(" · s saves · esc discards"))
	}
	b.WriteString("\n")
	group := ""
	for i, s := range t.items {
		if s.group != group {
			group = s.group
			b.WriteString("\n" + sHead.Render(strings.ToUpper(group)) + "\n")
		}
		sel := i == t.list.cursor
		val := s.get(&t.cfg.Limits)
		changed := val != s.get(&t.saved)
		if val == "" {
			val = "not set"
		}
		switch {
		case sel && t.editing:
			b.WriteString(sAccent.Bold(true).Render(fit(s.label, 20, false)) + "  " + t.input.View() + "\n")
			if t.editErr != "" {
				b.WriteString(strings.Repeat(" ", 22) + wrap(sRed.Render("error  ")+t.editErr, width-22, 7) + "\n")
			}
		case sel:
			vw := max(20, min(width-22, 60))
			v := c(val)
			if changed {
				v = cparts(c(val), cs("  changed", sAmber))
			}
			b.WriteString(renderRow([]column{{width: 20}, {width: vw}}, []int{20, vw}, []cell{c(s.label), v}, true) + "\n")
		default:
			line := fit(s.label, 20, false) + "  " + val
			if changed {
				line += sAmber.Render("  changed")
			}
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("\n" + sHead.Render("API") + sDim.Render("  read only; edit the config file") + "\n")
	c := t.cfg
	nets := "any (loopback only)"
	if len(c.APIAllowedNetworks) > 0 {
		nets = strings.Join(c.APIAllowedNetworks, ", ")
	}
	token := "not set"
	if tok, err := c.Token(); err == nil && tok != "" {
		token = "set"
	}
	b.WriteString(fit("listen", 20, false) + "  " + c.APIListen + "\n")
	b.WriteString(fit("allowedNetworks", 20, false) + "  " + nets + "\n")
	b.WriteString(fit("token", 20, false) + "  " + token + "\n")
	return b.String()
}

func (t *settingsTab) hints(m *model) string {
	if t.editing {
		return "enter apply · esc cancel"
	}
	h := "↑↓ move · enter edit"
	if len(t.changes()) > 0 {
		h += " · s save · esc discard"
	}
	return h
}

func (t *settingsTab) key(m *model, msg tea.KeyMsg) tea.Cmd {
	cur := t.items[t.list.cursor]
	if t.editing {
		switch msg.String() {
		case "esc":
			t.editing, t.editErr = false, ""
		case "enter":
			if err := t.apply(cur, strings.TrimSpace(t.input.Value())); err != nil {
				t.editErr = strings.TrimPrefix(err.Error(), "limits.")
				return nil
			}
			t.editing, t.editErr = false, ""
		default:
			var cmd tea.Cmd
			t.input, cmd = t.input.Update(msg)
			return cmd
		}
		return nil
	}
	if t.list.nav(msg.String(), len(t.items)) {
		return nil
	}
	switch msg.String() {
	case "enter", " ":
		if cur.options != nil {
			v := cur.get(&t.cfg.Limits)
			next := cur.options[0]
			for i, o := range cur.options {
				if o == v {
					next = cur.options[(i+1)%len(cur.options)]
				}
			}
			if err := t.apply(cur, next); err != nil {
				m.flash(err.Error(), true)
			}
			return nil
		}
		t.editing = true
		t.input.SetValue(cur.get(&t.cfg.Limits))
		t.input.CursorEnd()
		return t.input.Focus()
	case "esc":
		if len(t.changes()) > 0 {
			t.cfg.Limits = cloneLimits(t.saved)
			m.flash("unsaved changes discarded", false)
		}
	case "s":
		ch := t.changes()
		if len(ch) == 0 {
			m.flash("nothing to save", false)
			return nil
		}
		m.overlay = &yesNo{
			title:  fmt.Sprintf("Save %s to %s?", plural(len(ch), "change"), t.cfg.Path()),
			detail: strings.Join(ch, "\n") + "\n\n" + sDim.Render("The file is rewritten; comments in it are lost. Values from environment variables are not written."),
			action: "save",
			run: func() tea.Cmd {
				if m.svc.IsDryRun() {
					return func() tea.Msg { return actionMsg{status: "dry run: settings not saved"} }
				}
				return func() tea.Msg {
					if err := t.cfg.Save(); err != nil {
						return actionMsg{err: fmt.Errorf("save failed: %w", err)}
					}
					return actionMsg{status: "saved to " + t.cfg.Path(), after: t.markSaved}
				}
			},
		}
	}
	return nil
}

func (t *settingsTab) markSaved() { t.saved = cloneLimits(t.cfg.Limits) }
