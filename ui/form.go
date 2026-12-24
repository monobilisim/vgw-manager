package ui

import (
	"errors"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/monobilisim/vgw-manager/services"
)

// overlay takes the main area and all keys until it closes.
type overlay interface {
	update(m *model, msg tea.KeyMsg) (closed bool, cmd tea.Cmd)
	view(m *model, width, height int) string
	hints(m *model) string
}

// errText is an error without the "invalid input: " prefix the API layer needs.
func errText(err error) string {
	return strings.TrimPrefix(err.Error(), services.ErrInvalidInput.Error()+": ")
}

// wrap breaks s to width and indents every line after the first.
func wrap(s string, width, indent int) string {
	lines := wordWrap(s, max(10, width-indent))
	for i := 1; i < len(lines); i++ {
		lines[i] = strings.Repeat(" ", indent) + lines[i]
	}
	return strings.Join(lines, "\n")
}

// wordWrap breaks s at spaces into lines of at most width cells; longer words are cut.
func wordWrap(s string, width int) []string {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		cur := ""
		for _, word := range strings.Fields(para) {
			switch {
			case cur == "":
				cur = word
			case ansi.StringWidth(cur)+1+ansi.StringWidth(word) <= width:
				cur += " " + word
			default:
				lines = append(lines, cur)
				cur = word
			}
			for ansi.StringWidth(cur) > width {
				lines = append(lines, ansi.Truncate(cur, width, ""))
				cur = ansi.TruncateLeft(cur, width, "")
			}
		}
		lines = append(lines, cur)
	}
	return lines
}

// planBox shows what a change will run, filled by a dry run of the service.
type planBox struct {
	plan    []string
	planErr error
	waiting bool
}

func (p *planBox) setPlan(msg planMsg) {
	p.plan, p.planErr, p.waiting = msg.plan, msg.err, false
}

func (p *planBox) clearPlan() { *p = planBox{} }

// renderPlan prints the planned steps as "<system>  <action>".
func renderPlan(plan []string, title string, width int) string {
	var b strings.Builder
	b.WriteString(sDim.Render(title) + "\n")
	for _, step := range plan {
		sys, rest := "zfs", strings.TrimPrefix(step, "zfs ")
		if r, ok := strings.CutPrefix(step, "gateway: "); ok {
			sys, rest = "gateway", r
		}
		b.WriteString("  " + sDim.Render(fit(sys, 9, false)) + wrap(rest, width, 11) + "\n")
	}
	return b.String()
}

func (p *planBox) render(m *model, width int) string {
	title := "will run"
	switch {
	case p.planErr != nil:
		return wrap(sRed.Render("error  ")+errText(p.planErr), width, 7) + "\n"
	case p.plan == nil && p.waiting:
		return sDim.Render(title+"  checking…") + "\n"
	case p.plan == nil:
		return ""
	}
	return renderPlan(p.plan, title, width)
}

type fieldKind int

const (
	fText fieldKind = iota
	fToggle
	fChoice
)

type field struct {
	key, label string
	kind       fieldKind
	input      textinput.Model
	on         bool
	options    []string
	choice     int
	hint       string
	// hidden fields are skipped (e.g. the role when no user is created).
	hidden func(f *form) bool
}

// newInput returns a text input with a steady cursor.
func newInput() textinput.Model {
	in := textinput.New()
	in.Cursor.SetMode(cursor.CursorStatic)
	return in
}

func textField(key, lbl, value, hint string) *field {
	in := newInput()
	in.Prompt = ""
	in.SetValue(value)
	in.Width = 30
	in.CharLimit = 128
	return &field{key: key, label: lbl, kind: fText, input: in, hint: hint}
}

func toggleField(key, lbl string, on bool, hint string) *field {
	return &field{key: key, label: lbl, kind: fToggle, on: on, hint: hint}
}

func choiceField(key, lbl string, options ...string) *field {
	return &field{key: key, label: lbl, kind: fChoice, options: options}
}

type severity int

