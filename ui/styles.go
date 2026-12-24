package ui

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/monobilisim/vgw-manager/size"
)

// One accent for focus and selection; red, amber and green only for state,
// always next to a text label. The background is never painted.
var (
	cAccent = lipgloss.AdaptiveColor{Light: "#2450b8", Dark: "#8ab0ff"}
	cRed    = lipgloss.AdaptiveColor{Light: "#b42318", Dark: "#ff7b72"}
	cAmber  = lipgloss.AdaptiveColor{Light: "#9a5b00", Dark: "#e3b341"}
	cGreen  = lipgloss.AdaptiveColor{Light: "#1a7f37", Dark: "#56d364"}
	cDim    = lipgloss.AdaptiveColor{Light: "#6e7781", Dark: "#8b949e"}
	cSelBg  = lipgloss.AdaptiveColor{Light: "#dde7fb", Dark: "#24324f"}
	cTrack  = lipgloss.AdaptiveColor{Light: "#d0d7de", Dark: "#3b434d"}

	sPlain  = lipgloss.NewStyle()
	sBold   = lipgloss.NewStyle().Bold(true)
	sAccent = lipgloss.NewStyle().Foreground(cAccent)
	sTitle  = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sRed    = lipgloss.NewStyle().Foreground(cRed)
	sAmber  = lipgloss.NewStyle().Foreground(cAmber)
	sGreen  = lipgloss.NewStyle().Foreground(cGreen)
	sDim    = lipgloss.NewStyle().Foreground(cDim)
	sTrack  = lipgloss.NewStyle().Foreground(cTrack)
	sHead   = lipgloss.NewStyle().Foreground(cDim).Bold(true)
)

// short prints a size the way zfs list does: "1.6T", "412G".
func short(b int64) string {
	s := size.Format(b)
	s = strings.TrimSuffix(strings.TrimSuffix(s, "iB"), " B")
	return strings.ReplaceAll(s, " ", "")
}

func itoa(n int) string { return strconv.Itoa(n) }

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return itoa(n) + " " + word + "s"
}

// cell is one table cell: text and its style, or several styled parts.
type cell struct {
	text  string
	style lipgloss.Style
	parts []cell
}

func c(text string) cell                     { return cell{text: text, style: sPlain} }
func cs(text string, st lipgloss.Style) cell { return cell{text: text, style: st} }
func cparts(parts ...cell) cell              { return cell{parts: parts} }

type column struct {
	title string
	width int // 0 shares the remaining width
	right bool
	max   int // caps a flexible column
}

// layoutColumns gives flexible columns the space left over (at least 6 each).
func layoutColumns(cols []column, total int) []int {
	w := make([]int, len(cols))
	left, flex := total-2*(len(cols)-1), 0
	for i, col := range cols {
		w[i] = col.width
		left -= col.width
		if col.width == 0 {
			flex++
		}
	}
	for flex > 0 {
		each := max(6, left/flex)
		capped := false
		for i, col := range cols {
			if w[i] == 0 && col.max > 0 && col.max < each {
				w[i] = col.max
				left -= col.max
				flex--
				capped = true
			}
		}
		if capped {
			continue
		}
		for i := range w {
			if w[i] == 0 {
				w[i] = each
			}
		}
		break
	}
	return w
}

func fit(s string, w int, right bool) string {
	s = ansi.Truncate(s, w, "…")
	pad := w - ansi.StringWidth(s)
	if pad <= 0 {
		return s
	}
	if right {
		return strings.Repeat(" ", pad) + s
	}
	return s + strings.Repeat(" ", pad)
}

func renderCell(x cell, w int, right, sel bool) string {
	bg := func(st lipgloss.Style) lipgloss.Style {
		if sel {
			return st.Background(cSelBg)
		}
		return st
	}
	if x.parts == nil {
		return bg(x.style).Render(fit(x.text, w, right))
	}
	var b strings.Builder
	left := w
	for _, p := range x.parts {
		t := ansi.Truncate(p.text, left, "")
		left -= ansi.StringWidth(t)
		b.WriteString(bg(p.style).Render(t))
	}
	pad := bg(sPlain).Render(strings.Repeat(" ", max(0, left)))
	if right {
		return pad + b.String()
	}
	return b.String() + pad
}

func renderRow(cols []column, widths []int, row []cell, sel bool) string {
	parts := make([]string, len(cols))
	for i, col := range cols {
		parts[i] = renderCell(row[i], widths[i], col.right, sel)
	}
	gap := "  "
	if sel {
		gap = lipgloss.NewStyle().Background(cSelBg).Render(gap)
	}
	return strings.Join(parts, gap)
}

// list keeps a cursor and scroll offset for one table.
type list struct {
	cursor, offset int
}

func (l *list) move(d, n int) {
	l.cursor = max(0, min(n-1, l.cursor+d))
}

// nav moves the cursor for the usual list keys and reports whether the key was one.
// ←/→ jump a page, like the old paged lists.
func (l *list) nav(k string, n int) bool {
	const page = 10
	switch k {
	case "up", "k":
		l.move(-1, n)
	case "down", "j":
		l.move(1, n)
	case "pgup", "left", "h":
		l.move(-page, n)
	case "pgdown", "right", "l":
		l.move(page, n)
	case "home", "g":
		l.cursor = 0
	case "end", "G":
		l.cursor = max(0, n-1)
	default:
		return false
	}
	return true
}

// renderTable draws a header and the visible rows, keeping the cursor in view.
func renderTable(cols []column, rows [][]cell, l *list, width, height int) string {
	widths := layoutColumns(cols, width)
	head := make([]string, len(cols))
	for i, col := range cols {
		head[i] = sHead.Render(fit(col.title, widths[i], col.right))
	}
	out := []string{strings.Join(head, "  ")}
	visible := max(1, height-1)
	if l.cursor >= len(rows) {
		l.cursor = max(0, len(rows)-1)
	}
	if l.cursor < l.offset {
		l.offset = l.cursor
	}
	if l.cursor >= l.offset+visible {
		l.offset = l.cursor - visible + 1
	}
	for i := l.offset; i < len(rows) && i < l.offset+visible; i++ {
		out = append(out, renderRow(cols, widths, rows[i], i == l.cursor))
	}
	return strings.Join(out, "\n")
}

// bar draws a usage bar coloured by state.
func bar(pct, width int, st lipgloss.Style) []cell {
	fill := min(width, max(0, pct*width/100))
	if pct > 0 && fill == 0 {
		fill = 1
	}
	return []cell{cs(strings.Repeat("█", fill), st), cs(strings.Repeat("░", width-fill), sTrack)}
}

// label pads a detail label to the label column.
func label(s string) string { return sDim.Render(fit(s, 13, false)) }
