package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type modal int

const (
	modalNone modal = iota
	modalSettings
	modalTheme
	modalPassword // change the master password, over the settings screen
	modalKeyFile  // change the key file, over the settings screen
)

// settingsRows: theme, rounded buttons, clipboard clear, auto-lock, master password, key file.
const settingsRows = 6

// credDlg is the master password or key file dialog.
type credDlg struct {
	in    [2]textinput.Model // new password, confirm | key file path
	focus int
	err   string
	note  string // key file dialog: what ^g did
}

type (
	tickMsg     time.Time
	unlockedMsg struct {
		v   *Vault
		err error
	}
	createdMsg struct {
		v   *Vault
		err error
	}
	// hitMsg is a click/wheel on a layer with an ID, resolved by View().OnMouse.
	hitMsg struct {
		id  string
		btn tea.MouseButton
	}
	// splitMsg drags the list/pane divider: press on it, move, release.
	splitMsg struct {
		x    int
		done bool
	}
)

type model struct {
	path, keyfile string
	cfg           Config
	st            *styles // pointer, like form: see the size note on form
	w, h          int
	now           time.Time
	lastInput     time.Time

	// start screen (path == ""): open an existing database or create one
	start start
	br    browser

	// unlock
	readOnly      bool   // open without saving anything (-r, or the toggle on the unlock screen; remembered)
	back, backKey string // database the start screen returns to on esc ("" = quit)
	unlockFocus   int    // 0 password, 1 read-only toggle
	vault         *Vault
	pw            textinput.Model
	unlocking     bool
	unlockErr     string
	spin          spinner.Model // shown while unlocking or creating

	// main
	search    textinput.Model
	searching bool
	folder    string // current folder path, "" = root
	rows      []row  // what the list shows (see refilter)
	cur, off  int
	detail    bool // narrow layout: detail pane open
	reveal    bool
	delAsk    string  // set: the detail pane asks to delete the selected row
	dsc       *scroll // detail pane scroll; pointer so View can record the limit that Update clamps to
	dfocus    bool    // wide layout: arrow keys scroll the detail pane instead of moving in the list (→ / ←)

	modal modal
	// form and st are pointers so model stays under Go's 64 KB limit for stack
	// copies: bubbletea passes model by value, and at 149 KB every copy was a heap allocation.
	form    *form
	genOpts GenOpts // password generator settings, kept for the session
	setCur  int
	pwc     *credDlg // set while modalPassword or modalKeyFile is open
	drag    bool     // dragging the list/pane divider
	prompt  prompt

	themeCur  int
	themeOrig string
	themeBack modal // where the theme picker returns to

	toast      string
	toastErr   bool
	toastUntil time.Time
	clip       string
	clipUntil  time.Time
	clipOSC    bool
}

// scroll is a pane's scroll offset; View sets max, which only it can measure.
type scroll struct{ off, max int }

func (s *scroll) by(d int) { s.off = min(max(s.off+d, 0), s.max) }

type start struct {
	create bool
	in     [4]textinput.Model // path, key file (open) | password, confirm (create)
	focus  int                // index into fields()
	busy   bool
	err    string
}

var startLabels = [...]string{"Database file", "Key file (optional)", "Master password", "Confirm password"}

// fields are the inputs shown in the current mode.
func (s start) fields() []int {
	if s.create {
		return []int{0, 2, 3}
	}
	return []int{0, 1}
}

// newModel opens the unlock screen for path, or the start screen when path is ""
// or doesn't exist yet (then prefilled in create mode).
func newModel(path, keyfile string) model {
	m := model{keyfile: keyfile, cfg: loadConfig(), now: time.Now(), lastInput: time.Now(), form: &form{}}
	m.dsc = &scroll{}
	m.spin = spinner.New(spinner.WithSpinner(spinner.MiniDot))
	m.readOnly = m.cfg.ReadOnly
	m.pw = newInput("master password", true)
	m.search = newInput("Search", false)
	for i, ph := range []string{"~/vault.kdbx", "none", "choose a strong password", "type it again"} {
		m.start.in[i] = newInput(ph, i >= 2)
	}
	if path != "" {
		if _, err := os.Stat(path); err == nil {
			m.path = expandPath(path)
		} else {
			m.start.create = true
			m.start.in[0].SetValue(tildify(expandPath(path)))
		}
	}
	m.applyTheme()
	if m.path != "" {
		m.pw.Focus()
	} else {
		m.startFocus(0)
	}
	return m
}

// fitInput sets the width and re-runs scrolling; SetWidth alone leaves a long
// value (set before the width was known) unclipped, so it wraps.
func fitInput(ti *textinput.Model, w int) {
	ti.SetWidth(w)
	ti.SetCursor(ti.Position())
}

func newInput(placeholder string, secret bool) textinput.Model {
	ti := textinput.New()
	ti.Prompt, ti.Placeholder = "", placeholder
	if secret {
		ti.EchoMode, ti.EchoCharacter = textinput.EchoPassword, '•'
	}
	return ti
}

func (m *model) applyTheme() {
	m.st = newStyles(themeByName(m.cfg.Theme), !m.cfg.Square)
	m.pw.SetStyles(m.st.input)
	m.search.SetStyles(m.st.input)
	for i := range m.form.in {
		m.form.in[i].SetStyles(m.st.inputField)
	}
	for i := range m.start.in {
		m.start.in[i].SetStyles(m.st.inputField)
	}
	m.form.secret.SetStyles(m.st.inputField)
	m.form.notes.SetStyles(m.st.area)
	for i := range m.form.attrs {
		m.form.attrs[i].name.SetStyles(m.st.inputField)
		m.form.attrs[i].value.SetStyles(m.st.inputField)
	}
}

func (m *model) startFocus(i int) tea.Cmd {
	f := m.start.fields()
	m.start.focus = (i + len(f)) % len(f)
	for j := range m.start.in {
		m.start.in[j].Blur()
	}
	return m.start.in[f[m.start.focus]].Focus()
}

func (m *model) startMode(create bool) tea.Cmd {
	m.start.create, m.start.err = create, ""
	return m.startFocus(0)
}

func (m model) keyStart(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	n := len(m.start.fields())
	switch msg.String() {
	case "esc": // back to the database we came from, if any
		if m.back == "" {
			return m, m.quit()
		}
		return m, m.startBack()
	case "ctrl+o":
		return m, m.startMode(false)
	case "ctrl+n":
		return m, m.startMode(true)
	case "ctrl+f": // browse for the focused path field (database by default)
		target := 0
		if m.start.fields()[m.start.focus] == 1 {
			target = 1
		}
		m.openBrowser(target)
		return m, nil
	case "tab", "down":
		return m, m.startFocus(m.start.focus + 1)
	case "shift+tab", "up":
		return m, m.startFocus(m.start.focus - 1)
	case "enter":
		if m.start.focus < n-1 {
			return m, m.startFocus(m.start.focus + 1)
		}
		return m.submitStart()
	}
	var cmd tea.Cmd
	i := m.start.fields()[m.start.focus]
	m.start.in[i], cmd = m.start.in[i].Update(msg)
	return m, cmd
}

func (m model) submitStart() (tea.Model, tea.Cmd) {
	s := &m.start
	if s.busy {
		return m, nil
	}
	raw := strings.TrimSpace(s.in[0].Value())
	if raw == "" {
		s.err = "Enter a file path"
		return m, m.startFocus(0)
	}
	path := expandPath(raw)
	_, statErr := os.Stat(path)
	if !s.create {
		if statErr != nil {
			s.err = "No database at that path — ctrl+n to create it"
			return m, m.startFocus(0)
		}
		m.path, m.keyfile, s.err = path, "", ""
		if kf := strings.TrimSpace(s.in[1].Value()); kf != "" {
			m.keyfile = expandPath(kf)
		}
		return m, m.pw.Focus()
	}

	if filepath.Ext(path) == "" {
		path += ".kdbx"
		_, statErr = os.Stat(path)
	}
	pw := s.in[2].Value()
	switch {
	case statErr == nil:
		s.err = "That file already exists — ctrl+o to open it"
		return m, m.startFocus(0)
	case pw == "":
		s.err = "Choose a master password"
		return m, m.startFocus(1)
	case pw != s.in[3].Value():
		s.err = "Passwords don't match"
		s.in[3].SetValue("")
		return m, m.startFocus(2)
	}
	s.busy, s.err = true, ""
	return m, tea.Batch(m.spin.Tick, func() tea.Msg {
		if err := Create(path, pw); err != nil {
			return createdMsg{nil, err}
		}
		v, err := Open(path, pw, "")
		return createdMsg{v, err}
	})
}

// remember makes plain `kp` reopen this database next time.
func (m *model) remember() {
	if m.cfg.Database != m.path {
		m.cfg.Database = m.path
		m.saveConfig()
	}
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m model) Init() tea.Cmd { return tea.Batch(tick(), textinput.Blink) }

