package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/pquerna/otp"
	kp "github.com/tobischo/gokeepasslib/v3"
)

// All editing happens inside the detail pane, never in a pop-up: the pane shows
// an entry, the entry editor (fields + TOTP + folder), or a folder name field.

// ---------- entry editor ----------

type form struct {
	active   bool
	add      bool
	item     Item
	in       [4]textinput.Model // title, user, password, url
	notes    textarea.Model
	focus    int    // a slot (sTitle...)
	dest     string // folder path the entry is saved into
	picking  bool   // folder picker popup is open
	pickCur  int    // its cursor, an index into vault.Folders
	reveal   bool
	err      string
	gen      bool   // password generator popup is open
	genCur   int    // its focused row
	genPw    string // its current suggestion
	confirm  string // set: Save asked this question; Save again writes, esc goes back
	bigNotes bool   // notes editor takes the whole pane (^o)
	sc       scroll // form scroll on short panes: the wheel moves it, focus moves pull it along
	scFocus  int    // the focus sc last followed
	scRow    int    // and the notes cursor row
	attrs    []attrRow

	// moving: the form is only the folder picker, moving item (or mvFolder) on choose
	moving   bool
	mvFolder *Folder

	// TOTP, like KeePassXC's "Set up TOTP": a secret, then Default / Steam / Custom.
	secret                     textinput.Model
	mode, algo, period, digits int
	origOTP                    string // raw `otp` attribute when the editor opened
	hadOTP                     bool   // entry had TOTP in any format
	touched                    bool   // TOTP was changed; otherwise it's saved untouched
}

// attrRow is one custom attribute in the editor.
type attrRow struct {
	name, value textinput.Model
	protected   bool
	orig, shown string // the stored value and how the one-line input shows it (newlines, tabs flattened)
}

func newAttrRow(a Attr) attrRow {
	r := attrRow{name: newInput("name", false), value: newInput("value", true), protected: a.Protected, orig: a.Value}
	r.name.SetValue(a.Key)
	r.value.SetValue(a.Value)
	r.shown = r.value.Value()
	return r
}

// attr is the row's attribute; an untouched multi-line value is kept as stored.
func (r attrRow) attr() Attr {
	v := r.value.Value()
	if v == r.shown {
		v = r.orig
	}
	return Attr{strings.TrimSpace(r.name.Value()), v, r.protected}
}

// attrAt maps an attribute slot to its row index.
func (f *form) attrAt(slot int) (int, bool) {
	i := (slot - sAttr0) / 2
	return i, slot >= sAttr0 && i < len(f.attrs)
}

// attrIn is the input behind an attribute slot, nil for other slots.
func (f *form) attrIn(slot int) *textinput.Model {
	i, ok := f.attrAt(slot)
	switch {
	case !ok:
		return nil
	case (slot-sAttr0)%2 == 0:
		return &f.attrs[i].name
	}
	return &f.attrs[i].value
}

// echo masks the password and protected attribute values unless revealed.
func (f *form) echo() {
	mode := textinput.EchoPassword
	if f.reveal {
		mode = textinput.EchoNormal
	}
	f.in[sPass].EchoMode = mode
	for i := range f.attrs {
		f.attrs[i].value.EchoMode = textinput.EchoNormal
		if f.attrs[i].protected {
			f.attrs[i].value.EchoMode = mode
		}
	}
}

// Slots are the focusable rows, top to bottom.
const (
	sTitle = iota
	sUser
	sPass
	sURL
	sFolder
	sSecret
	sMode
	sAlgo
	sPeriod
	sDigits
	sNotes
	sAddAttr
	sAttr0 = 100 // attribute i: name sAttr0+2i, value sAttr0+2i+1
)

var (
	slotLabels   = map[int]string{sTitle: "Title", sUser: "Username", sPass: "Password", sURL: "URL", sFolder: "Folder", sSecret: "Secret key", sMode: "Settings", sAlgo: "Algorithm", sPeriod: "Time step", sDigits: "Code size", sNotes: "Notes"}
	otpModes     = []string{"Default (RFC 6238)", "Steam", "Custom"}
	otpAlgos     = []otp.Algorithm{otp.AlgorithmSHA1, otp.AlgorithmSHA256, otp.AlgorithmSHA512}
	otpAlgoNames = []string{"SHA-1", "SHA-256", "SHA-512"}
)

// slots are the visible rows: TOTP settings appear once there is a secret,
// custom settings only in Custom mode.
func (f form) slots() []int {
	s := []int{sTitle, sUser, sPass, sURL, sFolder, sSecret}
	if strings.TrimSpace(f.secret.Value()) != "" {
		s = append(s, sMode)
		if f.mode == 2 {
			s = append(s, sAlgo, sPeriod, sDigits)
		}
	}
	for i := range f.attrs {
		s = append(s, sAttr0+2*i, sAttr0+2*i+1)
	}
	return append(s, sAddAttr, sNotes)
}

