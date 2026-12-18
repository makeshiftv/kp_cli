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
			hay[i] = it.Title() + " " + it.Get("UserName") + " " + it.Group + " " + it.Get("URL")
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
