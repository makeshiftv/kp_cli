package main

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// ---------- password generator: replaces the editor in the pane, like the folder picker ----------

var genRows = []string{"Length", "A-Z", "a-z", "0-9", "Symbols", "No look-alikes"}

// genFlags are the toggles behind rows 1.. of genRows.
func genFlags(o *GenOpts) []*bool {
	return []*bool{&o.Upper, &o.Lower, &o.Digits, &o.Symbols, &o.NoLookAlike}
}

func (m *model) openGen() {
	if m.genOpts.Length == 0 {
		m.genOpts = DefaultGen()
	}
	m.form.gen, m.form.genCur, m.form.genPw = true, 0, GenerateWith(m.genOpts)
}

// genAdjust changes the length by d (row 0) or toggles row i, then regenerates.
func (m *model) genAdjust(i, d int) {
	o := &m.genOpts
	if i == 0 {
		o.Length = min(max(o.Length+d, 4), 128)
	} else if i < len(genRows) {
		f := genFlags(o)[i-1]
		*f = !*f
		if !o.Upper && !o.Lower && !o.Digits && !o.Symbols {
			*f = true // keep at least one character group
		}
	}
	m.form.genPw = GenerateWith(*o)
}

func (m *model) genUse() tea.Cmd {
	m.form.in[sPass].SetValue(m.form.genPw)
	m.form.gen, m.form.reveal = false, false
	m.toggleFormReveal()
	return m.formFocus(sPass)
}

func (m model) keyGen(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	f, n := m.form, len(genRows)
	switch k := msg.String(); k {
	case "esc":
		f.gen = false
	case "enter":
		return m, m.genUse()
	case "ctrl+g", "r":
		f.genPw = GenerateWith(m.genOpts)
	case "up", "k", "shift+tab":
		f.genCur = (f.genCur + n - 1) % n
	case "down", "j", "tab":
		f.genCur = (f.genCur + 1) % n
	case "left", "right", "space":
		m.genAdjust(f.genCur, map[string]int{"left": -1, "right": 1}[k])
	}
	return m, nil
}

func (m model) hitGen(arg string) (tea.Model, tea.Cmd) {
	a, ok := strings.CutPrefix(arg, "gn:")
	switch {
	case !ok || a == "close":
		m.form.gen = false
	case a == "ok":
		return m, m.genUse()
	case a == "regen":
		m.form.genPw = GenerateWith(m.genOpts)
	case a == "dec", a == "inc":
		m.form.genCur = 0
		m.genAdjust(0, map[string]int{"dec": -1, "inc": 1}[a])
	default: // a row: focus it, and toggle it if it's a checkbox
		if i, err := strconv.Atoi(a); err == nil {
			m.form.genCur = i
			if i > 0 {
				m.genAdjust(i, 0)
			}
		}
	}
	return m, nil
}

func (m model) viewGen(c *canvas, x, y, w, h int) {
	s, f, o, y0 := m.st, m.form, m.genOpts, y
	c.put(x, y, 1, s.pane(true).Width(w).Height(h).Render(""), "f:gn:pane")
	iw, ix := w-4, x+2
	c.put(ix, y+1, 2, s.bigTitle.Render("Generate password"), "")

	lines := strings.SplitN(ansi.Hardwrap(f.genPw, iw, true), "\n", 3) // 128 chars fit in 3 lines
	for i, l := range lines {
		c.put(ix, y+3+i, 2, s.totp.Render(ansi.Truncate(l, iw, "…")), "")
	}
	y += len(lines) - 1
	c.put(ix, y+4, 2, s.muted.Render(fmt.Sprintf("%.0f bits of entropy", o.Bits())), "")

	flags := genFlags(&o)
	for i, name := range genRows {
		ry, id := y+6+i, "f:gn:"+strconv.Itoa(i)
		lbl, bar := s.label, " "
		if i == f.genCur {
			lbl, bar = s.labelFocus, s.bar.Render("▌")
		}
		c.put(ix, ry, 2, bar+" "+lbl.Width(16).Render(name), id)
		vx := ix + 19
		if i == 0 {
			dec, inc := s.chip.Render("‹"), s.chip.Render("›")
			v := s.value.Width(5).Align(lipgloss.Center).Render(strconv.Itoa(o.Length))
			c.put(vx, ry, 3, dec, "f:gn:dec")
			c.put(vx+lipgloss.Width(dec)+1, ry, 2, v, id)
			c.put(vx+lipgloss.Width(dec)+1+lipgloss.Width(v)+1, ry, 3, inc, "f:gn:inc")
		} else if *flags[i-1] {
			c.put(vx, ry, 2, s.accent.Render("[✓]"), id)
		} else {
			c.put(vx, ry, 2, s.muted.Render("[ ]"), id)
		}
	}

	by := y0 + h - 2
	use := s.btn("Use ⏎")
	c.put(ix, by, 3, use, "f:gn:ok")
	regen := s.ghost("New", "^g")
	c.put(ix+lipgloss.Width(use)+1, by, 3, regen, "f:gn:regen")
	c.put(ix+lipgloss.Width(use)+lipgloss.Width(regen)+2, by, 3, s.ghost("Back", "esc"), "f:gn:close")
}