// ---------- update ----------

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil

	case tickMsg:
		m.now = time.Time(msg)
		var cmds []tea.Cmd
		if m.clip != "" && !m.now.Before(m.clipUntil) {
			cmds = append(cmds, m.clearClip())
		}
		if m.vault != nil && m.now.Sub(m.lastInput) >= time.Duration(m.cfg.LockMinutes)*time.Minute {
			cmds = append(cmds, m.lock("Locked after inactivity"))
		}
		return m, tea.Batch(append(cmds, tick())...)

	case spinner.TickMsg:
		if !m.unlocking && !m.start.busy {
			return m, nil // stop ticking
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case unlockedMsg:
		m.unlocking = false
		if msg.err != nil {
			m.unlockErr = msg.err.Error()
			if strings.HasPrefix(m.unlockErr, "cannot open") {
				m.unlockErr = "Wrong password or key file"
			}
			m.pw.SetValue("")
			return m, nil
		}
		m.vault, m.unlockErr = msg.v, ""
		debug.FreeOSMemory() // drop the KDF's 64 MiB now; otherwise the GC goal stays sized for it
		m.pw.SetValue("")
		m.pw.Blur()
		m.refilter()
		m.remember()
		if msg.v.ReadOnly && !m.readOnly {
			m.flash("Opened read-only: the file isn't writable", true)
		}
		return m, nil

	case createdMsg:
		m.start.busy = false
		if msg.err != nil {
			m.start.err = msg.err.Error()
			return m, nil
		}
		for i := range m.start.in {
			m.start.in[i].SetValue("")
		}
		m.path, m.keyfile, m.vault = msg.v.Path, "", msg.v
		debug.FreeOSMemory()
		m.refilter()
		m.remember()
		m.flash("✓ Created "+msg.v.Name()+" — press n to add your first entry", false)
		return m, nil

	case tea.MouseMsg:
		m.lastInput = m.now
		return m, nil // actions come through hitMsg

	case hitMsg:
		return m.onHit(msg)

	case splitMsg:
		if msg.done {
			m.drag = false
			m.saveConfig()
		} else {
			m.drag = true
			m.cfg.ListFrac = float64(m.clampList(msg.x-1)) / float64(m.w-2) // the gap follows the mouse
		}
		return m, nil

	case tea.KeyPressMsg:
		m.lastInput = m.now
		if msg.String() == "ctrl+c" {
			return m, m.quit()
		}
		switch {
		case m.path == "" && m.br.open:
			return m.keyBrowser(msg)
		case m.path == "":
			return m.keyStart(msg)
		case m.vault == nil:
			return m.keyUnlock(msg)
		case m.form.active: // editing happens in the detail pane
			return m.keyForm(msg)
		case m.prompt.active:
			return m.keyPrompt(msg)
		case m.modal == modalSettings:
			return m.keySettings(msg)
		case m.modal == modalTheme:
			return m.keyTheme(msg)
		case m.modal == modalPassword:
			return m.keyPassword(msg)
		case m.modal == modalKeyFile:
			return m.keyKeyFile(msg)
		}
		return m.keyMain(msg)
	}

	// cursor blink etc. for whichever input is focused
	var cmd tea.Cmd
	switch {
	case m.path == "":
		i := m.start.fields()[m.start.focus]
		m.start.in[i], cmd = m.start.in[i].Update(msg)
	case m.vault == nil:
		m.pw, cmd = m.pw.Update(msg)
	case m.form.active:
		cmd = m.updateFormInput(msg)
	case m.prompt.active:
		m.prompt.in, cmd = m.prompt.in.Update(msg)
	case m.modal == modalPassword || m.modal == modalKeyFile:
		m.pwc.in[m.pwc.focus], cmd = m.pwc.in[m.pwc.focus].Update(msg)
	case m.searching:
		m.search, cmd = m.search.Update(msg)
	}
	return m, cmd
}

func (m model) keyUnlock(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		if m.unlockFocus == 1 {
			m.toggleRO()
			return m, nil
		}
		return m.startUnlock()
	case "tab", "shift+tab", "up", "down":
		return m, m.unlockFocusTo(1 - m.unlockFocus)
	case "ctrl+r":
		m.toggleRO()
		return m, nil
	case "esc", "ctrl+o":
		return m, m.switchDB()
	}
	if m.unlockFocus == 1 { // typing goes back to the password
		cmd := m.unlockFocusTo(0)
		var c2 tea.Cmd
		m.pw, c2 = m.pw.Update(msg)
		return m, tea.Batch(cmd, c2)
	}
	var cmd tea.Cmd
	m.pw, cmd = m.pw.Update(msg)
	return m, cmd
}

func (m *model) toggleRO() {
	m.readOnly = !m.readOnly
	m.cfg.ReadOnly = m.readOnly
	m.saveConfig()
}

// startBack returns from the start screen to the database we came from.
func (m *model) startBack() tea.Cmd {
	if m.start.busy {
		return nil
	}
	m.path, m.keyfile, m.unlockFocus = m.back, m.backKey, 0
	return m.pw.Focus()
}

// switchDB leaves the unlock screen for the start screen; esc there comes back.
func (m *model) switchDB() tea.Cmd {
	if m.unlocking {
		return nil
	}
	m.back, m.backKey = m.path, m.keyfile
	m.path, m.keyfile, m.unlockErr = "", "", ""
	m.pw.SetValue("")
	m.pw.Blur()
	return m.startMode(false)
}

// unlockFocusTo moves focus between the password (0) and the read-only toggle (1);
// only the focused field shows a cursor.
func (m *model) unlockFocusTo(i int) tea.Cmd {
	m.unlockFocus = i
	if i == 0 {
		return m.pw.Focus()
	}
	m.pw.Blur()
	return nil
}

func (m model) startUnlock() (tea.Model, tea.Cmd) {
	if m.unlocking {
		return m, nil
	}
	m.unlocking, m.unlockErr = true, ""
	path, pw, kf, ro := m.path, m.pw.Value(), m.keyfile, m.readOnly
	return m, tea.Batch(m.spin.Tick, func() tea.Msg {
		v, err := Open(path, pw, kf)
		if v != nil && ro {
			v.ReadOnly = true
		}
		return unlockedMsg{v, err}
	})
}

func (m model) keyMain(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if m.delAsk != "" { // y or enter deletes, any other key cancels
		if k == "y" || k == "enter" {
			m.doDelete()
		} else {
			m.delAsk = ""
		}
		return m, nil
	}
	if m.searching {
		switch k {
		case "esc":
			m.searching = false
			m.search.SetValue("")
			m.search.Blur()
			m.refilter()
		case "enter":
			m.searching = false
			m.search.Blur()
			m.activate()
		case "up", "down", "pgup", "pgdown":
			m.move(map[string]int{"up": -1, "down": 1, "pgup": -m.pageRows(), "pgdown": m.pageRows()}[k])
		default:
			var cmd tea.Cmd
			before := m.search.Value()
			m.search, cmd = m.search.Update(msg)
			if m.search.Value() != before {
				m.refilter()
			}
			return m, cmd
		}
		return m, nil
	}

	if m.inDetail() { // the detail pane has focus: arrows scroll it, ← hands focus back
		if d, ok := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -m.pageRows(), "pgdown": m.pageRows(),
			"home": -1 << 20, "g": -1 << 20, "end": 1 << 20, "G": 1 << 20}[k]; ok {
			m.dsc.by(d)
			return m, nil
		}
		if k == "left" || k == "h" {
			m.dfocus, m.detail = false, false
			return m, nil
		}
	}

	switch k {
	case "q":
		return m, m.quit()
	case "/":
		return m, m.focusSearch()
	case "right", "l": // focus the detail pane (narrow: open it)
		if _, ok := m.selected(); ok {
			if m.narrow() {
				m.detail = true
			} else {
				m.dfocus = true
			}
		}
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-m.pageRows())
	case "pgdown":
		m.move(m.pageRows())
	case "home", "g":
		m.move(-len(m.rows))
	case "end", "G":
		m.move(len(m.rows))
	case "enter": // opens folders, ‹ Back, and entries (narrow layout)
		m.activate()
	case "esc": // one step back: detail pane, then search, then up a folder
		switch {
		case m.dfocus:
			m.dfocus = false
		case m.detail:
			m.detail = false
		case m.search.Value() != "":
			m.search.SetValue("")
			m.refilter()
		default:
			m.goUp()
		}
	case "F", "r", "e", "n", "d", "delete", "m":
		if m.blockedRO() {
			return m, nil
		}
		switch k {
		case "m":
			m.openMove()
		case "d", "delete":
			m.askDelete()
		case "F":
			return m, m.openPrompt(false)
		case "r":
			return m, m.openPrompt(true)
		case "e":
			if it, ok := m.selected(); ok {
				return m, m.openForm(false, it, sTitle)
			}
		case "n":
			return m, m.openForm(true, Item{}, sTitle)
		}
	case "T":
		m.openTheme()
	case "space":
		m.reveal = !m.reveal
	case "c", "u", "o", "t":
		return m, m.copyField(k)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9": // custom attributes, in the detail pane's order
		if it, ok := m.selected(); ok {
			if attrs := it.Attrs(); int(k[0]-'1') < len(attrs) {
				return m, m.copyField("attr:" + attrs[k[0]-'1'].Key)
			}
		}
	case "s", ",":
		m.modal, m.setCur = modalSettings, 0
	case "ctrl+l", "L":
		return m, m.lock("Locked")
	case "ctrl+d":
		m.dsc.by(m.pageRows() / 2)
	case "ctrl+u":
		m.dsc.by(-m.pageRows() / 2)
	}
	return m, nil
}

// Settings rows: see settingsRows. Enter opens the theme picker or the password
// dialog, flips a toggle, or steps a number.
func (m model) keySettings(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.modal = modalNone
	case "enter", "space":
		switch m.setCur {
		case 0:
			m.openTheme()
		case 4:
			return m, m.openPassword()
		case 5:
			return m, m.openKeyFile()
		default:
			m.settingsAdjust(0)
		}
	case "up", "k", "shift+tab":
		m.setCur = (m.setCur + settingsRows - 1) % settingsRows
	case "down", "j", "tab":
		m.setCur = (m.setCur + 1) % settingsRows
	case "left":
		m.settingsAdjust(-1)
	case "right":
		m.settingsAdjust(1)
	}
	return m, nil
}

func (m *model) settingsAdjust(d int) {
	switch m.setCur {
	case 1: // a toggle: any key flips it
		m.cfg.Square = !m.cfg.Square
		m.applyTheme()
	case 2:
		m.cfg.ClearSeconds = min(max(m.cfg.ClearSeconds+5*d, 5), 120)
	case 3:
		m.cfg.LockMinutes = min(max(m.cfg.LockMinutes+d, 1), 60)
	default:
		return
	}
	m.saveConfig()
}

// ---------- change master password: a dialog over the settings screen ----------

func (m *model) openPassword() tea.Cmd {
	if m.blockedRO() {
		return nil
	}
	p := &credDlg{}
	for i, ph := range []string{"new master password", "type it again"} {
		p.in[i] = newInput(ph, true)
		p.in[i].SetStyles(m.st.inputField)
	}
	m.pwc, m.modal = p, modalPassword
	return p.in[0].Focus()
}

