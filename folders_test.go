package main

import "testing"

func TestFolderNavigation(t *testing.T) {
	p := newDB(t, false, entry("Title", "GitHub"), entry("Title", "Mail"))
	v, err := Open(p, "pw", "")
	if err != nil {
		t.Fatal(err)
	}
	work, _ := v.Folder("Work")
	if err := v.AddFolder(work.G, "Dev"); err != nil {
		t.Fatal(err)
	}
	m := newModel(p, "")
	m.w, m.h, m.vault = 100, 30, v
	m.refilter()
	kinds := func() (out []rowKind) {
		for _, r := range m.rows {
			out = append(out, r.kind)
		}
		return
	}
	if k := kinds(); len(k) != 1 || k[0] != rowFolder { // root: just the Work folder
		t.Fatalf("root rows %v", k)
	}
	m.activate() // open Work
	if k := kinds(); m.folder != "Work" || len(k) != 4 || k[0] != rowUp || k[1] != rowFolder || k[2] != rowEntry {
		t.Fatalf("Work rows %v in %q", k, m.folder)
	}
	m.cur = 0
	m.activate() // ".." back up, Work stays selected
	if r, _ := m.selectedRow(); m.folder != "" || r.kind != rowFolder || v.Folders[r.i].Path != "Work" {
		t.Fatalf("up: folder %q row %+v", m.folder, r)
	}
	m.search.SetValue("mail") // search spans folders, entries only
	m.refilter()
	if len(m.rows) != 1 || v.Items[m.rows[0].i].Title() != "Mail" {
		t.Fatalf("search rows %+v", m.rows)
	}
}

// Saving an entry into another folder moves the list there with the entry selected.
func TestFormMoveFollowsEntry(t *testing.T) {
	p := newDB(t, false, entry("Title", "GitHub"))
	v, _ := Open(p, "pw", "")
	root, _ := v.Folder("")
	if err := v.AddFolder(root.G, "Personal"); err != nil {
		t.Fatal(err)
	}
	m := newModel(p, "")
	m.w, m.h, m.vault = 100, 30, v
	m.openFolder("Work", "Work/GitHub")
	it, _ := m.selected()
	m.openForm(false, it, sTitle)
	m.form.dest = "Personal"
	mm, _ := m.submitForm() // asks
	mm, _ = mm.(model).submitForm()
	m = mm.(model)
	if sel, _ := m.selected(); m.folder != "Personal" || sel.Path() != "Personal/GitHub" {
		t.Fatalf("folder %q, selected %q", m.folder, sel.Path())
	}
}
