package main

// Benchmarks behind docs/research/profiling.md. Run: go test -run '^$' -bench . -benchmem

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	kp "github.com/tobischo/gokeepasslib/v3"
	w "github.com/tobischo/gokeepasslib/v3/wrappers"
)

var benchSizes = []int{100, 1000, 10000}

// bigVault is a vault of n entries spread over n/50+1 folders, created at kp's
// default KDF cost, opened, then filled in memory.
func bigVault(b testing.TB, n int) *Vault {
	b.Helper()
	p := filepath.Join(b.TempDir(), "big.kdbx")
	if err := Create(p, "pw"); err != nil {
		b.Fatal(err)
	}
	v, err := Open(p, "pw", "")
	if err != nil {
		b.Fatal(err)
	}
	root := &v.db.Content.Root.Groups[0]
	for f := 0; f <= n/50; f++ {
		g := kp.NewGroup()
		g.Name = fmt.Sprintf("Folder %03d", f)
		root.Groups = append(root.Groups, g)
	}
	for i := range n {
		g := &root.Groups[i%len(root.Groups)]
		e := kp.NewEntry()
		for _, kv := range [][2]string{
			{"Title", fmt.Sprintf("Site %05d", i)}, {"UserName", fmt.Sprintf("user%d@example.com", i)},
			{"Password", Generate(20)}, {"URL", fmt.Sprintf("https://site%d.example.com/login", i)},
			{"Notes", "some notes here"},
		} {
			e.Values = append(e.Values, kp.ValueData{Key: kv[0], Value: kp.V{Content: kv[1], Protected: w.NewBoolWrapper(kv[0] == "Password")}})
		}
		g.Entries = append(g.Entries, e)
	}
	v.reindex()
	return v
}

func benchModel(b *testing.B, n, wd, ht int) model {
	v := bigVault(b, n)
	m := newModel(v.Path, "")
	m.w, m.h = wd, ht
	m.vault = v
	m.refilter()
	return m
}

func BenchmarkOpen(b *testing.B) {
	for _, name := range []string{"kpxc.kdbx", "argon2id.kdbx"} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if _, err := Open(filepath.Join("testdata", name), "pw", ""); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkSave(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			v := bigVault(b, n)
			if err := v.Save(); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if err := v.Save(); err != nil {
					b.Fatal(err)
				}
			}
			st, _ := os.Stat(v.Path)
			b.ReportMetric(float64(st.Size())/1024, "KiB-file")
		})
	}
}

func BenchmarkReindex(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			v := bigVault(b, n)
			for b.Loop() {
				v.reindex()
			}
		})
	}
}

// one keystroke in the search box = one refilter over every entry
func BenchmarkSearch(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			m := benchModel(b, n, 160, 48)
			m.search.SetValue("site12")
			for b.Loop() {
				m.refilter()
			}
		})
	}
}

func BenchmarkFolderList(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			m := benchModel(b, n, 160, 48)
			m.folder = "Folder 001"
			for b.Loop() {
				m.refilter()
			}
		})
	}
}

// a full frame of the main screen: list + detail pane
func BenchmarkViewMain(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			m := benchModel(b, n, 160, 48)
			for b.Loop() {
				_ = m.View()
			}
		})
	}
}

// what one ↓ costs end to end: Update, then the frame bubbletea renders
func BenchmarkKeyDown(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var tm tea.Model = benchModel(b, n, 160, 48)
			down := tea.KeyPressMsg{Code: tea.KeyDown}
			for b.Loop() {
				tm, _ = tm.Update(down)
				_ = tm.View()
			}
		})
	}
}

// the once-a-second tick re-renders even when idle
func BenchmarkIdleTick(b *testing.B) {
	m := benchModel(b, 1000, 160, 48)
	var tm tea.Model = m
	for b.Loop() {
		tm, _ = tm.Update(tickMsg(time.Now()))
		_ = tm.View()
	}
}

func BenchmarkViewUnlock(b *testing.B) {
	m := newModel("testdata/kpxc.kdbx", "")
	m.w, m.h = 160, 48
	for b.Loop() {
		_ = m.View()
	}
}