func (f form) otpSettings() OTPSettings {
	s := DefaultOTP()
	s.Secret = f.secret.Value()
	switch f.mode {
	case 1:
		s.Steam = true
	case 2:
		s.Algorithm, s.Period, s.Digits = otpAlgos[f.algo], f.period, f.digits
	}
	return s
}

func indexOf[T comparable](xs []T, x T) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

// otpOf parses a raw `otp` attribute value.
func otpOf(raw string) (OTPSettings, bool) {
	if raw == "" {
		return DefaultOTP(), false
	}
	e := kp.NewEntry()
	e.Values = []kp.ValueData{{Key: "otp", Value: kp.V{Content: raw}}}
	s, ok, err := Item{E: &e}.OTPSettings()
	return s, ok && err == nil
}

// openForm edits `it` (add=false) or creates an entry in the current folder,
// focusing slot `focus`.
func (m *model) openForm(add bool, it Item, focus int) tea.Cmd {
	f := form{active: true, add: add, item: it, dest: m.folder, period: 30, digits: 6}
	var vals Fields
	if !add {
		vals, f.dest = it.Fields(), it.Group
		f.origOTP = vals.OTP
		if s, has, err := it.OTPSettings(); has && err == nil {
			f.hadOTP = true
			f.algo, f.period, f.digits = max(indexOf(otpAlgos, s.Algorithm), 0), s.Period, s.Digits
			switch {
			case s.Steam:
				f.mode = 1
			case !s.IsDefault():
				f.mode = 2
			}
			f.secret = newInput("", false)
			f.secret.SetValue(s.Secret)
		}
	}
	for i, v := range []string{vals.Title, vals.UserName, vals.Password, vals.URL} {
		f.in[i] = newInput("", i == sPass)
		f.in[i].SetValue(v)
	}
	f.in[sTitle].Placeholder, f.in[sUser].Placeholder, f.in[sURL].Placeholder = "Entry title", "user@example.com", "https://"
	f.in[sPass].Placeholder = "^g to generate"
	if !f.hadOTP {
		f.secret = newInput("", false)
	}
	f.secret.Placeholder = "none · paste base32 secret or otpauth:// URI"
	f.notes = textarea.New()
	f.notes.ShowLineNumbers = false
	f.notes.Prompt = ""
	f.notes.Placeholder = "Notes"
	f.notes.CharLimit = 0
	f.notes.EndOfBufferCharacter = ' '
	f.notes.DynamicHeight, f.notes.MinHeight = true, 6 // grows with the text; the form scrolls instead
	f.notes.MaxHeight = 0                              // no cap, and no 99-line input limit (MaxHeight doubles as one)
	f.notes.SetValue(vals.Notes)
	for _, a := range vals.Attrs {
		f.attrs = append(f.attrs, newAttrRow(a))
	}
	f.echo()
	m.form, m.prompt.active = &f, false
	if m.narrow() {
		m.detail = true
	}
	m.applyTheme()
	return m.formFocus(focus)
}

func (m *model) formFocus(slot int) tea.Cmd {
	for i := range m.form.in {
		m.form.in[i].Blur()
	}
	m.form.secret.Blur()
	m.form.notes.Blur()
	for i := range m.form.attrs {
		m.form.attrs[i].name.Blur()
		m.form.attrs[i].value.Blur()
	}
	m.form.focus = slot
	if in := m.form.attrIn(slot); in != nil {
		return in.Focus()
	}
	switch {
	case slot < 4:
		return m.form.in[slot].Focus()
	case slot == sSecret:
		return m.form.secret.Focus()
	case slot == sNotes:
		return m.form.notes.Focus()
	}
	return nil
}

// formStep moves focus d visible rows (wrapping).
func (m *model) formStep(d int) tea.Cmd {
	s := m.form.slots()
	i := indexOf(s, m.form.focus)
	return m.formFocus(s[(i+d+len(s))%len(s)])
}

// formAdjust changes a ‹ › TOTP settings row by d.
func (m *model) formAdjust(slot, d int) {
	f := m.form
	switch slot {
	case sMode:
		f.mode = (f.mode + d + len(otpModes)) % len(otpModes)
	case sAlgo:
		f.algo = (f.algo + d + len(otpAlgos)) % len(otpAlgos)
	case sPeriod:
		f.period = min(max(f.period+d*15, 15), 300)
	case sDigits:
		f.digits = min(max(f.digits+d, 6), 8)
	default:
		return
	}
	f.touched = true
}

func (m *model) addAttr() tea.Cmd {
	r := newAttrRow(Attr{})
	r.name.SetStyles(m.st.inputField)
	r.value.SetStyles(m.st.inputField)
	m.form.attrs = append(m.form.attrs, r)
	m.form.echo()
	return m.formFocus(sAttr0 + 2*(len(m.form.attrs)-1))
}

