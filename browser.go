package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// browser is a small file picker for the start screen. bubbles/filepicker has no
// mouse support and hides its cursor/scroll state, so rows couldn't be hit-tested.
type browser struct {
	open     bool
	target   int  // start.in index being filled: 0 database, 1 key file
	dirsOnly bool // create mode: choose a folder
	dir      string
	rows     []fileRow
	cur, off int
	allFiles bool // database target: show every file, not just .kdbx
	hidden   bool
	err      string
}

type fileRow struct {
	name string
	dir  bool
	size int64
	mod  time.Time
}

func (b *browser) load(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		b.err = err.Error()
		return
	}
	b.dir, b.err, b.cur, b.off = dir, "", 0, 0
	b.rows = b.rows[:0]
	for _, e := range ents {
		name := e.Name()
		if !b.hidden && strings.HasPrefix(name, ".") {
			continue
		}
		info, err := os.Stat(filepath.Join(dir, name)) // follows symlinks
		if err != nil {
			continue
		}
		r := fileRow{name, info.IsDir(), info.Size(), info.ModTime()}
		if !r.dir && (b.dirsOnly || b.target == 0 && !b.allFiles && !strings.EqualFold(filepath.Ext(name), ".kdbx")) {
			continue
		}
		b.rows = append(b.rows, r)
	}
	slices.SortFunc(b.rows, func(x, y fileRow) int {
		if x.dir != y.dir {
			if x.dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(x.name), strings.ToLower(y.name))
	})
}

// openBrowser starts in the folder of the field's current value, else the last
// folder browsed (kept in the config across runs), else home.
func (m *model) openBrowser(target int) {
	b := &m.br
	b.open, b.target, b.dirsOnly, b.allFiles = true, target, m.start.create && target == 0, false
	dir, _ := os.UserHomeDir()
	if st, err := os.Stat(m.cfg.BrowseDir); m.cfg.BrowseDir != "" && err == nil && st.IsDir() {
		dir = m.cfg.BrowseDir
	}
	if v := strings.TrimSpace(m.start.in[target].Value()); v != "" {
		p := expandPath(v)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			dir = p
		} else if st, err := os.Stat(filepath.Dir(p)); err == nil && st.IsDir() {
			dir = filepath.Dir(p)
		}
	}
	b.load(dir)
}

// activate opens the row's folder, or picks the file.
func (m *model) brActivate(i int) tea.Cmd {
	b := &m.br
	if i < 0 || i >= len(b.rows) {
		return nil
	}
	r := b.rows[i]
	p := filepath.Join(b.dir, r.name)
	if r.dir {
		b.load(p)
		return nil
	}
	return m.pick(p)
}

// closeBrowser remembers where the user was, so the next browse starts there.
func (m *model) closeBrowser() {
	m.br.open = false
	if m.br.dir != "" && m.br.dir != m.cfg.BrowseDir {
		m.cfg.BrowseDir = m.br.dir
		m.saveConfig()
	}
}

func (m *model) pick(p string) tea.Cmd {
	m.closeBrowser()
	m.start.err = ""
	m.start.in[m.br.target].SetValue(tildify(p))
	m.start.in[m.br.target].CursorEnd()
	if m.br.target == 0 {
		return m.startFocus(1) // next: key file (open) or password (create)
	}
	return nil
}

// useFolder (create mode) keeps the typed file name and swaps in the chosen folder.
func (m *model) useFolder() tea.Cmd {
	name := "vault.kdbx"
	if v := strings.TrimSpace(m.start.in[0].Value()); v != "" && !strings.HasSuffix(v, "/") {
		if st, err := os.Stat(expandPath(v)); err != nil || !st.IsDir() {
			name = filepath.Base(v) // submitStart adds .kdbx if there's no extension
		}
	}
	return m.pick(filepath.Join(m.br.dir, name))
}

func (m *model) brMove(d int) {
	b := &m.br
	if len(b.rows) == 0 {
		return
	}
	b.cur = min(max(b.cur+d, 0), len(b.rows)-1)
	rows := m.brRows()
	if b.cur < b.off {
		b.off = b.cur
	}
	if b.cur >= b.off+rows {
		b.off = b.cur - rows + 1
	}
}

func (m *model) brUp() {
	child := filepath.Base(m.br.dir)
	m.br.load(filepath.Dir(m.br.dir))
	for i, r := range m.br.rows { // keep the folder we came from selected
		if r.name == child {
			m.brMove(i)
		}
	}
}

func (m model) keyBrowser(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	b := &m.br
	switch msg.String() {
	case "esc":
		m.closeBrowser()
	case "up", "k":
		m.brMove(-1)
	case "down", "j":
		m.brMove(1)
	case "pgup":
		m.brMove(-m.brRows())
	case "pgdown":
		m.brMove(m.brRows())
	case "home", "g":
		m.brMove(-len(b.rows))
	case "end", "G":
		m.brMove(len(b.rows))
	case "enter":
		return m, m.brActivate(b.cur)
	case "backspace", "left": // up a folder (enter can't do this)
		m.brUp()
	case "~":
		home, _ := os.UserHomeDir()
		b.load(home)
	case ".":
		b.hidden = !b.hidden
		b.load(b.dir)
	case "a":
		if b.target == 0 && !b.dirsOnly {
			b.allFiles = !b.allFiles
			b.load(b.dir)
		}
	case "ctrl+s", "u":
		if b.dirsOnly {
			return m, m.useFolder()
		}
	}
	return m, nil
}