func (m *model) pwFocus(i int) tea.Cmd {
	m.pwc.focus = i
	m.pwc.in[1-i].Blur()
	return m.pwc.in[i].Focus()
}

func (m *model) closeDlg() { m.modal, m.pwc = modalSettings, nil }

func (m model) keyPassword(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.closeDlg()
		return m, nil
	case "tab", "shift+tab", "up", "down":
		return m, m.pwFocus(1 - m.pwc.focus)
	case "enter":
		if m.pwc.focus == 0 {
			return m, m.pwFocus(1)
		}
		return m.submitPassword()
	}
	var cmd tea.Cmd
	p := m.pwc
	p.in[p.focus], cmd = p.in[p.focus].Update(msg)
	p.err = ""
	return m, cmd
}

func (m model) submitPassword() (tea.Model, tea.Cmd) {
	p := m.pwc
	pw := p.in[0].Value()
	if pw != p.in[1].Value() {
		p.err = "Passwords don't match"
		p.in[1].SetValue("")
		return m, m.pwFocus(1)
	}
	if err := m.vault.ChangePassword(pw); err != nil {
		p.err = err.Error()
		return m, m.pwFocus(0)
	}
	m.closeDlg()
	m.flash("✓ Master password changed", false)
	return m, nil
}

// ---------- change key file: a path ("" = none), ^g writes a new one next to the database ----------

func (m *model) openKeyFile() tea.Cmd {
	if m.blockedRO() {
		return nil
	}
	p := &credDlg{}
	p.in[0] = newInput("none · path to a key file", false)
	p.in[0].SetStyles(m.st.inputField)
	if kf := m.vault.KeyFile(); kf != "" {
		p.in[0].SetValue(tildify(kf))
		p.in[0].CursorEnd()
	}
	m.pwc, m.modal = p, modalKeyFile
	return p.in[0].Focus()
}

func (m model) keyKeyFile(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.closeDlg()
		return m, nil
	case "enter":
		return m.submitKeyFile()
	case "ctrl+g":
		m.genKeyFile()
		return m, nil
	}
	var cmd tea.Cmd
	p := m.pwc
	p.in[0], cmd = p.in[0].Update(msg)
	p.err = ""
	return m, cmd
}

// genKeyFile writes a new key file beside the database (<name>.keyx, -2, -3...) and fills the path in.
func (m *model) genKeyFile() {
	p := m.pwc
	base := strings.TrimSuffix(m.vault.Path, filepath.Ext(m.vault.Path))
	path := base + ".keyx"
	for n := 2; ; n++ {
		if _, err := os.Stat(path); err != nil {
			break
		}
		path = fmt.Sprintf("%s-%d.keyx", base, n)
	}
	if err := GenerateKeyFile(path); err != nil {
		p.err, p.note = err.Error(), ""
		return
	}
	p.in[0].SetValue(tildify(path))
	p.in[0].CursorEnd()
	p.err, p.note = "", "New key file written · ⏎ to use it"
}

func (m model) submitKeyFile() (tea.Model, tea.Cmd) {
	p := m.pwc
	path := ""
	if raw := strings.TrimSpace(p.in[0].Value()); raw != "" {
		path = expandPath(raw)
	}
	if path == m.vault.KeyFile() {
		m.closeDlg()
		m.flash("No changes", false)
		return m, nil
	}
	if err := m.vault.ChangeKeyFile(path); err != nil {
		p.err, p.note = err.Error(), ""
		return m, nil
	}
	m.keyfile = path // unlocking after a lock needs the new one
	m.closeDlg()
	if path == "" {
		m.flash("✓ Key file removed", false)
	} else {
		m.flash("✓ Key file set: "+filepath.Base(path), false)
	}
	return m, nil
}

func (m model) viewKeyFile(c *canvas) {
	s, p := m.st, m.pwc
	cw := min(64, m.w-4)
	iw, ch := cw-6, 13
	x, y := (m.w-cw)/2, max((m.h-ch)/2, 0)
	c.put(x, y, 20, s.modal.Width(cw).Height(ch).Render(""), "kf:box")
	ix := x + 3
	c.put(ix, y+1, 21, s.bigTitle.Render("Key file"), "")
	in := p.in[0]
	fitInput(&in, iw-3)
	c.put(ix, y+3, 21, s.labelFocus.Render("Key file path")+"\n"+s.field.Width(iw).Render(in.View()), "kf:0")
	c.put(ix, y+6, 21, s.muted.Render(ansi.Truncate("Leave empty for no key file", iw, "…")), "")
	c.put(ix, y+7, 21, s.muted.Render(ansi.Truncate("Keep a copy: without the key file the database won't open", iw, "…")), "")
	switch {
	case p.err != "":
		c.put(ix, y+9, 21, s.err.Render(ansi.Truncate(p.err, iw, "…")), "")
	case p.note != "":
		c.put(ix, y+9, 21, s.ok.Render(ansi.Truncate(p.note, iw, "…")), "")
	}
	ok := s.btn("Save ⏎")
	gen := s.ghost("Generate", "^g")
	c.put(ix, y+11, 22, ok, "kf:ok")
	c.put(ix+lipgloss.Width(ok)+1, y+11, 22, gen, "kf:gen")
	c.put(ix+lipgloss.Width(ok)+lipgloss.Width(gen)+2, y+11, 22, s.ghost("Cancel", "esc"), "kf:cancel")
}

func (m model) viewPassword(c *canvas) {
	s, p := m.st, m.pwc
	cw := min(56, m.w-4)
	iw, ch := cw-6, 12
	x, y := (m.w-cw)/2, max((m.h-ch)/2, 0)
	c.put(x, y, 20, s.modal.Width(cw).Height(ch).Render(""), "pw:box")
	ix := x + 3
	c.put(ix, y+1, 21, s.bigTitle.Render("Change master password"), "")
	for i, l := range []string{"New password", "Confirm"} {
		lbl := s.label
		if p.focus == i {
			lbl = s.labelFocus
		}
		in := p.in[i]
		fitInput(&in, iw-3)
		c.put(ix, y+3+3*i, 21, lbl.Render(l)+"\n"+s.field.Width(iw).Render(in.View()), "pw:"+strconv.Itoa(i))
	}
	switch {
	case p.err != "":
		c.put(ix, y+9, 21, s.err.Render(ansi.Truncate(p.err, iw, "…")), "")
	case m.vault.keyfile != "":
		c.put(ix, y+9, 21, s.muted.Render(ansi.Truncate("The key file stays the same", iw, "…")), "")
	}
	ok := s.btn("Change ⏎")
	c.put(ix, y+10, 22, ok, "pw:ok")
	c.put(ix+lipgloss.Width(ok)+1, y+10, 22, s.ghost("Cancel", "esc"), "pw:cancel")
}

// ---------- theme picker: live preview, enter keeps it, esc restores the previous ----------

func (m *model) openTheme() {
	m.themeBack, m.modal = m.modal, modalTheme
	m.themeOrig, m.themeCur = m.cfg.Theme, m.themeIndex()
}

func (m *model) previewTheme(i int) {
	m.themeCur = (i + len(themes)) % len(themes)
	m.cfg.Theme = themes[m.themeCur].Name
	m.applyTheme()
}

func (m *model) closeTheme(keep bool) {
	if keep {
		m.saveConfig()
		m.flash("✓ Theme: "+m.cfg.Theme, false)
	} else {
		m.cfg.Theme = m.themeOrig
		m.applyTheme()
	}
	m.modal = m.themeBack
}

func (m model) keyTheme(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k", "shift+tab":
		m.previewTheme(m.themeCur - 1)
	case "down", "j", "tab":
		m.previewTheme(m.themeCur + 1)
	case "enter":
		m.closeTheme(true)
	case "esc":
		m.closeTheme(false)
	}
	return m, nil
}

func (m *model) saveConfig() {
	if err := m.cfg.save(); err != nil {
		m.flash("Could not save settings: "+err.Error(), true)
	}
}

func (m model) themeIndex() int {
	for i, t := range themes {
		if t.Name == m.cfg.Theme {
			return i
		}
	}
	return 0
}

func pathOf(group, title string) string {
	if group == "" {
		return title
	}
	return group + "/" + title
}