func (m *model) removeAttr(i int) tea.Cmd {
	f := m.form
	f.attrs = append(f.attrs[:i], f.attrs[i+1:]...)
	f.err = ""
	if i < len(f.attrs) {
		return m.formFocus(sAttr0 + 2*i)
	}
	return m.formFocus(sAddAttr)
}

func (m *model) toggleProtect(i int) {
	m.form.attrs[i].protected = !m.form.attrs[i].protected
	m.form.echo()
}

func (m model) keyForm(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.form.picking {
		return m.keyPicker(msg)
	}
	if m.form.gen {
		return m.keyGen(msg)
	}
	if m.form.bigNotes { // every key types, except these
		switch msg.String() {
		case "esc", "ctrl+o":
			m.form.bigNotes = false
			return m, nil
		case "ctrl+s": // the save question shows in the form
			m.form.bigNotes = false
			return m.submitForm()
		}
		return m, m.updateFormInput(msg)
	}
	if m.form.confirm != "" {
		switch msg.String() {
		case "enter", "ctrl+s", "y":
			return m.submitForm()
		case "esc", "n":
			m.form.confirm = ""
		}
		return m, nil
	}
	k := msg.String()
	inNotes := m.form.focus == sNotes
	switch k {
	case "ctrl+f":
		m.openPicker()
		return m, m.formFocus(sFolder)
	case "space":
		if m.form.focus == sFolder {
			m.openPicker()
			return m, nil
		}
		if m.form.focus == sAddAttr {
			return m, m.addAttr()
		}
	case "ctrl+p":
		if i, ok := m.form.attrAt(m.form.focus); ok {
			m.toggleProtect(i)
			return m, nil
		}
	case "ctrl+d":
		if i, ok := m.form.attrAt(m.form.focus); ok {
			return m, m.removeAttr(i)
		}
	case "esc":
		m.form.active = false
		return m, nil
	case "ctrl+s":
		return m.submitForm()
	case "enter":
		if m.form.focus == sAddAttr {
			return m, m.addAttr()
		}
		if !inNotes {
			return m.submitForm() // Enter saves; Notes takes newlines
		}
	case "tab":
		return m, m.formStep(1)
	case "shift+tab":
		return m, m.formStep(-1)
	case "down":
		if !inNotes {
			return m, m.formStep(1)
		}
	case "up":
		if !inNotes || m.form.notes.Line() == 0 {
			return m, m.formStep(-1)
		}
	case "left", "right":
		if s := m.form.focus; s >= sMode && s <= sDigits {
			m.formAdjust(s, map[string]int{"left": -1, "right": 1}[k])
			return m, nil
		}
	case "ctrl+o":
		if inNotes {
			m.form.bigNotes = true
			return m, nil
		}
	case "ctrl+g":
		m.openGen()
		return m, nil
	case "ctrl+r":
		m.toggleFormReveal()
		return m, nil
	}
	return m, m.updateFormInput(msg)
}

func (m *model) updateFormInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	f := m.form
	if in := f.attrIn(f.focus); in != nil {
		*in, cmd = in.Update(msg)
		f.err = ""
		return cmd
	}
	switch {
	case f.focus == sNotes:
		f.notes, cmd = f.notes.Update(msg)
	case f.focus < 4:
		f.in[f.focus], cmd = f.in[f.focus].Update(msg)
	case f.focus == sSecret:
		before := f.secret.Value()
		f.secret, cmd = f.secret.Update(msg)
		if f.secret.Value() != before {
			f.touched, f.err = true, ""
		}
	}
	return cmd
}

func (m *model) toggleFormReveal() {
	m.form.reveal = !m.form.reveal
	m.form.echo()
}