const (
	sevOK severity = iota
	sevWarn
	sevErr
)

// issue is one line of live validation, shown under its field (or under the form when field is "").
// An error without text blocks submit silently (a required field before the first enter).
type issue struct {
	field string
	sev   severity
	text  string
}

type form struct {
	title, note string
	action      string // names the submit key: "enter <action>"
	fields      []*field
	focus       int
	// check runs on every change; errors block submit.
	check func(f *form) []issue
	// plan, when set, is dry-run after every valid change to show what will run.
	plan   func(f *form) func(s *services.Service) error
	submit func(f *form) tea.Cmd

	issues    []issue
	submitErr string
	// tried is set by the first enter; required-field errors only show after it.
	tried   bool
	pending bool
	planBox
}

func (f *form) get(key string) *field {
	for _, x := range f.fields {
		if x.key == key {
			return x
		}
	}
	panic("ui: no form field " + key)
}

// required is the error for an empty required field.
func (f *form) required(key, text string) issue {
	if !f.tried {
		text = ""
	}
	return issue{key, sevErr, text}
}

func (f *form) val(key string) string    { return strings.TrimSpace(f.get(key).input.Value()) }
func (f *form) on(key string) bool       { return f.get(key).on }
func (f *form) choice(key string) string { x := f.get(key); return x.options[x.choice] }

func (f *form) visible(i int) bool {
	h := f.fields[i].hidden
	return h == nil || !h(f)
}

func (f *form) hasErrors() bool {
	for _, is := range f.issues {
		if is.sev == sevErr {
			return true
		}
	}
	return false
}

func (f *form) init(m *model) tea.Cmd {
	f.focus = -1
	f.step(1)
	return f.changed(m)
}

func (f *form) step(d int) {
	n := len(f.fields)
	for i := 1; i <= n; i++ {
		j := ((f.focus+d*i)%n + n) % n
		if f.visible(j) {
			f.focus = j
			break
		}
	}
	for i, x := range f.fields {
		if x.kind == fText {
			if i == f.focus {
				x.input.Focus()
			} else {
				x.input.Blur()
			}
		}
	}
}

// changed checks the form again and asks for a new plan.
func (f *form) changed(m *model) tea.Cmd {
	f.issues = nil
	f.submitErr = ""
	if f.check != nil {
		f.issues = f.check(f)
	}
	if f.plan == nil {
		return nil
	}
	if f.hasErrors() {
		f.clearPlan()
		return nil
	}
	f.waiting = true
	return m.preview(f.plan(f))
}

func (f *form) update(m *model, msg tea.KeyMsg) (bool, tea.Cmd) {
	if f.pending {
		return false, nil
	}
	cur := f.fields[f.focus]
	switch msg.String() {
	case "esc":
		return true, nil
	case "tab", "down":
		f.step(1)
		return false, nil
	case "shift+tab", "up":
		f.step(-1)
		return false, nil
	case "enter":
		f.tried = true
		if f.check != nil {
			f.issues = f.check(f)
		}
		for _, is := range f.issues {
			if is.sev == sevErr {
				for i, x := range f.fields {
					if x.key == is.field && f.visible(i) {
						f.focus = i - 1
						f.step(1)
					}
				}
				return false, nil
			}
		}
		if f.planErr != nil || f.waiting {
			return false, nil
		}
		f.pending = true
		return false, f.submit(f)
	}
	var cmd tea.Cmd
	switch cur.kind {
	case fText:
		before := cur.input.Value()
		cur.input, cmd = cur.input.Update(msg)
		if cur.input.Value() == before {
			return false, cmd
		}
	case fToggle:
		k := msg.String()
		if k != " " && k != "x" && k != "left" && k != "right" {
			return false, nil
		}
		cur.on = !cur.on
	case fChoice:
		switch msg.String() {
		case " ", "right", "l":
			cur.choice = (cur.choice + 1) % len(cur.options)
		case "left", "h":
			cur.choice = (cur.choice + len(cur.options) - 1) % len(cur.options)
		default:
			return false, nil
		}
	}
	return false, tea.Batch(cmd, f.changed(m))
}