func (m model) onHit(h hitMsg) (tea.Model, tea.Cmd) {
	id := h.id
	wheel := h.btn == tea.MouseWheelUp || h.btn == tea.MouseWheelDown
	dir := 1
	if h.btn == tea.MouseWheelUp {
		dir = -1
	}
	if m.delAsk != "" && !wheel { // the delete question: its button deletes, any other click cancels
		if id == "del:yes" && h.btn == tea.MouseLeft {
			m.doDelete()
		} else {
			m.delAsk = ""
		}
		return m, nil
	}
	if m.path == "" && m.br.open {
		if name, arg, _ := strings.Cut(id, ":"); name == "br" {
			return m.hitBrowser(arg, wheel, dir)
		}
		return m, nil // modal: ignore clicks outside
	}
	// while editing (detail pane) or in settings/theme, clicks elsewhere are ignored
	prefix := map[modal]string{modalSettings: "s:", modalTheme: "t:", modalPassword: "pw:", modalKeyFile: "kf:"}[m.modal]
	switch {
	case m.form.active:
		prefix = "f:"
	case m.prompt.active:
		prefix = "p:"
	}
	if prefix != "" && !strings.HasPrefix(id, prefix) {
		if !wheel {
			if m.modal == modalTheme {
				m.closeTheme(false) // click outside the picker = cancel
			}
		}
		return m, nil
	}
	if wheel {
		switch {
		case m.modal == modalTheme:
			m.previewTheme(m.themeCur + dir)
		case m.form.active && m.form.picking:
			m.pickMove(dir)
		case m.form.active && !m.form.gen && !m.form.bigNotes && prefix == "f:":
			m.form.sc.by(3 * dir)
		case prefix != "":
		case id == "list" || strings.HasPrefix(id, "row:"):
			m.move(dir)
		case id == "detail" || id == "reveal" || strings.HasPrefix(id, "copy:"):
			m.dsc.by(3 * dir)
		}
		return m, nil
	}
	if h.btn != tea.MouseLeft {
		return m, nil
	}

	name, arg, _ := strings.Cut(id, ":")
	switch name {
	case "quit":
		return m, m.quit()
	case "u":
		switch arg {
		case "go":
			return m.startUnlock()
		case "ro":
			m.toggleRO()
			return m, m.unlockFocusTo(1)
		case "switch": // back to the start screen to pick another database
			return m, m.switchDB()
		}
		return m, m.unlockFocusTo(0)
	case "st":
		switch arg {
		case "open":
			return m, m.startMode(false)
		case "create":
			return m, m.startMode(true)
		case "go":
			return m.submitStart()
		case "back":
			return m, m.startBack()
		case "browse:0", "browse:1":
			m.openBrowser(int(arg[len(arg)-1] - '0'))
			return m, nil
		}
		i, _ := strconv.Atoi(strings.TrimPrefix(arg, "f:"))
		return m, m.startFocus(i)
	case "search":
		return m, m.focusSearch()
	case "row":
		i, _ := strconv.Atoi(arg)
		if m.searching {
			m.searching = false
			m.search.Blur()
		}
		if i == m.cur {
			m.activate() // second click opens
			return m, nil
		}
		m.cur = i
		m.reveal, m.dsc.off, m.dfocus = false, 0, false
		m.clampScroll()
	case "crumb":
		m.openFolder(arg, "")
	case "open":
		m.activate()
	case "theme":
		m.openTheme()
	case "back":
		m.detail = false
	case "copy":
		return m, m.copyField(arg)
	case "reveal":
		m.reveal = !m.reveal
	case "edit", "new", "folder", "rename", "totp", "delete", "move":
		if m.blockedRO() {
			return m, nil
		}
		switch name {
		case "move":
			m.openMove()
		case "delete":
			m.askDelete()
		case "edit", "totp":
			if it, ok := m.selected(); ok {
				focus := sTitle
				if name == "totp" {
					focus = sSecret
				}
				return m, m.openForm(false, it, focus)
			}
		case "new":
			return m, m.openForm(true, Item{}, sTitle)
		case "folder":
			return m, m.openPrompt(false)
		case "rename":
			return m, m.openPrompt(true)
		}
	case "settings":
		m.modal, m.setCur = modalSettings, 0
	case "lock":
		return m, m.lock("Locked")
	case "f":
		if arg != "pane" {
			return m.hitForm(arg)
		}
	case "s":
		switch arg {
		case "close":
			m.modal = modalNone
		case "theme":
			m.setCur = 0
			m.openTheme()
		case "round":
			m.setCur = 1
			m.settingsAdjust(0)
		case "pw":
			m.setCur = 4
			return m, m.openPassword()
		case "kf":
			m.setCur = 5
			return m, m.openKeyFile()
		case "clear-", "clear+", "lock-", "lock+":
			m.setCur = 2
			if arg[0] == 'l' {
				m.setCur = 3
			}
			d := 1
			if strings.HasSuffix(arg, "-") {
				d = -1
			}
			m.settingsAdjust(d)
		default: // row:i selects; clicking the selected theme row opens the picker
			if i, err := strconv.Atoi(strings.TrimPrefix(arg, "row:")); err == nil {
				again := i == m.setCur
				m.setCur = i
				switch {
				case again && i == 0:
					m.openTheme()
				case again && i == 4:
					return m, m.openPassword()
				case again && i == 5:
					return m, m.openKeyFile()
				}
			}
		}
	case "t":
		switch arg {
		case "apply":
			m.closeTheme(true)
		case "cancel":
			m.closeTheme(false)
		default: // click previews, clicking the previewed theme keeps it
			if i, err := strconv.Atoi(arg); err == nil {
				if i == m.themeCur {
					m.closeTheme(true)
				} else {
					m.previewTheme(i)
				}
			}
		}
	case "pw":
		switch arg {
		case "ok":
			return m.submitPassword()
		case "cancel":
			m.closeDlg()
		case "0", "1":
			return m, m.pwFocus(int(arg[0] - '0'))
		}
	case "kf":
		switch arg {
		case "ok":
			return m.submitKeyFile()
		case "gen":
			m.genKeyFile()
		case "cancel":
			m.closeDlg()
		case "0":
			return m, m.pwc.in[0].Focus()
		}
	case "p":
		switch arg {
		case "ok":
			return m.submitPrompt()
		case "cancel":
			m.prompt.active, m.detail = false, false
		case "pane":
		default:
			return m, m.prompt.in.Focus()
		}
	}
	return m, nil
}

// ---------- actions ----------

// blockedRO refuses an editing action on a read-only vault, with a note why.
func (m *model) blockedRO() bool {
	if m.vault != nil && m.vault.ReadOnly {
		m.flash("Read-only: reopen without read-only to make changes", true)
		return true
	}
	return false
}

func (m *model) focusSearch() tea.Cmd {
	m.searching = true
	m.detail, m.dfocus = false, false
	return m.search.Focus()
}

// inDetail: arrow keys go to the detail pane (focused with →, or open on a narrow screen).
func (m model) inDetail() bool { return m.dfocus && !m.narrow() || m.narrow() && m.detail }

func (m *model) move(d int) {
	if len(m.rows) == 0 {
		return
	}
	m.cur = min(max(m.cur+d, 0), len(m.rows)-1)
	m.reveal, m.dsc.off, m.dfocus = false, 0, false
	m.clampScroll()
}

func (m *model) clampScroll() {
	rows := max(m.pageRows(), 1)
	if m.cur < m.off {
		m.off = m.cur
	}
	if m.cur >= m.off+rows {
		m.off = m.cur - rows + 1
	}
	m.off = max(min(m.off, len(m.rows)-rows), 0)
}

// selected is the entry under the cursor (false on folder rows).
func (m model) selected() (Item, bool) {
	r, ok := m.selectedRow()
	if !ok || r.kind != rowEntry {
		return Item{}, false
	}
	return m.vault.Items[r.i], true
}

func (m *model) copyField(k string) tea.Cmd {
	it, ok := m.selected()
	if !ok {
		return nil
	}
	var label, val string
	if key, ok := strings.CutPrefix(k, "attr:"); ok {
		k, label, val = "", key, it.Get(key)
	}
	switch k {
	case "c", "pass":
		label, val = "Password", it.Get("Password")
	case "u", "user":
		label, val = "Username", it.Get("UserName")
	case "o", "url":
		label, val = "URL", it.Get("URL")
	case "t", "totp":
		o, has, err := it.TOTP(time.Now())
		if !has || err != nil {
			m.flash("No TOTP configured for this entry", true)
			return nil
		}
		label, val = "TOTP", o.Code
	}
	if val == "" {
		m.flash(label+" is empty", true)
		return nil
	}
	var cmd tea.Cmd
	m.clip, m.clipUntil, m.clipOSC = val, m.now.Add(time.Duration(m.cfg.ClearSeconds)*time.Second), false
	m.toast, m.toastErr = label+" copied", false
	if err := clipWrite(val); err != nil {
		m.clipOSC = true // no local clipboard (SSH, headless): terminal clipboard via OSC52
		cmd = tea.SetClipboard(val)
	}
	return cmd
}

func (m *model) clearClip() tea.Cmd {
	s, osc := m.clip, m.clipOSC
	m.clip = ""
	if osc {
		return tea.SetClipboard("")
	}
	return func() tea.Msg { clipClearIf(s); return nil }
}

func (m *model) flash(s string, isErr bool) {
	m.toast, m.toastErr, m.toastUntil = s, isErr, m.now.Add(4*time.Second)
}

func (m *model) lock(reason string) tea.Cmd {
	var cmd tea.Cmd
	if m.clip != "" {
		cmd = m.clearClip()
	}
	m.vault, m.rows, m.modal, m.detail, m.reveal, m.delAsk = nil, nil, modalNone, false, false, ""
	m.form, m.prompt, m.pwc = &form{}, prompt{}, nil
	m.search.SetValue("")
	m.searching = false
	m.unlockErr = reason
	debug.FreeOSMemory() // GC + return pages: drop decrypted values sooner (best effort)
	m.unlockFocus = 0
	return tea.Batch(cmd, m.pw.Focus())
}

func (m *model) quit() tea.Cmd {
	if m.clip != "" {
		if m.clipOSC {
			return tea.Sequence(tea.SetClipboard(""), tea.Quit)
		}
		clipClearIf(m.clip)
	}
	return tea.Quit
}

// ---------- layout ----------

func (m model) narrow() bool { return m.w < 84 }

// listW is the list's width in the two-pane layout.
func (m model) listW() int {
	if m.cfg.ListFrac == 0 {
		return max((m.w-2)*2/5, 30)
	}
	return m.clampList(int(m.cfg.ListFrac*float64(m.w-2) + 0.5))
}

// clampList keeps both panes usable: the list at least 20 wide, the pane at least 40.
func (m model) clampList(lw int) int { return min(max(lw, 20), m.w-2-41) }

// onSplit: is (x, y) on the divider (list's right border, the gap, the pane's left border)?
func (m model) onSplit(x, y int) bool {
	lw := m.listW()
	return m.vault != nil && m.modal == modalNone && !m.narrow() && x >= lw && x <= lw+2 && y >= 2 && y < 2+m.bodyH()
}

func (m model) bodyH() int { return max(m.h-3, 6) }

// pageRows is how many list rows fit in the list pane (borders, search, path bar).
func (m model) pageRows() int { return max(m.bodyH()-4, 1) }

type canvas struct{ ls []*lipgloss.Layer }

func (c *canvas) put(x, y, z int, s, id string) {
	l := lipgloss.NewLayer(s).X(x).Y(y).Z(z)
	if id != "" {
		l.ID(id)
	}
	c.ls = append(c.ls, l)
}