func (m model) submitForm() (tea.Model, tea.Cmd) {
	f := Fields{
		Title: strings.TrimSpace(m.form.in[sTitle].Value()), UserName: m.form.in[sUser].Value(),
		Password: m.form.in[sPass].Value(), URL: strings.TrimSpace(m.form.in[sURL].Value()),
		Notes: m.form.notes.Value(), OTP: m.form.origOTP,
	}
	if f.Title == "" {
		m.form.err = "Title is required"
		return m, m.formFocus(sTitle)
	}
	f.Attrs = []Attr{}
	for i, r := range m.form.attrs {
		a := r.attr()
		if a.Key == "" && a.Value == "" {
			continue // a blank row is dropped
		}
		f.Attrs = append(f.Attrs, a)
		if err := CheckAttrs(f.Attrs); err != nil {
			m.form.err, m.form.confirm = err.Error(), ""
			return m, m.formFocus(sAttr0 + 2*i)
		}
	}
	if m.form.touched {
		if strings.TrimSpace(m.form.secret.Value()) == "" {
			f.OTP, f.RemoveOTP = "", m.form.hadOTP
		} else {
			uri, err := m.form.otpSettings().URI(f.Title, f.UserName)
			if err != nil {
				m.form.err = err.Error()
				return m, m.formFocus(sSecret)
			}
			f.OTP = uri
		}
	}
	dest, ok := m.vault.Folder(m.form.dest)
	if !ok {
		dest, _ = m.vault.Folder("")
	}
	if m.form.confirm == "" { // first Save: ask, second Save: write
		q := saveQuestion(m.form, f, dest.Path)
		if q == "" {
			m.form.active = false
			m.flash("No changes", false)
			return m, nil
		}
		m.form.confirm, m.form.err = q, ""
		return m, nil
	}
	m.form.confirm = ""
	var err error
	if m.form.add {
		err = m.vault.Add(dest.G, f)
	} else {
		err = m.vault.Update(m.form.item, f, dest.G)
	}
	if err != nil {
		// The in-memory change is kept so nothing typed is lost; the file on disk is untouched.
		m.form.err = err.Error()
		return m, nil
	}
	m.form.active = false
	if m.search.Value() == "" {
		m.openFolder(dest.Path, pathOf(dest.Path, f.Title)) // follow the entry if it moved
	} else {
		m.refilter()
		m.selectPath(pathOf(dest.Path, f.Title))
	}
	m.detail = m.narrow()
	m.flash("✓ Saved "+f.Title, false)
	return m, nil
}

// saveQuestion asks to create the entry or names the fields that changed; "" if none did.
func saveQuestion(fm *form, f Fields, dest string) string {
	if fm.add {
		return fmt.Sprintf("Create %q in %s?", f.Title, displayPath(dest))
	}
	o := fm.item.Fields()
	var changed []string
	for _, c := range []struct {
		name string
		diff bool
	}{
		{"Title", f.Title != o.Title}, {"Username", f.UserName != o.UserName},
		{"Password", f.Password != o.Password}, {"URL", f.URL != o.URL},
		{"Folder", dest != fm.item.Group}, {"TOTP", f.OTP != fm.origOTP || f.RemoveOTP},
		{"Attributes", !slices.Equal(f.Attrs, o.Attrs)}, {"Notes", f.Notes != o.Notes},
	} {
		if c.diff {
			changed = append(changed, c.name)
		}
	}
	if len(changed) == 0 {
		return ""
	}
	return "Save changes to " + strings.Join(changed, ", ") + "?"
}

func (m model) hitForm(arg string) (tea.Model, tea.Cmd) {
	if m.form.confirm != "" && arg != "save" {
		m.form.confirm = "" // any other click goes back to editing
		if arg == "cancel" {
			return m, nil
		}
	}
	if m.form.picking {
		a, ok := strings.CutPrefix(arg, "pk:")
		switch {
		case !ok || a == "close":
			m.closePicker()
		case a == "ok":
			m.pickChoose(m.form.pickCur)
		default: // click selects, clicking the selected row picks it
			if i, err := strconv.Atoi(a); err == nil {
				if i == m.form.pickCur {
					m.pickChoose(i)
				} else {
					m.form.pickCur = i
				}
			}
		}
		return m, nil
	}
	if m.form.gen {
		return m.hitGen(arg)
	}
	if m.form.bigNotes {
		switch arg {
		case "nbig":
			m.form.bigNotes = false
		case "save":
			m.form.bigNotes = false
			return m.submitForm()
		}
		return m, nil // clicks in the text are the textarea's
	}
	switch arg {
	case "nbig":
		m.form.bigNotes = true
		return m, m.formFocus(sNotes)
	case "attr+":
		return m, m.addAttr()
	case "pick":
		m.openPicker()
		return m, m.formFocus(sFolder)
	case "save":
		return m.submitForm()
	case "cancel":
		m.form.active = false
		return m, nil
	case "gen":
		m.openGen()
		return m, nil
	case "show":
		m.toggleFormReveal()
		return m, nil
	}
	kind, n, found := strings.Cut(arg, ":")
	if !found { // focus a row
		slot, _ := strconv.Atoi(arg)
		return m, m.formFocus(slot)
	}
	slot, _ := strconv.Atoi(n)
	switch kind {
	case "attrx":
		if slot < len(m.form.attrs) {
			return m, m.removeAttr(slot)
		}
		return m, nil
	case "attrp":
		if slot < len(m.form.attrs) {
			m.toggleProtect(slot)
			return m, m.formFocus(sAttr0 + 2*slot + 1)
		}
		return m, nil
	}
	m.formAdjust(slot, map[string]int{"dec": -1, "inc": 1}[kind])
	return m, m.formFocus(slot)
}