const labelW = 12

func (f *form) issueLine(is issue, width int) string {
	pad := strings.Repeat(" ", labelW)
	switch is.sev {
	case sevErr:
		return pad + wrap(sRed.Render("error  ")+is.text, width-labelW, 7)
	case sevWarn:
		return pad + wrap(sAmber.Render("warn   ")+is.text, width-labelW, 7)
	}
	return pad + wrap(sGreen.Render("✓ ")+sDim.Render(is.text), width-labelW, 2)
}

func (f *form) view(m *model, width, height int) string {
	var b strings.Builder
	b.WriteString(sTitle.Render(f.title) + "\n")
	if note, ok := strings.CutPrefix(f.note, "! "); ok {
		b.WriteString(sAmber.Render("! ") + wrap(note, min(width, 78)-2, 2) + "\n")
	} else if f.note != "" {
		b.WriteString(sDim.Render(wrap(f.note, min(width, 78), 0)) + "\n")
	}
	b.WriteString("\n")
	for i, x := range f.fields {
		if !f.visible(i) {
			continue
		}
		focused := i == f.focus
		lbl := sDim.Render(fit(x.label, labelW, false))
		if focused {
			lbl = sAccent.Bold(true).Render(fit(x.label, labelW, false))
		}
		var v string
		switch x.kind {
		case fText:
			v = x.input.View()
			if pad := x.input.Width + 1 - ansi.StringWidth(v); pad > 0 {
				v += strings.Repeat(" ", pad)
			}
		case fToggle:
			mark := "[ ]"
			if x.on {
				mark = "[x]"
			}
			if focused {
				mark = sAccent.Render(mark)
			}
			v = mark
		case fChoice:
			opts := make([]string, len(x.options))
			for j, o := range x.options {
				switch {
				case j == x.choice && focused:
					opts[j] = sAccent.Bold(true).Underline(true).Render(o)
				case j == x.choice:
					opts[j] = sBold.Underline(true).Render(o)
				default:
					opts[j] = sDim.Render(o)
				}
			}
			v = strings.Join(opts, sDim.Render(" · "))
		}
		line := lbl + v
		if x.hint != "" && ansi.StringWidth(line)+2+ansi.StringWidth(x.hint) <= width {
			line += "  " + sDim.Render(x.hint)
		}
		b.WriteString(line + "\n")
		for _, is := range f.issues {
			if is.field == x.key && is.text != "" {
				b.WriteString(f.issueLine(is, width) + "\n")
			}
		}
	}
	for _, is := range f.issues {
		if is.field == "" && is.text != "" {
			b.WriteString(f.issueLine(is, width) + "\n")
		}
	}
	if p := f.planBox.render(m, width); p != "" {
		b.WriteString("\n" + p)
	}
	if f.submitErr != "" {
		b.WriteString("\n" + wrap(sRed.Render("failed  ")+f.submitErr, width, 8) + "\n")
	}
	if f.pending {
		b.WriteString("\n" + sDim.Render("working…") + "\n")
	}
	return b.String()
}

func (f *form) hints(m *model) string {
	action := f.action
	if m.svc.IsDryRun() {
		action = "show plan"
	}
	return "enter " + action + " · tab next field · ←→ choose · esc cancel"
}

// typeConfirm asks for the name before a destructive change.
type typeConfirm struct {
	title, detail, want, action string
	input                       textinput.Model
	run                         func() tea.Cmd
	pending, mismatch           bool
	planBox
}

func newTypeConfirm(title, detail, want, action string, run func() tea.Cmd) *typeConfirm {
	in := newInput()
	in.Prompt = sDim.Render("> ")
	in.Focus()
	return &typeConfirm{title: title, detail: detail, want: want, action: action, input: in, run: run}
}