func (m model) View() tea.View {
	var v tea.View
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "kp"
	th := m.st.theme
	v.BackgroundColor, v.ForegroundColor = col(th.Bg), col(th.Fg)
	if m.w == 0 {
		return v
	}

	c := &canvas{}
	c.put(0, 0, 0, lipgloss.NewStyle().Width(m.w).Height(m.h).Render(""), "")
	if m.path == "" {
		m.viewStart(c)
		if m.br.open {
			m.viewBrowser(c)
		}
	} else if m.vault == nil {
		m.viewUnlock(c)
	} else {
		if m.modal == modalSettings || m.modal == modalPassword || m.modal == modalKeyFile || m.modal == modalTheme && m.themeBack == modalSettings {
			m.viewSettings(c) // its own screen, not a popup
		} else {
			m.viewMain(c)
		}
		switch m.modal {
		case modalTheme:
			m.viewTheme(c)
		case modalPassword:
			m.viewPassword(c)
		case modalKeyFile:
			m.viewKeyFile(c)
		}
	}
	comp := lipgloss.NewCompositor(c.ls...)
	v.Content = comp.Render()
	v.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
		mm := msg.Mouse()
		switch msg.(type) {
		case tea.MouseClickMsg:
			if mm.Button == tea.MouseLeft && m.onSplit(mm.X, mm.Y) {
				return func() tea.Msg { return splitMsg{x: mm.X} }
			}
		case tea.MouseMotionMsg:
			if m.drag {
				return func() tea.Msg { return splitMsg{x: mm.X} }
			}
			return nil
		case tea.MouseReleaseMsg:
			if m.drag {
				return func() tea.Msg { return splitMsg{x: mm.X, done: true} }
			}
			return nil
		case tea.MouseWheelMsg:
		default:
			return nil
		}
		id := comp.Hit(mm.X, mm.Y).ID()
		if id == "" {
			return nil
		}
		return func() tea.Msg { return hitMsg{id, mm.Button} }
	}
	return v
}

// authCard is the box shared by the start and unlock screens, the same size in
// every mode so moving between them doesn't jump. 20 rows fit the start screen's
// create mode with room to spare; compact (short terminal) drops the blank lines.
func (m model) authCard() (x, y, w, h int, compact bool) {
	w, h = min(68, m.w-2), 20
	if compact = h > m.h; compact {
		h = 13 // unlock card with a key file line
	}
	return (m.w - w) / 2, max((m.h-h)/2, 0), w, h, compact
}

func (m model) viewUnlock(c *canvas) {
	s := m.st
	x, y, cw, ch, compact := m.authCard()
	iw := cw - 6
	fitInput(&m.pw, iw-4)

	pwLabel, boxBorder := s.label, col(s.theme.Border)
	if m.unlockFocus == 0 {
		pwLabel, boxBorder = s.labelFocus, col(s.theme.Accent)
	}
	input := s.inputBox.BorderForeground(boxBorder).Width(iw).Render(m.pw.View())

	// read-only switch: its own row, selectable with tab
	knob, label := s.muted.Render("○"), s.row.Render("Read-only")
	if m.readOnly {
		knob = s.accent.Render("●")
	}
	bar := "  "
	if m.unlockFocus == 1 {
		bar, label = s.bar.Render("▌")+" ", s.rowSel.Render("Read-only")
	}
	roRow := bar + knob + " " + label + s.muted.Render("  ^r")
	if m.readOnly {
		roRow += s.muted.Render("  · nothing will be saved")
	}

	status := "" // keys sit on the buttons; this line is for progress and errors
	switch {
	case m.unlocking:
		status = s.accent.Render(m.spin.View() + " Unlocking…")
	case strings.HasPrefix(m.unlockErr, "Locked"):
		status = s.muted.Render(m.unlockErr + " · enter password to continue")
	case m.unlockErr != "":
		status = s.err.Render(m.unlockErr)
	}
	lines := []string{
		s.logo.Render(" kp ") + s.muted.Render("  KeePass vault"),
		"",
		s.title.Render(ansi.Truncate(filepath.Base(m.path), iw, "…")),
		s.muted.Render(ansi.Truncate(tildify(filepath.Dir(m.path)), iw, "…")),
		"",
		pwLabel.Render("Master password"),
		input,
		ansi.Truncate(roRow, iw, "…"),
	}
	if m.keyfile != "" {
		lines = append(lines, s.muted.Render("Key file  ")+ansi.Truncate(filepath.Base(m.keyfile), iw-10, "…"))
	}
	lines = append(lines, "", ansi.Truncate(status, iw, "…"), "")
	if compact { // short screen: drop the spacer lines
		lines = slices.DeleteFunc(lines, func(l string) bool { return l == "" })
	}
	pwRow := slices.Index(lines, input)
	body := strings.Join(lines, "\n")
	bh := ch - 2 // button sits on the card's last inner row
	c.put(x, y, 1, s.card.Width(cw).Height(ch).Render(""), "")
	c.put(x+3, y+1, 2, body, "")
	// clickable pieces
	c.put(x+3, y+1+pwRow, 3, input, "u:pw")
	c.put(x+3, y+1+pwRow+3, 3, lipgloss.NewStyle().Width(iw).Render(ansi.Truncate(roRow, iw, "…")), "u:ro")
	btn := s.btn("Unlock ⏎")
	c.put(x+3, y+bh, 3, btn, "u:go")
	quit := s.ghost("Quit", "^c")
	c.put(x+3+lipgloss.Width(btn)+2, y+bh, 3, quit, "quit")
	for _, l := range []string{"Other database", "Other"} { // shorter label on narrow screens
		if sw := s.ghost(l, "esc"); lipgloss.Width(btn)+lipgloss.Width(quit)+lipgloss.Width(sw)+6 <= iw {
			c.put(x+3+iw-lipgloss.Width(sw), y+bh, 3, sw, "u:switch")
			break
		}
	}
}

func (m model) viewStart(c *canvas) {
	s := m.st
	st := m.start
	x, y, cw, ch, compact := m.authCard()
	iw := cw - 6
	fields := st.fields()
	gap := 1 // blank lines between blocks, dropped on short screens
	if compact {
		gap = 0
	}
	c.put(x, y, 1, s.card.Width(cw).Height(ch).Render(""), "")
	ix, cy := x+3, y+1
	c.put(ix, cy, 2, s.logo.Render(" kp ")+s.muted.Render("  KeePass vault"), "")
	cy += 1 + gap

	// segmented control: Open existing | Create new
	tab := func(label string, on bool) string {
		if on {
			return s.btn(label)
		}
		return s.chip.Padding(0, 2).Render(label)
	}
	open, create := tab("Open existing  ^o", !st.create), tab("Create new  ^n", st.create)
	if lipgloss.Width(open)+lipgloss.Width(create)+1 > iw {
		open, create = tab("Open", !st.create), tab("Create", st.create)
	}
	c.put(ix, cy, 3, open, "st:open")
	c.put(ix+lipgloss.Width(open)+1, cy, 3, create, "st:create")
	cy += 1 + gap

	for fi, i := range fields {
		lbl := s.label
		if fi == st.focus {
			lbl = s.labelFocus
		}
		fw := iw
		if i <= 1 { // path fields get a Browse button
			b := s.keyChip("^f", "Browse")
			fw -= lipgloss.Width(b) + 1
			c.put(ix+fw+1, cy+1, 4, b, "st:browse:"+strconv.Itoa(i))
		}
		in := st.in[i]
		fitInput(&in, fw-3)
		c.put(ix, cy, 3, lbl.Render(startLabels[i])+"\n"+s.field.Width(fw).Render(in.View()), "st:f:"+strconv.Itoa(fi))
		cy += 2 + gap
	}

	status := s.muted.Render("tab next field")
	switch {
	case st.busy:
		status = s.accent.Render(m.spin.View() + " Creating database…")
	case st.err != "":
		status = s.err.Render(ansi.Truncate(st.err, iw, "…"))
	}
	cy = y + ch - 3 - gap // status and button stay at the bottom in both modes
	c.put(ix, cy, 2, status, "")
	cy += 1 + gap
	label := "Continue ⏎"
	if st.create {
		label = "Create ⏎"
	}
	btn := s.btn(label)
	c.put(ix, cy, 3, btn, "st:go")
	if m.back != "" { // esc returns to the database we came from; ^c quits
		back := s.ghost("Back", "esc")
		c.put(ix+lipgloss.Width(btn)+2, cy, 3, back, "st:back")
		c.put(ix+lipgloss.Width(btn)+lipgloss.Width(back)+5, cy, 3, s.ghost("Quit", "^c"), "quit")
		return
	}
	c.put(ix+lipgloss.Width(btn)+2, cy, 3, s.ghost("Quit", "esc"), "quit")
}

func (m model) viewMain(c *canvas) {
	s := m.st
	// header
	x := m.w - 1
	chips := []struct{ id, key, label string }{{"lock", "L", "Lock"}, {"settings", "s", "Settings"}, {"folder", "F", "Folder"}, {"new", "n", "New"}}
	if m.vault.ReadOnly {
		chips = chips[:2] // nothing to create in read-only mode
	}
	full := 0
	for _, ch := range chips {
		full += lipgloss.Width(s.keyChip(ch.key, ch.label)) + 2
	}
	compact := full > m.w-20 // narrow: just the keys
	for _, ch := range chips {
		r := s.keyChip(ch.key, ch.label)
		if compact {
			r = s.pill(s.ghostKey.Render(ch.key))
		}
		x -= lipgloss.Width(r)
		c.put(x, 0, 2, r, ch.id)
		x -= 2
	}
	left := s.logo.Render(" kp ") + "  " + s.title.Render(m.vault.Name())
	if m.vault.ReadOnly {
		left += "  " + s.badge.Render(" READ-ONLY ")
	}
	c.put(1, 0, 1, ansi.Truncate(left, max(x-2, 4), "…"), "")

	top, bh := 2, m.bodyH()
	switch {
	case !m.narrow():
		lw := m.listW()
		m.viewList(c, 1, top, lw, bh)
		m.viewPane(c, 1+lw+1, top, m.w-2-lw-1, bh)
		if m.drag {
			c.put(1+lw, top, 5, m.st.accent.Render(strings.TrimSuffix(strings.Repeat("┃\n", bh), "\n")), "")
		}
	case m.detail || m.form.active || m.prompt.active:
		m.viewPane(c, 1, top, m.w-2, bh)
	default:
		m.viewList(c, 1, top, m.w-2, bh)
	}
	m.viewFooter(c)
}