// pitem is one block of the editor: drawn at a y offset, h lines tall.
type pitem struct {
	slot int // -1: not focusable
	h    int
	draw func(y int)
}

func (m model) viewEditor(c *canvas, x, y, w, h int) {
	s, f := m.st, m.form
	c.put(x, y, 1, s.pane(true).Width(w).Height(h).Render(""), "f:pane")
	iw, ix := w-4, x+2
	const lw = 11
	vx, vw := ix+lw+1, iw-lw-1

	head := "Edit entry"
	if f.add {
		head = "New entry"
	}
	label := func(slot int) string {
		if f.focus == slot {
			return s.labelFocus.Width(lw).Render(slotLabels[slot]) + s.bar.Render("▌")
		}
		return s.label.Width(lw).Render(slotLabels[slot]) + " "
	}
	var items []pitem
	add := func(slot, h int, draw func(y int)) { items = append(items, pitem{slot, h, draw}) }
	gap := func() { add(-1, 1, func(int) {}) }
	input := func(slot int, in textinput.Model, chips ...[3]string) {
		add(slot, 1, func(y int) {
			fw := vw
			cx := ix + iw
			for i := len(chips) - 1; i >= 0; i-- {
				r := s.keyChip(chips[i][0], chips[i][1])
				cx -= lipgloss.Width(r)
				c.put(cx, y, 3, r, chips[i][2])
				cx--
				fw -= lipgloss.Width(r) + 1
			}
			fitInput(&in, max(fw-3, 4))
			c.put(ix, y, 2, label(slot)+s.field.Width(fw).Render(in.View()), "f:"+strconv.Itoa(slot))
		})
	}
	cycler := func(slot int, val string) {
		add(slot, 1, func(y int) {
			c.put(ix, y, 2, label(slot), "f:"+strconv.Itoa(slot))
			dec, inc := s.chip.Render("‹"), s.chip.Render("›")
			v := s.value.Width(min(26, vw-8)).Align(lipgloss.Center).Render(ansi.Truncate(val, min(26, vw-8), "…"))
			c.put(vx, y, 3, dec, "f:dec:"+strconv.Itoa(slot))
			c.put(vx+lipgloss.Width(dec)+1, y, 2, v, "f:"+strconv.Itoa(slot))
			c.put(vx+lipgloss.Width(dec)+1+lipgloss.Width(v)+1, y, 3, inc, "f:inc:"+strconv.Itoa(slot))
		})
	}

	reveal := map[bool]string{true: "hide", false: "show"}[f.reveal]
	input(sTitle, f.in[sTitle])
	input(sUser, f.in[sUser])
	input(sPass, f.in[sPass], [3]string{"^g", "gen", "f:gen"}, [3]string{"^r", reveal, "f:show"})
	input(sURL, f.in[sURL])
	add(sFolder, 1, func(y int) {
		b := s.keyChip("^f", "Browse")
		fw := vw - lipgloss.Width(b) - 1
		c.put(ix+iw-lipgloss.Width(b), y, 3, b, "f:pick")
		c.put(ix, y, 2, label(sFolder)+s.field.Width(fw).Render(ansi.Truncate(displayPath(f.dest), fw-3, "…")), "f:pick")
	})
	section := func(name string) {
		add(-1, 1, func(y int) {
			h := s.accent2.Bold(true).Render(name) + " "
			c.put(ix, y, 2, h+s.rule.Render(strings.Repeat("─", max(iw-lipgloss.Width(h), 0))), "")
		})
	}
	gap()
	section("TOTP")
	input(sSecret, f.secret)
	if strings.TrimSpace(f.secret.Value()) != "" {
		cycler(sMode, otpModes[f.mode])
		if f.mode == 2 {
			cycler(sAlgo, otpAlgoNames[f.algo])
			cycler(sPeriod, fmt.Sprintf("%d s", f.period))
			cycler(sDigits, fmt.Sprintf("%d digits", f.digits))
		}
		add(-1, 1, func(y int) {
			preview := s.err.Render("not a valid base32 secret")
			if strings.HasPrefix(strings.TrimSpace(f.secret.Value()), "otpauth://") {
				preview = s.muted.Render("otpauth:// URI — its own settings are used")
			} else if o, err := f.otpSettings().Code(m.now); err == nil {
				half, bar := len(o.Code)/2, 10
				filled := bar * o.Left / o.Period
				preview = s.totp.Render(o.Code[:half]+" "+o.Code[half:]) + "  " +
					s.accent.Render(strings.Repeat("━", filled)) + s.rule.Render(strings.Repeat("━", bar-filled)) +
					s.muted.Render(fmt.Sprintf(" %ds", o.Left))
			}
			c.put(ix, y, 2, s.label.Width(lw).Render("Code")+" "+preview, "")
		})
	} else if f.hadOTP {
		add(-1, 1, func(y int) {
			c.put(vx, y, 2, s.muted.Render("empty: TOTP is removed when you save"), "")
		})
	}
	gap()

	// custom attributes: name | value, chips on the focused row only
	section("Attributes")
	nw := min(18, max(lw, iw/3))
	for i, a := range f.attrs {
		nameSlot, valSlot := sAttr0+2*i, sAttr0+2*i+1
		add(nameSlot, 1, func(y int) {
			focused := f.focus == nameSlot || f.focus == valSlot
			fw, cx := iw-nw-1, ix+iw
			if focused {
				bx := ix + nw // the bar sits just left of the focused input: the gap, or the pane's padding
				if f.focus == nameSlot {
					bx = ix - 1
				}
				c.put(bx, y, 3, s.bar.Render("▌"), "")
				prot := map[bool]string{true: "protected", false: "protect"}[a.protected]
				for _, ch := range [][3]string{{"^d", "×", "f:attrx:"}, {"^p", prot, "f:attrp:"}} {
					r := s.keyChip(ch[0], ch[1])
					cx -= lipgloss.Width(r)
					c.put(cx, y, 3, r, ch[2]+strconv.Itoa(i))
					cx--
					fw -= lipgloss.Width(r) + 1
				}
			}
			name, val := a.name, a.value
			fitInput(&name, max(nw-3, 3))
			fitInput(&val, max(fw-3, 4))
			c.put(ix, y, 2, s.field.Width(nw).Render(name.View()), "f:"+strconv.Itoa(nameSlot))
			c.put(ix+nw+1, y, 2, s.field.Width(max(fw, 6)).Render(val.View()), "f:"+strconv.Itoa(valSlot))
		})
	}
	add(sAddAttr, 1, func(y int) {
		bar := " "
		if f.focus == sAddAttr {
			bar = s.bar.Render("▌")
		}
		b := s.keyChip("⏎", "+ Add attribute")
		c.put(ix+nw, y, 2, bar, "")
		c.put(ix+nw+1, y, 3, b, "f:attr+")
	})
	gap()

	// notes are as tall as their text (DynamicHeight, at least 6 lines), or the room
	// left if that's more; long notes make the form scroll. Sized on the form (a
	// pointer) so Update wraps and grows with the size shown.
	used := 0
	for _, it := range items {
		used += it.h
	}
	bodyTop, bodyBottom := y+3, y+h-4 // below the title, above the buttons
	room := bodyBottom - bodyTop + 1
	f.notes.SetWidth(iw - 2) // with DynamicHeight this also sizes it to the wrapped text
	textH := f.notes.Height()
	// ponytail: the textarea doesn't export the cursor's wrapped row; a 1-row view
	// scrolls to it, so its offset is the row. (Cursor() would, but only with the real terminal cursor.)
	f.notes.SetHeight(1)
	cursorRow := f.notes.ScrollYOffset()
	notesH := max(bodyBottom-bodyTop+1-used-1, textH)
	f.notes.SetHeight(notesH)           // everything fits: back to the top
	add(sNotes, notesH+1, func(y int) { // may be taller than the pane: draws only its rows in view
		bodyEnd := bodyTop + room
		if y >= bodyTop {
			c.put(ix, y, 2, label(sNotes), "f:"+strconv.Itoa(sNotes))
			chip := s.keyChip("^o", "expand")
			c.put(ix+iw-lipgloss.Width(chip), y, 3, chip, "f:nbig")
		}
		for i, l := range strings.Split(s.field.Width(iw).Render(f.notes.View()), "\n") {
			if ly := y + 1 + i; ly >= bodyTop && ly < bodyEnd {
				c.put(ix, ly, 2, l, "f:"+strconv.Itoa(sNotes))
			}
		}
	})

	// scroll so the focused row stays visible when the pane is short
	top, focusTop, focusH := 0, 0, 1
	for _, it := range items {
		if it.slot == f.focus || it.slot >= sAttr0 && it.slot == f.focus&^1 { // an attribute row holds two slots
			focusTop, focusH = top, it.h
		}
		top += it.h
	}
	rowTop, rowEnd := focusTop, focusTop+focusH // what must be visible
	if f.focus == sNotes {                      // just the cursor's row, not the whole (maybe long) box
		rowTop = focusTop + 1 + cursorRow
		rowEnd = rowTop + 1
	}
	// focus or the notes cursor moved: scroll just enough to show it; otherwise leave the wheel's offset alone
	if f.focus != f.scFocus || f.focus == sNotes && cursorRow != f.scRow {
		f.sc.off = max(min(f.sc.off, rowTop), rowEnd-room)
		f.scFocus, f.scRow = f.focus, cursorRow
	}
	f.sc.max = max(top-room, 0)
	f.sc.by(0) // clamp: the pane may have grown
	off := f.sc.off

	c.put(ix, y+1, 2, s.bigTitle.Render(head), "")
	if top > room {
		more := s.muted.Render(fmt.Sprintf("%d/%d", off+room, top))
		c.put(ix+iw-lipgloss.Width(more), y+1, 2, more, "")
	}
	line := 0
	for _, it := range items {
		if line >= off && line+it.h-off <= room || it.slot == sNotes && line < off+room && line+it.h > off {
			it.draw(bodyTop + line - off)
		}
		line += it.h
	}

	by := y + h - 2
	cancel := s.ghost("Cancel", "esc")
	switch {
	case f.confirm != "":
		c.put(ix, by-1, 2, s.title.Render(ansi.Truncate(f.confirm, iw, "…")), "")
		cancel = s.ghost("Back", "esc")
	case f.err != "":
		c.put(ix, by-1, 2, s.err.Render(ansi.Truncate(f.err, iw, "…")), "")
	}
	save := s.btn("Save ⏎")
	c.put(ix, by, 3, save, "f:save")
	c.put(ix+lipgloss.Width(save)+1, by, 3, cancel, "f:cancel")
}