func (t *typeConfirm) update(m *model, msg tea.KeyMsg) (bool, tea.Cmd) {
	if t.pending {
		return false, nil
	}
	switch msg.String() {
	case "esc":
		return true, nil
	case "enter":
		if t.input.Value() != t.want {
			t.mismatch = true
			return false, nil
		}
		if t.planErr != nil {
			return false, nil
		}
		t.pending = true
		return false, t.run()
	}
	t.mismatch = false
	var cmd tea.Cmd
	t.input, cmd = t.input.Update(msg)
	return false, cmd
}

func (t *typeConfirm) view(m *model, width, height int) string {
	var b strings.Builder
	b.WriteString(sTitle.Render(t.title) + "\n\n" + wrap(t.detail, min(width, 78), 0) + "\n\n")
	if p := t.planBox.render(m, width); p != "" {
		b.WriteString(p + "\n")
	}
	b.WriteString("Type " + sBold.Render(t.want) + " to confirm:\n" + t.input.View() + "\n")
	if t.mismatch {
		b.WriteString(sAmber.Render("the name does not match") + "\n")
	}
	if t.pending {
		b.WriteString("\n" + sDim.Render("working…"))
	}
	return b.String()
}

func (t *typeConfirm) hints(m *model) string {
	if m.svc.IsDryRun() {
		return "enter show plan · esc cancel"
	}
	return "enter " + t.action + " · esc cancel"
}

// yesNo confirms a change that can be undone.
type yesNo struct {
	title, detail, action string
	run                   func() tea.Cmd
	pending               bool
	planBox
}

func (y *yesNo) update(m *model, msg tea.KeyMsg) (bool, tea.Cmd) {
	if y.pending {
		return false, nil
	}
	switch msg.String() {
	case "y", "enter":
		if y.planErr != nil {
			return false, nil
		}
		y.pending = true
		return false, y.run()
	case "n", "esc":
		return true, nil
	}
	return false, nil
}

func (y *yesNo) view(m *model, width, height int) string {
	s := sTitle.Render(y.title) + "\n\n" + wrap(y.detail, min(width, 78), 0) + "\n"
	if p := y.planBox.render(m, width); p != "" {
		s += "\n" + p
	}
	if y.pending {
		s += "\n" + sDim.Render("working…")
	}
	return s
}

func (y *yesNo) hints(m *model) string {
	if m.svc.IsDryRun() {
		return "y show plan · n cancel"
	}
	return "y " + y.action + " · n cancel"
}

// textView shows text (help, a policy, a new secret). copy is what c copies.
type textView struct {
	title, body, copy, copyWhat string
	copied                      bool
	offset                      int
}

func (t *textView) update(m *model, msg tea.KeyMsg) (bool, tea.Cmd) {
	switch msg.String() {
	case "c":
		if t.copy != "" {
			copyToClipboard(t.copy)
			t.copied = true
		}
	case "up", "k":
		t.offset = max(0, t.offset-1)
	case "down", "j":
		t.offset++
	case "esc", "enter", "q", "?":
		return true, nil
	}
	return false, nil
}

func (t *textView) view(m *model, width, height int) string {
	lines := strings.Split(strings.TrimRight(t.body, "\n"), "\n")
	room := max(1, height-4)
	t.offset = min(t.offset, max(0, len(lines)-room))
	end := min(len(lines), t.offset+room)
	s := sTitle.Render(t.title) + "\n\n" + strings.Join(lines[t.offset:end], "\n") + "\n"
	if t.copied {
		s += "\n" + sGreen.Render("copied") + sDim.Render("  remote terminals need clipboard access (OSC 52)")
	}
	return s
}

func (t *textView) hints(m *model) string {
	h := "esc close"
	// the body gets the screen minus header, tabs, title and footer
	if strings.Count(strings.TrimRight(t.body, "\n"), "\n")+1 > m.height-7 {
		h = "↑↓ scroll · " + h
	}
	if t.copy != "" {
		h = "c copy " + t.copyWhat + " · " + h
	}
	return h
}

var errNoSelection = errors.New("nothing selected")