// viewPane is the right-hand pane: the entry, or whatever is being edited.
func (m model) viewPane(c *canvas, x, y, w, h int) {
	switch {
	case m.form.active && m.form.picking:
		m.viewPicker(c, x, y, w, h)
	case m.form.active && m.form.gen:
		m.viewGen(c, x, y, w, h)
	case m.form.active && m.form.bigNotes:
		m.viewNotesBig(c, x, y, w, h)
	case m.form.active:
		m.viewEditor(c, x, y, w, h)
	case m.prompt.active:
		m.viewFolderEdit(c, x, y, w, h)
	default:
		m.viewDetail(c, x, y, w, h)
	}
}

func (m model) viewList(c *canvas, x, y, w, h int) {
	s := m.st
	focused := m.modal == modalNone && !m.form.active && !m.prompt.active && !m.dfocus
	c.put(x, y, 1, s.pane(focused).Width(w).Height(h).Render(""), "list")
	iw := w - 4
	ix := x + 2
	searching := m.search.Value() != ""

	// search line
	count := ""
	if searching {
		count = s.muted.Render(fmt.Sprintf("%d/%d", len(m.rows), len(m.vault.Items)))
	}
	fitInput(&m.search, max(iw-lipgloss.Width(count)-4, 4))
	icon := s.muted.Render("/ ")
	if m.searching {
		icon = s.accent.Render("/ ")
	}
	sv := icon + m.search.View()
	sv = lipgloss.NewStyle().Width(iw-lipgloss.Width(count)).Render(sv) + count
	c.put(ix, y+1, 2, sv, "search")
	m.viewCrumbs(c, ix, y+2, iw, searching)

	rows := m.pageRows()
	contents := 0
	for r := 0; r < rows && m.off+r < len(m.rows); r++ {
		i := m.off + r
		rw := m.rows[i]
		titleSt, bar := s.row, "  "
		if i == m.cur {
			titleSt, bar = s.rowSel, s.bar.Render("▌")+" "
		}
		// one line per row: just the name (folders end in /)
		var title string
		switch rw.kind {
		case rowUp:
			title = s.accent2.Render("‹ ") + titleSt.Render("Back")
		case rowFolder:
			title = titleSt.Render(ansi.Truncate(m.vault.Folders[rw.i].Name(), iw-6, "…")) + s.accent2.Render("/")
			contents++
		default:
			t := m.vault.Items[rw.i].Title()
			if t == "" {
				t = "(untitled)"
			}
			title = titleSt.Render(ansi.Truncate(t, iw-6, "…"))
			contents++
		}
		c.put(ix, y+3+r, 2, bar+lipgloss.NewStyle().Width(iw-2).Render(title), "row:"+strconv.Itoa(i))
	}
	if contents == 0 && m.off == 0 {
		msg := "Empty folder · n new entry · F new folder"
		switch {
		case searching:
			msg = "No matches"
		case m.folder == "":
			msg = "No entries yet · n new entry · F new folder"
		}
		c.put(ix, y+3+len(m.rows)+1, 2, s.muted.Width(iw).Align(lipgloss.Center).Render(msg), "")
	}
	if len(m.rows) > rows { // scroll hint
		pct := fmt.Sprintf(" %d%% ", 100*(m.off+rows)/len(m.rows))
		c.put(x+w-2-lipgloss.Width(pct), y+h-1, 2, s.muted.Render(pct), "")
	}
}

// viewCrumbs draws "Root / Work / Dev ────" on the rule line; each part is clickable.
func (m model) viewCrumbs(c *canvas, x, y, w int, searching bool) {
	s := m.st
	type crumb struct{ label, path string }
	crumbs := []crumb{{"Root", ""}}
	if searching {
		crumbs = []crumb{{"All folders", ""}}
	} else if m.folder != "" {
		parts := strings.Split(m.folder, "/")
		for i, p := range parts {
			crumbs = append(crumbs, crumb{p, strings.Join(parts[:i+1], "/")})
		}
	}
	width := func() int {
		n := 0
		for _, cr := range crumbs {
			n += lipgloss.Width(cr.label) + 3
		}
		return n
	}
	for width() > w-4 && len(crumbs) > 2 { // drop middle parts, keep Root and the tail
		crumbs = append(crumbs[:1], crumbs[2:]...)
		crumbs[1].label = "… " + crumbs[1].label
	}
	cx := x
	for i, cr := range crumbs {
		if i > 0 {
			c.put(cx, y, 2, s.rule.Render(" / "), "")
			cx += 3
		}
		st := s.muted
		if i == len(crumbs)-1 {
			st = s.accent.Bold(true)
		}
		label := st.Render(ansi.Truncate(cr.label, max(w-(cx-x)-2, 4), "…"))
		id := ""
		if !searching {
			id = "crumb:" + cr.path
		}
		c.put(cx, y, 2, label, id)
		cx += lipgloss.Width(label)
	}
	if rest := w - (cx - x) - 1; rest > 0 {
		c.put(cx+1, y, 2, s.rule.Render(strings.Repeat("─", rest)), "")
	}
}

func (m model) viewDetail(c *canvas, x, y, w, h int) {
	s := m.st
	c.put(x, y, 1, s.pane(m.dfocus && m.modal == modalNone).Width(w).Height(h).Render(""), "detail")
	iw, ix := w-4, x+2
	m.dsc.max = 0 // set below if an entry overflows
	if r, ok := m.selectedRow(); ok && r.kind != rowEntry {
		m.viewFolderDetail(c, ix, y, iw, h, r)
		return
	}
	it, ok := m.selected()
	if !ok {
		c.put(ix, y+2, 2, s.muted.Width(iw).Align(lipgloss.Center).Render("Nothing selected"), "")
		return
	}
	cy := y + 1
	bottom := y + h - 2 // action row
	step := 2           // blank line between fields, dropped on short panes
	if h < 20 {
		step = 1
	}
	if m.narrow() {
		c.put(ix, cy, 2, s.chip.Render("← Back"), "back")
		cy += step
	}
	c.put(ix, cy, 2, s.bigTitle.Render(ansi.Truncate(it.Title(), iw, "…")), "")
	cy += step // folder is already in the breadcrumb

	// everything below the title scrolls: rows are queued at their content row
	// (vy), then drawn once the total height, and so the offset's limit, is known
	top, lim := cy, bottom-1 // keep a blank row above the actions
	vy := 0
	type line struct {
		vy   int
		draw func(sy int)
	}
	var lines []line
	add := func(f func(sy int)) { lines = append(lines, line{vy, f}) }

	lw := min(11, max(iw/4, 10)) // fits "Username" / "Password"
	field := func(label, val string, chips ...[3]string) {
		chipW := 0
		var rendered []string
		for _, ch := range chips {
			r := s.keyChip(ch[0], ch[1])
			rendered = append(rendered, r)
			chipW += lipgloss.Width(r) + 1
		}
		add(func(sy int) {
			c.put(ix, sy, 2, s.label.Render(ansi.Truncate(label, lw-1, "")), "")
			c.put(ix+lw, sy, 2, ansi.Truncate(val, max(iw-lw-chipW-1, 4), "…"), "")
			cx := ix + iw
			for i := len(chips) - 1; i >= 0; i-- {
				cx -= lipgloss.Width(rendered[i])
				c.put(cx, sy, 3, rendered[i], chips[i][2])
				cx--
			}
		})
		vy += step
	}
	field("Username", s.value.Render(it.Get("UserName")), [3]string{"u", "copy", "copy:user"})
	pw := it.Get("Password")
	shown := s.muted.Render(strings.Repeat("•", min(max(len([]rune(pw)), 8), 16)))
	revealLabel := "show"
	if m.reveal {
		shown, revealLabel = s.value.Render(pw), "hide"
	}
	if pw == "" {
		shown = s.muted.Render("—")
	}
	field("Password", shown, [3]string{"space", revealLabel, "reveal"}, [3]string{"c", "copy", "copy:pass"})
	if u := it.Get("URL"); u != "" {
		field("URL", s.link.Render(u), [3]string{"o", "copy", "copy:url"})
	}
	if o, has, err := it.TOTP(m.now); has {
		val := s.err.Render("invalid TOTP settings")
		if err == nil {
			half, bar := len(o.Code)/2, 10
			filled := bar * o.Left / o.Period
			cs := s.accent
			if o.Left <= 5 {
				cs = s.err
			}
			val = s.totp.Render(o.Code[:half]+" "+o.Code[half:]) + "  " +
				cs.Render(strings.Repeat("━", filled)) + s.rule.Render(strings.Repeat("━", bar-filled)) +
				s.muted.Render(fmt.Sprintf(" %ds", o.Left))
		}
		field("TOTP", val, [3]string{"t", "copy", "copy:totp"})
	}
	if tags := it.E.Tags; tags != "" {
		field("Tags", s.accent2.Render(tags))
	}
	if attrs := it.Attrs(); len(attrs) > 0 {
		for i, a := range attrs {
			val := s.value.Render(strings.Join(strings.Fields(a.Value), " ")) // one line
			if a.Protected && !m.reveal {
				val = s.muted.Render("••••••••")
			}
			k := "" // 1-9 copy the first nine; the rest by click
			if i < 9 {
				k = strconv.Itoa(i + 1)
			}
			field(a.Key, val, [3]string{k, "copy", "copy:attr:" + a.Key})
		}
	}

	if notes := strings.TrimSpace(it.Get("Notes")); notes != "" {
		add(func(sy int) { c.put(ix, sy, 2, s.label.Render("Notes"), "") })
		vy++
		for _, l := range strings.Split(lipgloss.NewStyle().Width(iw).Render(notes), "\n") {
			add(func(sy int) { c.put(ix, sy, 2, s.value.Render(l), "") })
			vy++
		}
	}
	end := 0
	if len(lines) > 0 {
		end = lines[len(lines)-1].vy + 1
	}
	room := max(lim-top, 1)
	m.dsc.max = max(end-room, 0)
	m.dsc.off = min(m.dsc.off, m.dsc.max) // a resize can shrink the limit
	for _, l := range lines {
		if sy := top + l.vy - m.dsc.off; sy >= top && sy < lim {
			l.draw(sy)
		}
	}
	if m.dsc.max > 0 { // scroll hint, like the list's
		pct := fmt.Sprintf(" %d%% ", 100*(m.dsc.off+room)/end)
		c.put(x+w-2-lipgloss.Width(pct), y+h-1, 2, s.muted.Render(pct), "")
	}
	if m.delAsk != "" {
		m.viewDelAsk(c, ix, bottom, iw)
		return
	}
	used := 0 // width taken by the buttons, so the date never overlaps them
	if !m.vault.ReadOnly {
		label := "Set up TOTP"
		if _, has, _ := it.OTPSettings(); has {
			label = "TOTP settings"
		}
		used = m.actions(c, ix, bottom, iw, [2]string{s.keyChip("e", "Edit"), "edit"},
			[2]string{s.keyChip("m", moveLabel(it.Trashed)), "move"}, [2]string{s.keyChip("d", "Delete"), "delete"},
			[2]string{s.chip.Render(label), "totp"})
	}
	if t := it.E.Times.LastModificationTime; t != nil {
		mod := s.muted.Render("Modified " + t.Time.Local().Format("2 Jan 2006 15:04"))
		if used+2+lipgloss.Width(mod) <= iw {
			c.put(ix+iw-lipgloss.Width(mod), bottom, 2, mod, "")
		}
	}
}