// viewNotesBig is the notes editor with the whole pane: the form's small box
// is 2-6 lines, too little for long notes.
func (m model) viewNotesBig(c *canvas, x, y, w, h int) {
	s, f := m.st, m.form
	c.put(x, y, 1, s.pane(true).Width(w).Height(h).Render(""), "f:pane")
	iw, ix := w-4, x+2
	chip := s.keyChip("^o", "collapse")
	title := s.bigTitle.Render("Notes")
	if t := f.in[sTitle].Value(); t != "" {
		title += s.muted.Render(ansi.Truncate(" · "+t, max(iw-lipgloss.Width(title)-lipgloss.Width(chip)-2, 0), "…"))
	}
	c.put(ix, y+1, 2, title, "")
	c.put(ix+iw-lipgloss.Width(chip), y+1, 3, chip, "f:nbig")
	f.notes.SetWidth(iw - 2)
	f.notes.SetHeight(max(h-7, 2)) // title, gap, field border, gap, buttons
	c.put(ix, y+3, 2, s.field.Width(iw).Render(f.notes.View()), "")
	by := y + h - 2
	save := s.btn("Save ^s")
	c.put(ix, by, 3, save, "f:save")
	c.put(ix+lipgloss.Width(save)+1, by, 3, s.ghost("Back to form", "esc"), "f:nbig")
}

