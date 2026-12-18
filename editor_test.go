package main

import (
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