func (m model) viewFolderDetail(c *canvas, ix, y, iw, h int, r row) {
	s := m.st
	f := m.targetFolder(r)
	c.put(ix, y+1, 2, s.bigTitle.Render(ansi.Truncate(f.Name(), iw-2, "…"))+s.accent2.Render("/"), "")
	c.put(ix, y+2, 2, s.muted.Render(ansi.Truncate(displayPath(f.Path), iw, "…")), "")
	c.put(ix, y+4, 2, s.label.Width(11).Render("Contains")+s.value.Render(m.folderCounts(f.Path)), "")
	if notes := strings.TrimSpace(f.G.Notes); notes != "" {
		c.put(ix, y+6, 2, s.muted.Render(ansi.Truncate(strings.ReplaceAll(notes, "\n", " "), iw, "…")), "")
	}
	isBin := r.kind == rowFolder && m.vault.IsBin(f.G)
	if f.Trashed && r.kind == rowFolder {
		note := "In the recycle bin · deleting here is permanent"
		if isBin {
			note = "Deleted items wait here · delete them here to remove them for good"
		}
		c.put(ix, y+5, 2, s.muted.Render(ansi.Truncate(note, iw, "…")), "")
	}
	bottom := y + h - 2
	if m.delAsk != "" {
		m.viewDelAsk(c, ix, bottom, iw)
		return
	}
	acts := [][2]string{{s.keyChip("⏎", "Open"), "open"}}
	if r.kind == rowFolder && !m.vault.ReadOnly {
		acts = append(acts, [2]string{s.keyChip("r", "Rename"), "rename"})
		if !isBin { // the bin stays put
			acts = append(acts, [2]string{s.keyChip("m", moveLabel(f.Trashed)), "move"}, [2]string{s.keyChip("d", "Delete"), "delete"})
		}
	}
	m.actions(c, ix, bottom, iw, acts...)
}

// moveLabel: moving something out of the recycle bin is restoring it.
func moveLabel(trashed bool) string {
	if trashed {
		return "Restore"
	}
	return "Move"
}

// actions lays out [rendered, id] buttons left to right while they fit; returns the width used.
func (m model) actions(c *canvas, x, y, w int, btns ...[2]string) int {
	used := 0
	for _, b := range btns {
		bw := lipgloss.Width(b[0])
		if used > 0 && used+2+bw > w {
			break
		}
		if used > 0 {
			used += 2
		}
		c.put(x+used, y, 3, b[0], b[1])
		used += bw
	}
	return used
}

// viewDelAsk replaces the pane's action row with the delete question.
func (m model) viewDelAsk(c *canvas, x, y, w int) {
	s := m.st
	c.put(x, y-1, 2, s.err.Render(ansi.Truncate(m.delAsk, w, "…")), "")
	del := s.btn("Delete ⏎")
	c.put(x, y, 3, del, "del:yes")
	c.put(x+lipgloss.Width(del)+1, y, 3, s.ghost("Cancel", "esc"), "del:no")
}

func (m model) viewFooter(c *canvas) {
	s := m.st
	var left string
	switch {
	case m.clip != "":
		secs := int(m.clipUntil.Sub(m.now).Seconds() + 0.999)
		left = s.ok.Render("✓ "+m.toast) + s.muted.Render(fmt.Sprintf(" · clears in %ds", max(secs, 0)))
	case m.toast != "" && m.now.Before(m.toastUntil):
		if m.toastErr {
			left = s.err.Render(m.toast)
		} else {
			left = s.ok.Render(m.toast)
		}
	}
	hints := "↑↓ move  ⏎ open  esc back  / search  q quit" // actions are buttons in the header / detail pane
	switch {
	case m.delAsk != "":
		hints = "y ⏎ delete  any other key cancels"
	case m.modal == modalSettings:
		hints = "↑↓ move  ←→ adjust  ⏎ change  esc back"
	case m.modal == modalPassword:
		hints = "tab next  ⏎ change  esc cancel"
	case m.modal == modalKeyFile:
		hints = "⏎ save  ^g generate  esc cancel"
	case m.form.active && m.form.picking:
		hints = "↑↓ move  ⏎ choose  esc back"
	case m.form.active && m.form.confirm != "":
		hints = "⏎ save  esc back to editing"
	case m.form.active && m.form.gen:
		hints = "↑↓ move  ←→ space change  r new  ⏎ use  esc back"
	case m.form.active && m.form.focus == sFolder:
		hints = "tab next  space browse  ⏎ save  esc cancel"
	case m.form.active && m.form.bigNotes:
		hints = "^o collapse  ^s save  esc back to form"
	case m.form.active && m.form.focus == sNotes: // ⏎ is a newline here
		hints = "tab next  ^o expand  ^s save  esc cancel"
	case m.form.active && m.form.focus == sAddAttr:
		hints = "⏎ add attribute  tab next  ^s save  esc cancel"
	case m.form.active && m.form.focus >= sAttr0:
		hints = "tab next  ^p protect  ^d remove  ^r reveal  ⏎ save  esc cancel"
	case m.form.active:
		hints = "tab next  ←→ change  ⏎ save  esc cancel"
	case m.prompt.active:
		hints = "⏎ save  esc cancel"
	case m.inDetail():
		hints = "↑↓ scroll  ← back  esc back  q quit"
	}
	if m.searching {
		hints = "type to filter  ↑↓ move  enter done  esc clear"
	}
	room := m.w - 2 - lipgloss.Width(left) - 2
	if room > 10 {
		h := s.muted.Render(ansi.Truncate(hints, room, "…"))
		c.put(m.w-1-lipgloss.Width(h), m.h-1, 1, h, "")
	}
	c.put(1, m.h-1, 1, left, "")
}

