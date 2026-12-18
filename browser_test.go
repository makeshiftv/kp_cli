package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBrowser(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"b.KDBX", "a.kdbx", "notes.txt", ".hidden.kdbx", "sub/inner.kdbx"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o700)
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600)
	}
	names := func(b browser) (out []string) {
		for _, r := range b.rows {
			out = append(out, r.name)
		}
		return
	}
	check := func(b browser, want ...string) {
		t.Helper()
		b.load(dir)
		if got := names(b); !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	check(browser{target: 0}, "sub", "a.kdbx", "b.KDBX") // dirs first, .kdbx only, no dotfiles
	check(browser{target: 0, allFiles: true}, "sub", "a.kdbx", "b.KDBX", "notes.txt")
	check(browser{target: 0, hidden: true}, "sub", ".hidden.kdbx", "a.kdbx", "b.KDBX")
	check(browser{target: 1}, "sub", "a.kdbx", "b.KDBX", "notes.txt") // key file: any file
	check(browser{dirsOnly: true}, "sub")

	// open mode: enter a folder, pick a file, go back up keeps the folder selected
	m := newModel("", "")
	m.start.in[0].SetValue(filepath.Join(dir, "a.kdbx"))
	m.openBrowser(0)
	if m.br.dir != dir {
		t.Fatalf("browser started in %s", m.br.dir)
	}
	m.brActivate(0) // "sub"
	if m.br.dir != filepath.Join(dir, "sub") {
		t.Fatalf("did not enter sub: %s", m.br.dir)
	}
	m.brUp()
	if m.br.rows[m.br.cur].name != "sub" {
		t.Fatal("up did not reselect the folder we came from")
	}
	m.brActivate(1) // a.kdbx
	if m.br.open || expandPath(m.start.in[0].Value()) != filepath.Join(dir, "a.kdbx") {
		t.Fatalf("pick: open=%v value=%q", m.br.open, m.start.in[0].Value())
	}

	// create mode: choosing a folder keeps the typed file name
	m.startMode(true)
	m.start.in[0].SetValue("~/mine")
	m.openBrowser(0)
	m.br.load(filepath.Join(dir, "sub"))
	m.useFolder()
	if got := expandPath(m.start.in[0].Value()); got != filepath.Join(dir, "sub", "mine") {
		t.Fatalf("useFolder: %s", got)
	}
}

func TestBrowserRemembersFolder(t *testing.T) {
	dir := t.TempDir()
	m := newModel("", "")
	m.openBrowser(0) // empty field: starts at home or the last folder
	m.br.load(dir)
	m.closeBrowser() // what esc / Cancel / picking all call
	m.openBrowser(0)
	if m.br.dir != dir {
		t.Fatalf("reopened in %s, want %s", m.br.dir, dir)
	}
	if loadConfig().BrowseDir != dir {
		t.Fatal("browse folder not saved to config")
	}
}