// ---------- folder picker: takes over the editor pane, like the file browser ----------

func (m *model) openPicker() {
	f := m.form
	f.picking, f.pickCur = true, 0
	for i, fo := range m.vault.Folders {
		if fo.Path == f.dest {
			f.pickCur = i
		}
	}
}

func (m *model) pickMove(d int) {
	m.form.pickCur = min(max(m.form.pickCur+d, 0), len(m.vault.Folders)-1)
}

func (m *model) pickChoose(i int) {
	if m.form.moving {
		m.doMove(i)
		return
	}
	if i >= 0 && i < len(m.vault.Folders) {
		m.form.dest = m.vault.Folders[i].Path
	}
	m.form.picking = false
}

// closePicker goes back to the editor, or to the list when the picker was a move.
func (m *model) closePicker() {
	m.form.picking = false
	if m.form.moving {
		m.form.active = false
	}
}

func (m model) keyPicker(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	n := len(m.vault.Folders)
	switch msg.String() {
	case "esc":
		m.closePicker()
	case "up", "k":
		m.pickMove(-1)
	case "down", "j":
		m.pickMove(1)
	case "pgup":
		m.pickMove(-m.pickRows())
	case "pgdown":
		m.pickMove(m.pickRows())
	case "home", "g":
		m.pickMove(-n)
	case "end", "G":
		m.pickMove(n)
	case "enter", "space":
		m.pickChoose(m.form.pickCur)
	}
	return m, nil
}

func (m model) pickRows() int { return max(m.bodyH()-6, 1) } // pane minus title and buttons