func (m model) hitBrowser(arg string, wheel bool, dir int) (tea.Model, tea.Cmd) {
	b := &m.br
	if wheel {
		m.brMove(dir)
		return m, nil
	}
	switch arg {
	case "up":
		m.brUp()
	case "home":
		home, _ := os.UserHomeDir()
		b.load(home)
	case "hidden":
		b.hidden = !b.hidden
		b.load(b.dir)
	case "all":
		b.allFiles = !b.allFiles
		b.load(b.dir)
	case "use":
		return m, m.useFolder()
	case "close":
		m.closeBrowser()
	default: // row:i — click selects, clicking the selected row opens it
		if i, err := strconv.Atoi(strings.TrimPrefix(arg, "row:")); err == nil {
			if i == b.cur {
				return m, m.brActivate(i)
			}
			b.cur = i
		}
	}
	return m, nil
}

func (m model) brSize() (w, h int) { return min(76, m.w-2), min(m.h-2, 20) }

func (m model) brRows() int { _, h := m.brSize(); return max(h-8, 1) }

func (m model) viewBrowser(c *canvas) {
	s, b := m.st, m.br
	cw, ch := m.brSize()
	iw := cw - 6
	x, y := (m.w-cw)/2, max((m.h-ch)/2, 0)
	c.put(x, y, 10, s.modal.Width(cw).Height(ch).Render(""), "br:box")
	ix, cy := x+3, y+1

	title := "Choose a database"
	switch {
	case b.dirsOnly:
		title = "Choose a folder for the new database"
	case b.target == 1:
		title = "Choose a key file"
	}
	c.put(ix, cy, 11, s.bigTitle.Render(title), "")
	cy++
	c.put(ix, cy, 11, s.muted.Render(ansi.TruncateLeft(tildify(b.dir), max(lipgloss.Width(tildify(b.dir))-iw, 0), "…")), "")
	cy += 2

	rows := m.brRows()
	if len(b.rows) == 0 {
		msg := "Empty folder"
		if b.target == 0 && !b.dirsOnly && !b.allFiles {
			msg = "No folders or .kdbx files here · a shows all files"
		}
		c.put(ix, cy, 11, s.muted.Width(iw).Align(lipgloss.Center).Render(msg), "")
	}
	for r := 0; r < rows && b.off+r < len(b.rows); r++ {
		i := b.off + r
		f := b.rows[i]
		icon, name, meta := s.muted.Render("  "), s.value, ""
		switch {
		case f.dir:
			icon, name = s.accent2.Render("▸ "), s.value.Bold(true)
		case strings.EqualFold(filepath.Ext(f.name), ".kdbx"):
			icon, name = s.accent.Render("◆ "), s.value
		}
		if !f.dir {
			meta = humanSize(f.size) + "  " + f.mod.Format("2 Jan 2006")
		}
		if i == b.cur {
			name = s.rowSel
			icon = s.bar.Render("▌") + icon
		} else {
			icon = " " + icon
		}
		metaW := lipgloss.Width(meta)
		label := name.Width(iw - 3 - metaW - 1).Render(ansi.Truncate(f.name, iw-3-metaW-2, "…"))
		c.put(ix, cy+r, 11, icon+label+s.muted.Render(" "+meta), "br:row:"+strconv.Itoa(i))
	}
	if b.err != "" {
		c.put(ix, y+ch-3, 11, s.err.Render(ansi.Truncate(b.err, iw, "…")), "")
	} else if len(b.rows) > rows {
		pct := s.muted.Render(fmt.Sprintf("%d of %d", b.cur+1, len(b.rows)))
		c.put(ix+iw-lipgloss.Width(pct), y+ch-3, 11, pct, "")
	}

	// action row
	cx, by := ix, y+ch-2
	put := func(r, id string) {
		if cx+lipgloss.Width(r) > ix+iw { // narrow: drop what doesn't fit (keys still work)
			return
		}
		c.put(cx, by, 12, r, id)
		cx += lipgloss.Width(r) + 2
	}
	if b.dirsOnly {
		put(s.btn("Use folder  u"), "br:use")
	}
	put(s.keyChip("←", "Up"), "br:up")
	put(s.keyChip("~", "Home"), "br:home")
	put(s.keyChip(".", "Hidden"), "br:hidden")
	if b.target == 0 && !b.dirsOnly {
		put(s.keyChip("a", map[bool]string{true: ".kdbx only", false: "All files"}[b.allFiles]), "br:all")
	}
	if cancel := s.ghost("Cancel", "esc"); cx+lipgloss.Width(cancel) <= ix+iw {
		c.put(ix+iw-lipgloss.Width(cancel), by, 12, cancel, "br:close")
	}
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// tildify shortens the home directory to "~" for display.
func tildify(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home) {
		return "~" + p[len(home):]
	}
	return p
}
