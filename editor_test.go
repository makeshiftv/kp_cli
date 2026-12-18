package main

import (
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// The editor lives in the detail pane: no modal is ever opened for editing.
func TestEditorInPane(t *testing.T) {
	p := newDB(t, false, entry("Title", "GitHub", "UserName", "me", "TOTP Seed", "JBSWY3DPEHPK3PXP", "TOTP Settings", "30;6"))
	v, _ := Open(p, "pw", "")
	root, _ := v.Folder("")
	if err := v.AddFolder(root.G, "Personal"); err != nil {
		t.Fatal(err)
	}
	m := newModel(p, "")
	m.w, m.h, m.vault = 110, 30, v
	m.openFolder("Work", "Work/GitHub")
	key := func(k tea.KeyPressMsg) {
		t.Helper()
		mm, _ := m.Update(k)
		m = mm.(model)
		if m.modal != modalNone {
			t.Fatalf("a modal opened: %v", m.modal)
		}
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	reload := func() Item {
		t.Helper()
		v2, err := Open(p, "pw", "")
		if err != nil {
			t.Fatal(err)
		}
		it, err := v2.Find("GitHub!") // renamed in step 1
		if err != nil {
			t.Fatal(err)
		}
		return it
	}

	// 1. editing only the title leaves the legacy TOTP untouched
	key(tea.KeyPressMsg{Code: 'e', Text: "e"})
	if !m.form.active || m.form.secret.Value() != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("editor not open with the TOTP secret: active=%v secret=%q", m.form.active, m.form.secret.Value())
	}
	key(tea.KeyPressMsg{Code: '!', Text: "!"}) // title "GitHub!"
	key(enter)                                 // Enter asks first
	if m.form.confirm != "Save changes to Title?" || !m.form.active {
		t.Fatalf("confirm %q, editor open %v", m.form.confirm, m.form.active)
	}
	key(tea.KeyPressMsg{Code: tea.KeyEscape}) // back to editing, nothing written
	if m.form.confirm != "" || !m.form.active || reload2(t, p, "GitHub") != nil {
		t.Fatalf("esc: confirm %q, editor open %v", m.form.confirm, m.form.active)
	}
	key(enter)
	key(enter) // confirmed: saves
	if it := reload(); it.Title() != "GitHub!" || it.Get("TOTP Seed") == "" || it.Get("otp") != "" {
		t.Fatalf("title %q seed %q otp %q", it.Title(), it.Get("TOTP Seed"), it.Get("otp"))
	}

	// 2. custom TOTP + move to another folder, from the TOTP button
	mm, _ := m.Update(hitMsg{"totp", tea.MouseLeft})
	m = mm.(model)
	if m.form.focus != sSecret {
		t.Fatalf("TOTP button focused slot %d", m.form.focus)
	}
	m.formAdjust(sMode, 1)                            // Default -> Steam
	m.formAdjust(sMode, 1)                            // Steam -> Custom
	m.formAdjust(sAlgo, 1)                            // SHA-1 -> SHA-256
	key(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl}) // folder picker opens on Work (folders: Root, Personal, Work)
	key(tea.KeyPressMsg{Code: tea.KeyUp})
	key(enter) // picks Personal, doesn't save
	if m.form.picking || !m.form.active || m.form.dest != "Personal" {
		t.Fatalf("picker: open %v, editor open %v, dest %q", m.form.picking, m.form.active, m.form.dest)
	}
	key(enter)
	if m.form.confirm != "Save changes to Folder, TOTP?" {
		t.Fatalf("confirm %q", m.form.confirm)
	}
	key(enter)
	it := reload()
	s, ok, _ := it.OTPSettings()
	if !ok || s.Algorithm.String() != "SHA256" || it.Group != "Personal" || it.Get("TOTP Seed") != "" {
		t.Fatalf("settings %+v group %q seed %q", s, it.Group, it.Get("TOTP Seed"))
	}
	if m.folder != "Personal" || m.form.active {
		t.Fatalf("after save: folder %q, editor open %v", m.folder, m.form.active)
	}

	// 3. empty secret removes TOTP
	sel, _ := m.selected()
	m.openForm(false, sel, sSecret)
	m.form.secret.SetValue("")
	m.form.touched = true
	key(enter)
	key(enter)
	if _, has, _ := reload().OTPSettings(); has {
		t.Fatal("TOTP not removed")
	}

	// 4. new folder, typed in the pane
	key(tea.KeyPressMsg{Code: 'F', Text: "F"})
	if !m.prompt.active {
		t.Fatal("folder name field not shown")
	}
	for _, r := range "Bank" {
		key(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	key(enter)
	if _, ok := m.vault.Folder("Personal/Bank"); !ok || m.prompt.active {
		t.Fatalf("folder not created (prompt active %v, err %q)", m.prompt.active, m.prompt.err)
	}

	// 5. read-only refuses editing
	m.vault.ReadOnly = true
	key(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if m.form.active || !m.toastErr {
		t.Fatal("editor opened on a read-only vault")
	}
}

// Unlock screen: tab moves to the read-only switch, which takes the cursor away
// from the password field; enter there flips it, typing goes back to the password.
func TestUnlockFocus(t *testing.T) {
	m := newModel(newDB(t, false), "")
	key := func(k tea.KeyPressMsg) {
		mm, _ := m.Update(k)
		m = mm.(model)
	}
	key(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.unlockFocus != 1 || m.pw.Focused() {
		t.Fatal("password still focused after tab")
	}
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.readOnly {
		t.Fatal("enter on the switch did not turn read-only on")
	}
	key(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if m.unlockFocus != 0 || !m.pw.Focused() || m.pw.Value() != "x" {
		t.Fatalf("typing did not return to the password (focus %d, value %q)", m.unlockFocus, m.pw.Value())
	}
}

// ^g opens the generator popup; options regenerate, Enter fills the password.
func TestGeneratorPopup(t *testing.T) {
	p := newDB(t, false, entry("Title", "GitHub"))
	v, err := Open(p, "pw", "")
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(p, "")
	m.w, m.h, m.vault = 110, 30, v
	m.openForm(true, Item{}, sPass)
	key := func(k tea.KeyPressMsg) { mm, _ := m.Update(k); m = mm.(model) }
	key(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if !m.form.gen || len(m.form.genPw) != 20 {
		t.Fatalf("popup open %v, pw %q", m.form.gen, m.form.genPw)
	}
	key(tea.KeyPressMsg{Code: tea.KeyRight}) // length 21
	key(tea.KeyPressMsg{Code: tea.KeyDown})
	key(tea.KeyPressMsg{Code: tea.KeySpace}) // A-Z off
	if pw := m.form.genPw; len(pw) != 21 || strings.ContainsAny(pw, "ABCDEFGHJKLMNPQRSTUVWXYZ") {
		t.Fatalf("pw %q", pw)
	}
	pw := m.form.genPw
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.form.gen || !m.form.active || m.form.in[sPass].Value() != pw {
		t.Fatalf("popup %v, editor %v, password %q want %q", m.form.gen, m.form.active, m.form.in[sPass].Value(), pw)
	}
	_ = m.View() // draws without panicking
}

// Dragging the divider between the list and the pane resizes and saves the split.
func TestDragSplit(t *testing.T) {
	configHome = t.TempDir()
	p := newDB(t, false, entry("Title", "GitHub"))
	v, _ := Open(p, "pw", "")
	m := newModel(p, "")
	m.w, m.h, m.vault = 120, 30, v
	mouse := func(msg tea.MouseMsg) {
		t.Helper()
		if cmd := m.View().OnMouse(msg); cmd != nil {
			mm, _ := m.Update(cmd())
			m = mm.(model)
		}
	}
	lw := m.listW()
	mouse(tea.MouseClickMsg{X: lw + 1, Y: 10, Button: tea.MouseLeft})
	mouse(tea.MouseMotionMsg{X: 61, Y: 12, Button: tea.MouseLeft})
	mouse(tea.MouseReleaseMsg{X: 61, Y: 12, Button: tea.MouseLeft})
	if m.drag || m.listW() != 60 {
		t.Fatalf("drag %v, list width %d (was %d), want 60", m.drag, m.listW(), lw)
	}
	if loadConfig().ListFrac != m.cfg.ListFrac {
		t.Fatal("split not saved")
	}
	mouse(tea.MouseClickMsg{X: m.listW() + 1, Y: 10, Button: tea.MouseLeft})
	mouse(tea.MouseMotionMsg{X: 200, Y: 10, Button: tea.MouseLeft}) // past the edge: the pane keeps 40+
	if got := m.w - 2 - m.listW() - 1; got < 40 {
		t.Fatalf("pane squeezed to %d", got)
	}
}

// reload2 reopens the file and returns an error unless an entry titled title is there.
func reload2(t *testing.T, p, title string) error {
	t.Helper()
	v, err := Open(p, "pw", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.Find(title)
	return err
}

// d asks in the pane; y moves to the recycle bin, a delete inside the bin is
// permanent; any other key or click cancels.
func TestDeleteFlow(t *testing.T) {
	p := newDB(t, false, entry("Title", "GitHub"), entry("Title", "Mail"))
	v, _ := Open(p, "pw", "")
	m := newModel(p, "")
	m.w, m.h, m.vault = 110, 30, v
	m.openFolder("Work", "Work/GitHub")
	key := func(s string) {
		t.Helper()
		k := tea.KeyPressMsg{Code: rune(s[0]), Text: s}
		if s == "enter" {
			k = tea.KeyPressMsg{Code: tea.KeyEnter}
		}
		mm, _ := m.Update(k)
		m = mm.(model)
	}
	key("d")
	if m.delAsk != `Move "GitHub" to the recycle bin?` {
		t.Fatalf("ask %q", m.delAsk)
	}
	_ = m.View()
	key("x") // cancels
	if m.delAsk != "" || reload2(t, p, "GitHub") != nil {
		t.Fatal("cancel deleted or kept asking")
	}
	key("d")
	key("y")
	if reload2(t, p, "GitHub") == nil {
		t.Fatal("GitHub still findable")
	}
	if sel, _ := m.selected(); sel.Title() != "Mail" {
		t.Fatalf("selection after delete: %q", sel.Title())
	}

	// in the bin: permanent, by mouse
	m.openFolder("Recycle Bin", "Recycle Bin/GitHub")
	mm, _ := m.Update(hitMsg{"delete", tea.MouseLeft})
	m = mm.(model)
	if m.delAsk != `Delete "GitHub" permanently?` {
		t.Fatalf("ask %q", m.delAsk)
	}
	mm, _ = m.Update(hitMsg{"del:yes", tea.MouseLeft})
	m = mm.(model)
	if f, _ := m.vault.Folder("Recycle Bin"); len(f.G.Entries) != 0 {
		t.Fatal("not deleted from the bin")
	}

	// a folder, with its contents
	m.openFolder("", "Work")
	key("d")
	if m.delAsk != `Move "Work" and its 1 entry to the recycle bin?` {
		t.Fatalf("ask %q", m.delAsk)
	}
	key("enter")
	if _, ok := m.vault.Folder("Recycle Bin/Work"); !ok {
		t.Fatal("Work not in the bin")
	}

	// search leaves the bin out
	m.search.SetValue("mail")
	m.refilter()
	if len(m.rows) != 0 {
		t.Fatalf("search found trashed entries: %d", len(m.rows))
	}

	// the bin itself: d and m refuse instead of asking
	m.openFolder("", "Recycle Bin")
	key("d")
	if m.delAsk != "" || !m.toastErr {
		t.Fatalf("asked to delete the bin: %q", m.delAsk)
	}
	key("m")
	if m.form.active {
		t.Fatal("picker opened to move the bin")
	}
}

// Custom attributes: loaded into the editor, added, protected, removed, saved.
func TestAttrEditor(t *testing.T) {
	p := newDB(t, false, entry("Title", "Bank", "PIN", "1234", "Memo", "line1\nline2"))
	v, _ := Open(p, "pw", "")
	m := newModel(p, "")
	m.w, m.h, m.vault = 110, 40, v
	m.openFolder("Work", "Work/Bank")
	key := func(k tea.KeyPressMsg) { mm, _ := m.Update(k); m = mm.(model) }
	typ := func(s string) {
		for _, r := range s {
			key(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	key(tea.KeyPressMsg{Code: 'e', Text: "e"})
	if len(m.form.attrs) != 2 || m.form.attrs[0].name.Value() != "PIN" {
		t.Fatalf("attrs %d", len(m.form.attrs))
	}
	_ = m.View()
	m.formFocus(sAddAttr)
	key(enter) // adds a row, focuses its name
	if len(m.form.attrs) != 3 || m.form.focus != sAttr0+4 {
		t.Fatalf("add: %d rows, focus %d", len(m.form.attrs), m.form.focus)
	}
	typ("Account")
	key(tea.KeyPressMsg{Code: tea.KeyTab})
	typ("42")
	key(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}) // protect
	m.formFocus(sAttr0)                               // PIN
	key(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}) // remove
	_ = m.View()
	key(enter)
	if m.form.confirm != "Save changes to Attributes?" {
		t.Fatalf("confirm %q err %q", m.form.confirm, m.form.err)
	}
	key(enter)
	v2, _ := Open(p, "pw", "")
	it, _ := v2.Find("Bank")
	want := []Attr{{"Memo", "line1\nline2", false}, {"Account", "42", true}}
	if got := it.Attrs(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("attrs %+v", got)
	}

	// a duplicate name is refused before asking
	sel, _ := m.selected()
	m.openForm(false, sel, sTitle)
	m.form.attrs[1].name.SetValue("Memo")
	key(enter)
	if m.form.confirm != "" || !strings.Contains(m.form.err, "twice") {
		t.Fatalf("confirm %q err %q", m.form.confirm, m.form.err)
	}
}

// Settings: change the master password (mismatch refused).
func TestSettingsPassword(t *testing.T) {
	p := newDB(t, true, entry("Title", "GitHub"))
	v, _ := Open(p, "pw", "")
	m := newModel(p, "")
	m.w, m.h, m.vault = 110, 40, v
	m.refilter()
	key := func(k tea.KeyPressMsg) { mm, _ := m.Update(k); m = mm.(model) }
	typ := func(s string) {
		for _, r := range s {
			key(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	key(tea.KeyPressMsg{Code: 's', Text: "s"})
	for range 4 {
		key(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	key(enter)
	if m.modal != modalPassword {
		t.Fatalf("modal %v", m.modal)
	}
	_ = m.View()
	typ("new")
	key(enter)
	typ("nwe")
	key(enter)
	if m.pwc == nil || m.pwc.err != "Passwords don't match" {
		t.Fatal("mismatch accepted")
	}
	typ("new")
	key(enter)
	if m.modal != modalSettings {
		t.Fatalf("dialog still open: %+v", m.pwc)
	}
	if _, err := Open(p, "new", ""); err != nil {
		t.Fatal("new password doesn't open it:", err)
	}
}

// m opens the folder picker; choosing moves the entry or folder and follows it.
// Out of the recycle bin the button says Restore.
func TestMoveAndRestore(t *testing.T) {
	p := newDB(t, false, entry("Title", "GitHub"))
	v, _ := Open(p, "pw", "")
	root, _ := v.Folder("")
	v.AddFolder(root.G, "Personal")
	m := newModel(p, "")
	m.w, m.h, m.vault = 110, 30, v
	key := func(k tea.KeyPressMsg) { mm, _ := m.Update(k); m = mm.(model) }
	pick := func(path string) {
		t.Helper()
		for i, f := range m.vault.Folders {
			if f.Path == path {
				mm, _ := m.Update(hitMsg{"f:pk:" + strconv.Itoa(i), tea.MouseLeft}) // select
				m = mm.(model)
				mm, _ = m.Update(hitMsg{"f:pk:" + strconv.Itoa(i), tea.MouseLeft}) // choose
				m = mm.(model)
				return
			}
		}
		t.Fatalf("no folder %q", path)
	}

	// entry: Work -> Personal
	m.openFolder("Work", "Work/GitHub")
	key(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if !m.form.picking || !m.form.moving {
		t.Fatal("picker not open")
	}
	_ = m.View()
	key(tea.KeyPressMsg{Code: tea.KeyEscape}) // cancel: back to the list
	if m.form.active {
		t.Fatal("esc left the picker open")
	}
	key(tea.KeyPressMsg{Code: 'm', Text: "m"})
	pick("Personal")
	if sel, _ := m.selected(); m.form.active || sel.Path() != "Personal/GitHub" {
		t.Fatalf("after move: picker %v, selected %q", m.form.active, sel.Path())
	}

	// folder: delete Personal, then restore it from the bin by mouse
	m.openFolder("", "Personal")
	key(tea.KeyPressMsg{Code: 'd', Text: "d"})
	key(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m.openFolder("Recycle Bin", "Recycle Bin/Personal")
	mm, _ := m.Update(hitMsg{"move", tea.MouseLeft})
	m = mm.(model)
	pick("")
	if _, err := m.vault.Find("Personal/GitHub"); err != nil || m.folder != "" {
		t.Fatalf("not restored: %v (folder %q)", err, m.folder)
	}
	if reload2(t, p, "Personal/GitHub") != nil {
		t.Fatal("restore not saved")
	}
}

// Settings → Key file: ^g writes one beside the database, ⏎ uses it; empty removes it.
func TestKeyFileDialog(t *testing.T) {
	p := newDB(t, true, entry("Title", "GitHub"))
	v, _ := Open(p, "pw", "")
	m := newModel(p, "")
	m.w, m.h, m.vault = 110, 40, v
	m.refilter()
	key := func(k tea.KeyPressMsg) { mm, _ := m.Update(k); m = mm.(model) }
	m.modal, m.setCur = modalSettings, 5
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.modal != modalKeyFile {
		t.Fatalf("modal %v", m.modal)
	}
	key(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	kf := strings.TrimSuffix(p, ".kdbx") + ".keyx"
	if m.pwc.err != "" || expandPath(m.pwc.in[0].Value()) != kf {
		t.Fatalf("generate: err %q path %q", m.pwc.err, m.pwc.in[0].Value())
	}
	_ = m.View()
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.modal != modalSettings || m.keyfile != kf {
		t.Fatalf("modal %v keyfile %q err %v", m.modal, m.keyfile, m.pwc)
	}
	if _, err := Open(p, "pw", kf); err != nil {
		t.Fatal("pw + new key file:", err)
	}
	// generating again doesn't overwrite: a -2 file
	m.openKeyFile()
	key(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if !strings.HasSuffix(m.pwc.in[0].Value(), "-2.keyx") {
		t.Fatalf("second key file %q", m.pwc.in[0].Value())
	}
	m.pwc.in[0].SetValue("")
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.modal != modalSettings || m.keyfile != "" {
		t.Fatalf("remove: modal %v keyfile %q", m.modal, m.keyfile)
	}
	if _, err := Open(p, "pw", ""); err != nil {
		t.Fatal("password only:", err)
	}
}