// viewSettings is a full screen: header with a way back, sections in a pane.
// It adapts to the terminal: narrower label column on small widths, no spacer
// lines on short screens, and scrolling (selected row kept visible) as a last resort.
func (m model) viewSettings(c *canvas) {
	s := m.st
	head := s.logo.Render(" kp ") + "  " + s.title.Render(m.vault.Name()) + s.muted.Render("  ›  ") + s.accent.Bold(true).Render("Settings")
	back := s.keyChip("esc", "Back")
	c.put(1, 0, 1, ansi.Truncate(head, max(m.w-lipgloss.Width(back)-4, 4), "…"), "")
	c.put(m.w-1-lipgloss.Width(back), 0, 2, back, "s:close")

	top, bh := 2, m.bodyH()
	c.put(1, top, 1, s.pane(true).Width(m.w-2).Height(bh).Render(""), "")
	cw := min(76, m.w-6)
	ix := (m.w - cw) / 2
	lw := min(24, max(cw/3, 10)) // label column

	type item struct {
		sel  int // settings row (-1: not selectable)
		gap  bool
		draw func(y int)
	}
	var items []item
	section := func(name string) {
		items = append(items, item{-1, true, nil}, item{-1, false, func(y int) {
			h := s.accent2.Bold(true).Render(name) + " "
			c.put(ix, y, 2, h+s.rule.Render(strings.Repeat("─", max(cw-lipgloss.Width(h), 0))), "")
		}})
	}
	rowLabel := func(y, i int, label string) {
		st, bar := s.row, "  "
		if m.setCur == i {
			st, bar = s.rowSel, s.bar.Render("▌")+" "
		}
		// selectable rows use the space up to their controls, not the info column
		c.put(ix, y, 2, lipgloss.NewStyle().Width(cw).Render(bar+st.Render(ansi.Truncate(label, max(cw-18, 6), "…"))), "s:row:"+strconv.Itoa(i))
	}
	right := func(y int, parts ...[2]string) { // [rendered, id] laid out right-aligned
		x := ix + cw
		for i := len(parts) - 1; i >= 0; i-- {
			x -= lipgloss.Width(parts[i][0])
			c.put(x, y, 3, parts[i][0], parts[i][1])
			x--
		}
	}
	info := func(label, val string) {
		items = append(items, item{-1, false, func(y int) {
			c.put(ix, y, 2, "  "+s.label.Width(lw-2).Render(ansi.Truncate(label, lw-3, ""))+s.value.Render(ansi.Truncate(val, cw-lw, "…")), "")
		}})
	}

	section("Appearance")
	items = append(items, item{0, false, func(y int) {
		rowLabel(y, 0, "Theme")
		t := themeByName(m.cfg.Theme)
		sw := ""
		for _, hex := range []string{t.Accent, t.Accent2, t.Ok, t.Err} {
			sw += lipgloss.NewStyle().Foreground(col(hex)).Render("■")
		}
		name := ansi.Truncate(t.Name, max(cw-lw-14, 4), "…")
		right(y, [2]string{sw + " " + s.value.Render(name), "s:theme"}, [2]string{s.keyChip("⏎", "Change"), "s:theme"})
	}})
	items = append(items, item{1, false, func(y int) {
		rowLabel(y, 1, "Rounded buttons (Nerd Font)")
		box := s.accent.Render("[✓]")
		if m.cfg.Square {
			box = s.muted.Render("[ ]")
		}
		right(y, [2]string{box, "s:round"})
	}})
	section("Security")
	stepper := func(i int, label, val, id string) {
		items = append(items, item{i, false, func(y int) {
			rowLabel(y, i, label)
			right(y, [2]string{s.chip.Render("−"), "s:" + id + "-"},
				[2]string{s.value.Width(5).Align(lipgloss.Center).Render(val), ""},
				[2]string{s.chip.Render("+"), "s:" + id + "+"})
		}})
	}
	stepper(2, "Clear clipboard after", fmt.Sprintf("%ds", m.cfg.ClearSeconds), "clear")
	stepper(3, "Lock when idle for", fmt.Sprintf("%dm", m.cfg.LockMinutes), "lock")
	section("Database")
	items = append(items, item{4, false, func(y int) {
		rowLabel(y, 4, "Master password")
		right(y, [2]string{s.keyChip("⏎", "Change"), "s:pw"})
	}})
	items = append(items, item{5, false, func(y int) {
		rowLabel(y, 5, "Key file")
		kf := s.muted.Render("none")
		if k := m.vault.KeyFile(); k != "" {
			kf = s.value.Render(ansi.Truncate(filepath.Base(k), max(cw-lw-14, 4), "…"))
		}
		right(y, [2]string{kf, "s:kf"}, [2]string{s.keyChip("⏎", "Change"), "s:kf"})
	}})
	info("File", tildify(m.vault.Path))
	info("Mode", map[bool]string{true: "Read-only", false: "Read & write"}[m.vault.ReadOnly])
	info("Format", m.vault.Info())
	info("Contents", plural(len(m.vault.Items), "entry", "entries")+" · "+plural(len(m.vault.Folders)-1, "folder", "folders"))
	section("Config")
	info("Saved to", tildify(configPath()))
	info("Version", "kp "+version)
	items = items[1:] // no spacer above the first section

	room := bh - 2
	if len(items) > room { // short screen: drop spacers
		items = slices.DeleteFunc(items, func(it item) bool { return it.gap })
	}
	off, selAt := 0, 0
	for i, it := range items {
		if it.sel == m.setCur {
			selAt = i
		}
	}
	if len(items) > room { // still too tall: scroll, keeping the selected row visible
		off = min(max(selAt-room/2, 0), len(items)-room)
	}
	for i := off; i < len(items) && i-off < room; i++ {
		if items[i].draw != nil {
			items[i].draw(top + 1 + i - off)
		}
	}
	m.viewFooter(c)
}

func (m model) viewTheme(c *canvas) {
	s := m.st
	cw := min(52, m.w-4)
	iw := cw - 6
	ch := 1 + 2 + len(themes) + 1 + 1 + 1 // border, title+gap, themes, gap, buttons, border
	x, y := (m.w-cw)/2, max((m.h-ch)/2, 0)
	c.put(x, y, 20, s.modal.Width(cw).Height(ch).Render(""), "t:box")
	ix, cy := x+3, y+1
	c.put(ix, cy, 21, s.bigTitle.Render("Theme"), "")
	hint := s.muted.Render("↑↓ preview")
	c.put(ix+iw-lipgloss.Width(hint), cy, 21, hint, "")
	cy += 2
	for i, t := range themes {
		nameSt, bar, dot := s.row, "  ", s.muted.Render("○ ")
		if i == m.themeCur {
			nameSt, bar = s.rowSel, s.bar.Render("▌")+" "
		}
		if t.Name == m.themeOrig {
			dot = s.accent.Render("● ") // the theme you had
		}
		name := nameSt.Render(t.Name)
		if t.Bg == "" {
			name += s.muted.Render("  your terminal's colors")
		}
		sw := ""
		for _, hex := range []string{t.Accent, t.Accent2, t.Ok, t.Err} {
			sw += lipgloss.NewStyle().Foreground(col(hex)).Render("■")
		}
		line := lipgloss.NewStyle().Width(iw-5).Render(bar+dot+name) + " " + sw
		c.put(ix, cy, 21, line, "t:"+strconv.Itoa(i))
		cy++
	}
	cy++
	apply := s.btn("Apply ⏎")
	c.put(ix, cy, 22, apply, "t:apply")
	c.put(ix+lipgloss.Width(apply)+1, cy, 22, s.ghost("Cancel", "esc"), "t:cancel")
}

// ---------- styles ----------

type styles struct {
	theme                                        Theme
	muted, accent, accent2, ok, err, value, link lipgloss.Style
	title, bigTitle, logo, label, labelFocus     lipgloss.Style
	totp, rule, bar, row, rowSel                 lipgloss.Style
	chip, button, badge, ghostBg, ghostKey       lipgloss.Style
	buttonCap, ghostCap                          lipgloss.Style
	round                                        bool // Nerd Font half-circle caps on buttons
	card, modal, inputBox, field                 lipgloss.Style
	paneBase                                     lipgloss.Style
	input, inputField                            textinput.Styles
	area                                         textarea.Styles
}

func newStyles(t Theme, round bool) *styles {
	n := lipgloss.NewStyle
	fg, bg, muted := col(t.Fg), col(t.Bg), col(t.Muted)
	acc, acc2, border := col(t.Accent), col(t.Accent2), col(t.Border)
	onAccent := bg
	switch {
	case t.OnAccent != "":
		onAccent = col(t.OnAccent)
	case t.Bg == "":
		onAccent = lipgloss.Color("0")
	}
	s := styles{theme: t, round: round}
	s.muted = n().Foreground(muted)
	s.accent = n().Foreground(acc)
	s.accent2 = n().Foreground(acc2)
	s.ok = n().Foreground(col(t.Ok))
	s.err = n().Foreground(col(t.Err))
	s.value = n().Foreground(fg)
	s.link = n().Foreground(acc2).Underline(true)
	s.title = n().Foreground(fg).Bold(true)
	s.bigTitle = n().Foreground(acc).Bold(true)
	s.logo = n().Foreground(onAccent).Background(acc).Bold(true)
	s.label = n().Foreground(muted)
	s.labelFocus = n().Foreground(acc).Bold(true)
	s.totp = n().Foreground(fg).Bold(true)
	s.rule = n().Foreground(border)
	s.bar = n().Foreground(acc)
	// selection = accent bar + bold accent text, no background block (as in tlink)
	s.row = n().Foreground(fg)
	s.rowSel = n().Foreground(acc).Bold(true)
	// One background everywhere (tlink style): buttons and fields are plain text,
	// only the primary button, logo and badge carry a color block.
	s.chip = n().Foreground(fg)
	s.button = n().Foreground(onAccent).Background(acc).Bold(true).Padding(0, 2)
	if round {
		s.button = s.button.Padding(0, 1) // the caps take the outer cells
	}
	s.buttonCap, s.ghostCap = n().Foreground(acc), n().Foreground(border)
	// secondary buttons: a faint block so each label stays grouped with its key
	s.ghostBg = n().Foreground(fg).Background(border)
	s.ghostKey = n().Foreground(acc).Background(border).Bold(true)
	s.badge = n().Foreground(onAccent).Background(col(t.Err)).Bold(true)
	s.card = n().Border(lipgloss.RoundedBorder()).BorderForeground(border).Padding(0, 2)
	s.modal = s.card.BorderForeground(acc)
	s.inputBox = n().Border(lipgloss.RoundedBorder()).BorderForeground(border).Padding(0, 1)
	s.field = n().Padding(0, 1)
	s.paneBase = n().Border(lipgloss.RoundedBorder())

	s.input = textinput.DefaultDarkStyles()
	for _, st := range []*textinput.StyleState{&s.input.Focused, &s.input.Blurred} {
		st.Text = n().Foreground(fg)
		st.Placeholder = n().Foreground(muted)
		st.Prompt = n().Foreground(acc)
	}
	s.input.Cursor.Color = acc
	s.inputField = s.input
	s.area = textarea.DefaultDarkStyles()
	for _, st := range []*textarea.StyleState{&s.area.Focused, &s.area.Blurred} {
		st.Base = n()
		st.Text = n().Foreground(fg)
		st.Placeholder = n().Foreground(muted)
		st.CursorLine = n().Foreground(fg)
		st.EndOfBuffer = n().Foreground(bg)
		st.Prompt = n()
	}
	s.area.Cursor.Color = acc
	return &s
}

func (s styles) pane(focused bool) lipgloss.Style {
	if focused {
		return s.paneBase.BorderForeground(col(s.theme.Accent))
	}
	return s.paneBase.BorderForeground(col(s.theme.Border))
}

// Rounded caps are the Nerd Font half circles; square mode uses a block cell
// instead, so a button is the same width either way.
const capL, capR = "\ue0b6", "\ue0b4"

// btn renders a primary button.
func (s styles) btn(label string) string {
	if !s.round {
		return s.button.Render(label)
	}
	return s.buttonCap.Render(capL) + s.button.Render(label) + s.buttonCap.Render(capR)
}

// pill puts the ends on a faint (secondary) block.
func (s styles) pill(inner string) string {
	if !s.round {
		return s.ghostBg.Render(" ") + inner + s.ghostBg.Render(" ")
	}
	return s.ghostCap.Render(capL) + inner + s.ghostCap.Render(capR)
}

// ghost renders a secondary button: "label key" on a faint block.
func (s styles) ghost(label, key string) string {
	return s.pill(s.ghostBg.Render(" "+label+" ") + s.ghostKey.Render(key) + s.ghostBg.Render(" "))
}

// keyChip is a compact ghost button.
func (s styles) keyChip(key, label string) string {
	return s.pill(s.ghostBg.Render(label+" ") + s.ghostKey.Render(key))
}