// viewPicker lists every folder by its full path, so same-named folders can't be confused.
func (m model) viewPicker(c *canvas, x, y, w, h int) {
	s, f, folders := m.st, m.form, m.vault.Folders
	c.put(x, y, 1, s.pane(true).Width(w).Height(h).Render(""), "f:pk:pane")
	iw, ix := w-4, x+2
	title, btn := "Choose a folder", "Choose ⏎"
	if f.moving {
		name := f.item.Title()
		if f.mvFolder != nil {
			name = f.mvFolder.Name()
		}
		title, btn = fmt.Sprintf("Move %q to", name), "Move here ⏎"
	}
	c.put(ix, y+1, 2, s.bigTitle.Render(ansi.Truncate(title, iw-12, "…")), "")

	rows := min(h-6, m.pickRows())
	off := max(f.pickCur-rows+1, 0)
	for r := 0; r < rows && off+r < len(folders); r++ {
		i := off + r
		fo := folders[i]
		name, bar := s.row, "  "
		if i == f.pickCur {
			name, bar = s.rowSel, s.bar.Render("▌")+" "
		}
		label := name.Render(fo.Name())
		if fo.Path != "" {
			label = name.Render(fo.G.Name) + s.accent2.Render("/")
			if p := fo.Parent(); p != "" {
				label = s.muted.Render(p+"/") + label
			}
		}
		mark := " "
		if fo.Path == f.dest {
			mark = s.accent.Render("✓")
		}
		row := lipgloss.NewStyle().Width(iw - 2).Render(bar + ansi.Truncate(label, iw-4, "…"))
		c.put(ix, y+3+r, 2, row+mark, "f:pk:"+strconv.Itoa(i))
	}
	if len(folders) > rows {
		more := s.muted.Render(fmt.Sprintf("%d of %d", f.pickCur+1, len(folders)))
		c.put(ix+iw-lipgloss.Width(more), y+1, 2, more, "")
	}
	by := y + h - 2
	ok := s.btn(btn)
	c.put(ix, by, 3, ok, "f:pk:ok")
	c.put(ix+lipgloss.Width(ok)+1, by, 3, s.ghost("Back", "esc"), "f:pk:close")
}

// ---------- folder name (new / rename), also in the detail pane ----------

type prompt struct {
	active bool
	rename bool
	path   string // folder to rename, or parent of the new folder
	in     textinput.Model
	err    string
}

func (m *model) openPrompt(rename bool) tea.Cmd {
	p := prompt{active: true, rename: rename, path: m.folder, in: newInput("Folder name", false)}
	if rename {
		r, ok := m.selectedRow()
		if !ok || r.kind != rowFolder {
			return nil
		}
		f := m.vault.Folders[r.i]
		p.path = f.Path
		p.in.SetValue(f.G.Name)
		p.in.CursorEnd()
	}
	p.in.SetStyles(m.st.inputField)
	m.prompt, m.form.active = p, false
	if m.narrow() {
		m.detail = true
	}
	return m.prompt.in.Focus()
}

func (m model) keyPrompt(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.prompt.active = false
		m.detail = false
		return m, nil
	case "enter":
		return m.submitPrompt()
	}
	var cmd tea.Cmd
	m.prompt.in, cmd = m.prompt.in.Update(msg)
	return m, cmd
}

func (m model) submitPrompt() (tea.Model, tea.Cmd) {
	p := &m.prompt
	name := strings.TrimSpace(p.in.Value())
	var err error
	var newPath string
	if p.rename {
		f, _ := m.vault.Folder(p.path)
		parent, _ := m.vault.Folder(parentPath(p.path))
		if p.path == "" {
			parent.G = nil // the root has no parent
		}
		err = m.vault.RenameFolder(f, parent.G, name)
		newPath = pathOf(parentPath(p.path), name)
	} else {
		parent, _ := m.vault.Folder(p.path)
		err = m.vault.AddFolder(parent.G, name)
		newPath = pathOf(p.path, name)
	}
	if err != nil {
		p.err = err.Error()
		return m, nil
	}
	p.active, m.detail = false, false
	m.refilter()
	m.selectPath(newPath)
	if p.rename {
		m.flash("✓ Renamed to "+name, false)
	} else {
		m.flash("✓ Created folder "+name, false)
	}
	return m, nil
}

func (m model) viewFolderEdit(c *canvas, x, y, w, h int) {
	s, p := m.st, m.prompt
	c.put(x, y, 1, s.pane(true).Width(w).Height(h).Render(""), "p:pane")
	iw, ix := w-4, x+2
	head, where, btn := "New folder", "in "+displayPath(p.path), "Create ⏎"
	if p.rename {
		head, where, btn = "Rename folder", displayPath(p.path), "Rename ⏎"
	}
	c.put(ix, y+1, 2, s.bigTitle.Render(head), "")
	c.put(ix, y+2, 2, s.muted.Render(ansi.Truncate(where, iw, "…")), "")
	in := p.in
	fitInput(&in, iw-15)
	c.put(ix, y+4, 2, s.labelFocus.Width(11).Render("Name")+s.bar.Render("▌")+s.field.Width(iw-12).Render(in.View()), "p:in")
	if p.err != "" {
		c.put(ix, y+6, 2, s.err.Render(ansi.Truncate(p.err, iw, "…")), "")
	}
	by := y + h - 2
	b := s.btn(btn)
	c.put(ix, by, 3, b, "p:ok")
	c.put(ix+lipgloss.Width(b)+1, by, 3, s.ghost("Cancel", "esc"), "p:cancel")
}
