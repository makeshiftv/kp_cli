package main

import (
	"fmt"
	"strings"

	"github.com/sahilm/fuzzy"
)

// ---------- list rows ----------

type rowKind int

const (
	rowEntry  rowKind = iota
	rowFolder         // a subfolder of the current folder
	rowUp             // ".." back to the parent
)

// row is one list line; i indexes vault.Items (entries) or vault.Folders (folders).
type row struct {
	kind rowKind
	i    int
}

// refilter rebuilds the list: the current folder's contents, or with a search
// query, fuzzy hits across every folder (search ignores folder navigation).
func (m *model) refilter() {
	v := m.vault
	m.rows = m.rows[:0]
	m.cur, m.off, m.reveal = 0, 0, false
	if q := strings.TrimSpace(m.search.Value()); q != "" {
		hay := make([]string, len(v.Items))
		for i, it := range v.Items {
			if !it.Trashed { // the recycle bin is left out of search, as in KeePassXC
				hay[i] = it.Title() + " " + it.Get("UserName") + " " + it.Group + " " + it.Get("URL")
			}
		}
		for _, r := range fuzzy.Find(q, hay) {
			m.rows = append(m.rows, row{rowEntry, r.Index})
		}
		return
	}
	if _, ok := v.Folder(m.folder); !ok {
		m.folder = "" // renamed or gone
	}
	if m.folder != "" {
		m.rows = append(m.rows, row{kind: rowUp})
	}
	for i, f := range v.Folders {
		if f.Path != "" && f.Parent() == m.folder {
			m.rows = append(m.rows, row{rowFolder, i})
		}
	}
	for i, it := range v.Items {
		if it.Group == m.folder {
			m.rows = append(m.rows, row{rowEntry, i})
		}
	}
}

// refresh rebuilds the list after the vault changed, keeping the cursor where it was.
func (m *model) refresh() {
	cur := m.cur
	m.refilter()
	m.cur = min(cur, max(len(m.rows)-1, 0))
	m.clampScroll()
}

func (m model) selectedRow() (row, bool) {
	if m.vault == nil || m.cur >= len(m.rows) {
		return row{}, false
	}
	return m.rows[m.cur], true
}

// targetFolder is the folder a folder/up row points at.
func (m model) targetFolder(r row) Folder {
	if r.kind == rowUp {
		f, _ := m.vault.Folder(parentPath(m.folder))
		return f
	}
	return m.vault.Folders[r.i]
}

