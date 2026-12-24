package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/monobilisim/vgw-manager/services"
)

type auditTab struct {
	loading  bool
	err      error
	findings []services.Finding
	at       time.Time
	list     list
	hide     [3]bool // by severity
}

type auditMsg struct {
	findings []services.Finding
	err      error
}

func (m *model) runAudit() tea.Cmd {
	m.audit.loading = true
	return func() tea.Msg {
		f, err := m.svc.Audit()
		return auditMsg{f, err}
	}
}

func (t *auditTab) handle(msg auditMsg) {
	t.loading, t.err = false, msg.err
	if msg.err == nil {
		t.findings, t.at = msg.findings, time.Now()
		if t.findings == nil {
			t.findings = []services.Finding{}
		}
	}
}

func (t *auditTab) rows(m *model) []services.Finding {
	var out []services.Finding
	for _, f := range t.findings {
		if !t.hide[f.Severity] && m.matches(f.Target, f.Message, f.Severity.String()) {
			out = append(out, f)
		}
	}
	return out
}

func sevStyle(s services.Severity) cell {
	switch s {
	case services.Crit:
		return cs("crit", sRed)
	case services.Warn:
		return cs("warn", sAmber)
	}
	return cs("info", sDim)
}

func (t *auditTab) view(m *model, width, height int) string {
	switch {
	case t.err != nil:
		return sRed.Render("Audit failed") + "\n" + wrap(errText(t.err), width, 0) + "\n\n" + sDim.Render("Press r to run it again.")
	case t.findings == nil:
		return sDim.Render("running audit…")
	}
	var n [3]int
	for _, f := range t.findings {
		n[f.Severity]++
	}
	var parts []string
	if n[services.Crit]+n[services.Warn] == 0 {
		parts = append(parts, sGreen.Render("clean")+" · no crit or warn findings")
	} else {
		parts = append(parts, sRed.Render(fmt.Sprintf("%d crit", n[services.Crit])), sAmber.Render(fmt.Sprintf("%d warn", n[services.Warn])))
	}
	parts = append(parts, fmt.Sprintf("%d info", n[services.Info]))
	parts = append(parts, sDim.Render(fmt.Sprintf("checked %s, %s · %s", plural(len(m.buckets.all()), "bucket"), plural(len(m.users.items), "user"), t.at.Format("15:04"))))
	var hidden []string
	for s, h := range t.hide {
		if h {
			hidden = append(hidden, services.Severity(s).String())
		}
	}
	if len(hidden) > 0 {
		parts = append(parts, sDim.Render("hiding "+strings.Join(hidden, ", ")))
	}
	if t.loading {
		parts = append(parts, sDim.Render("running…"))
	}
	top := strings.Join(parts, sDim.Render(" · "))
	rows := t.rows(m)
	if len(rows) == 0 {
		if len(t.findings) == 0 {
			return top + "\n\n" + sDim.Render("Nothing to report.")
		}
		return top + "\n\n" + sDim.Render("No finding matches. esc clears the filter; c, w, i show hidden severities.")
	}
	cols := []column{{title: "SEV", width: 4}, {title: "TARGET", max: 16}, {title: "FINDING"}}
	var cells [][]cell
	for _, f := range rows {
		cells = append(cells, []cell{sevStyle(f.Severity), c(f.Target), c(f.Message)})
	}
	return top + "\n" + renderTable(cols, cells, &t.list, width, height-1)
}

func (t *auditTab) hints(m *model) string {
	return "enter go to item · f fix · c/w/i show/hide severity · r run again"
}

func (t *auditTab) key(m *model, msg tea.KeyMsg) tea.Cmd {
	k := msg.String()
	rows := t.rows(m)
	if t.list.nav(k, len(rows)) {
		return nil
	}
	switch k {
	case "c":
		t.hide[services.Crit] = !t.hide[services.Crit]
		return nil
	case "w":
		t.hide[services.Warn] = !t.hide[services.Warn]
		return nil
	case "i":
		t.hide[services.Info] = !t.hide[services.Info]
		return nil
	}
	if t.list.cursor >= len(rows) {
		return nil
	}
	f := rows[t.list.cursor]
	switch k {
	case "enter":
		switch f.Kind {
		case "bucket":
			return m.openBucket(f.Target)
		case "user":
			m.openUser(f.Target)
		default:
			m.flash("the pool has no details screen", false)
		}
	case "f":
		b := m.buckets.find(f.Target)
		if f.Kind != "bucket" || b == nil {
			m.flash("no fix from here for this finding", true)
			return nil
		}
		switch {
		case strings.Contains(f.Message, "quota") && b.Dataset:
			cmd := m.openBucket(f.Target)
			return tea.Batch(cmd, m.editQuota(b))
		case strings.Contains(f.Message, "owner"):
			cmd := m.openBucket(f.Target)
			return tea.Batch(cmd, m.changeOwner(b))
		}
		m.flash("no fix from here for this finding", true)
	}
	return nil
}