func parentPath(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

// openFolder navigates to path and selects `focus` (an entry or folder path) if given.
func (m *model) openFolder(path, focus string) {
	m.folder, m.detail = path, false
	if m.search.Value() != "" {
		m.search.SetValue("")
		m.searching = false
		m.search.Blur()
	}
	m.refilter()
	m.selectPath(focus)
}

func (m *model) goUp() {
	if m.folder != "" {
		m.openFolder(parentPath(m.folder), m.folder) // keep the folder we left selected
	}
}

// activate is enter / click on the selected row.
func (m *model) activate() {
	r, ok := m.selectedRow()
	switch {
	case !ok:
	case r.kind == rowUp:
		m.goUp()
	case r.kind == rowFolder:
		m.openFolder(m.vault.Folders[r.i].Path, "")
	case m.narrow():
		m.detail = true
	}
}

// selectPath selects the row for an entry path or folder path.
func (m *model) selectPath(p string) {
	for i, r := range m.rows {
		if r.kind == rowEntry && m.vault.Items[r.i].Path() == p || r.kind == rowFolder && m.vault.Folders[r.i].Path == p {
			m.cur = i
			m.clampScroll()
			return
		}
	}
}

// askDelete asks, in the detail pane, to delete the selected entry or folder.
func (m *model) askDelete() {
	r, ok := m.selectedRow()
	if !ok || r.kind == rowUp {
		return
	}
	v := m.vault
	var name, what string
	var trashed bool
	if r.kind == rowEntry {
		it := v.Items[r.i]
		name, trashed = it.Title(), it.Trashed
	} else {
		f := v.Folders[r.i]
		if v.IsBin(f.G) {
			m.flash("The recycle bin can't be deleted · delete what's in it instead", true)
			return
		}
		name, trashed = f.Name(), f.Trashed
		if c := m.folderCounts(f.Path); c != "empty" {
			what = " and its " + c
		}
	}
	if !trashed {
		m.delAsk = fmt.Sprintf("Move %q%s to the recycle bin?", name, what)
	} else {
		m.delAsk = fmt.Sprintf("Delete %q%s permanently?", name, what)
	}
	if m.narrow() {
		m.detail = true
	}
}

// openMove picks a folder to move the selected entry or folder to (out of the
// recycle bin, too); the picker takes over the pane, as in the editor.
func (m *model) openMove() {
	r, ok := m.selectedRow()
	if !ok || r.kind == rowUp {
		return
	}
	f := &form{active: true, moving: true}
	if r.kind == rowEntry {
		f.item = m.vault.Items[r.i]
		f.dest = f.item.Group
	} else {
		fo := m.vault.Folders[r.i]
		if m.vault.IsBin(fo.G) {
			m.flash("The recycle bin can't be moved", true)
			return
		}
		f.mvFolder, f.dest = &fo, fo.Parent()
	}
	m.form, m.prompt.active = f, false
	m.openPicker()
	if m.narrow() {
		m.detail = true
	}
}

// doMove moves what openMove picked for into vault.Folders[i] and follows it there.
func (m *model) doMove(i int) {
	f, v := m.form, m.vault
	m.form = &form{}
	if i < 0 || i >= len(v.Folders) {
		return
	}
	dest := v.Folders[i]
	var err error
	var name string
	if f.mvFolder != nil {
		name = f.mvFolder.G.Name
		err = v.MoveFolder(*f.mvFolder, dest.G)
	} else {
		name = f.item.Title()
		err = v.Update(f.item, f.item.Fields(), dest.G)
	}
	if err != nil {
		m.refresh()
		m.flash("Move failed: "+err.Error(), true)
		return
	}
	if m.search.Value() == "" {
		m.openFolder(dest.Path, pathOf(dest.Path, name))
	} else {
		m.refilter()
		m.selectPath(pathOf(dest.Path, name))
	}
	m.flash("✓ Moved "+name+" to "+displayPath(dest.Path), false)
}

// doDelete deletes what askDelete asked about; the selection stays in place.
func (m *model) doDelete() {
	m.delAsk = ""
	r, ok := m.selectedRow()
	if !ok || r.kind == rowUp {
		return
	}
	v := m.vault
	var err error
	var name string
	var recycled bool
	if r.kind == rowEntry {
		it := v.Items[r.i]
		name, recycled = it.Title(), !it.Trashed
		err = v.DeleteEntry(it)
	} else {
		f := v.Folders[r.i]
		name, recycled = f.Name(), !f.Trashed
		err = v.DeleteFolder(f)
	}
	m.refresh()
	m.detail = false
	switch {
	case err != nil:
		m.flash("Delete failed: "+err.Error(), true)
	case recycled:
		m.flash("✓ Moved "+name+" to the recycle bin", false)
	default:
		m.flash("✓ Deleted "+name, false)
	}
}

func (m model) folderCounts(path string) string {
	var entries, folders int
	for _, it := range m.vault.Items {
		if it.Group == path {
			entries++
		}
	}
	for _, f := range m.vault.Folders {
		if f.Path != "" && f.Parent() == path {
			folders++
		}
	}
	if entries+folders == 0 {
		return "empty"
	}
	var parts []string
	if entries > 0 {
		parts = append(parts, plural(entries, "entry", "entries"))
	}
	if folders > 0 {
		parts = append(parts, plural(folders, "folder", "folders"))
	}
	return strings.Join(parts, " · ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// displayPath is "Root / Work / Dev".
func displayPath(p string) string {
	if p == "" {
		return "Root"
	}
	return "Root / " + strings.ReplaceAll(p, "/", " / ")
}
