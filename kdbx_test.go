package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp"
	kp "github.com/tobischo/gokeepasslib/v3"
	w "github.com/tobischo/gokeepasslib/v3/wrappers"
)

// TestMain points HOME and the config dirs at a temp dir, so tests that unlock a
// database (which remembers it as "last opened") never touch the real config.
func TestMain(m *testing.M) {
	home, _ := os.MkdirTemp("", "kp-test-home")
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		os.Setenv(k, home)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// newDB writes a small database. kdbx4=true uses Argon2id (needs the vendored patch).
func newDB(t *testing.T, kdbx4 bool, entries ...kp.Entry) string {
	t.Helper()
	opts := []kp.DatabaseOption{}
	if kdbx4 {
		opts = append(opts, kp.WithDatabaseKDBXVersion4())
	}
	db := kp.NewDatabase(opts...)
	db.Credentials = kp.NewPasswordCredentials("pw")
	if kdbx4 {
		k := db.Header.FileHeaders.KdfParameters
		k.UUID, k.Memory, k.Iterations, k.Parallelism = kp.KdfArgon2id, 1<<20, 2, 1
	}
	g := kp.NewGroup()
	g.Name = "Root"
	sub := kp.NewGroup()
	sub.Name = "Work"
	sub.Entries = entries
	g.Groups = []kp.Group{sub}
	db.Content.Root = &kp.RootData{Groups: []kp.Group{g}}
	if err := db.LockProtectedEntries(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := kp.NewEncoder(&buf).Encode(db); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "t.kdbx")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func entry(vals ...string) kp.Entry {
	e := kp.NewEntry()
	for i := 0; i+1 < len(vals); i += 2 {
		e.Values = append(e.Values, kp.ValueData{Key: vals[i], Value: kp.V{Content: vals[i+1], Protected: w.NewBoolWrapper(vals[i] == "Password")}})
	}
	return e
}

func TestRoundTrip(t *testing.T) {
	for _, kdbx4 := range []bool{false, true} {
		p := newDB(t, kdbx4, entry("Title", "GitHub", "UserName", "me", "Password", "s3cret"))
		v, err := Open(p, "pw", "")
		if err != nil {
			t.Fatalf("kdbx4=%v open: %v", kdbx4, err)
		}
		if _, err := Open(p, "wrong", ""); err == nil {
			t.Fatal("wrong password accepted")
		}
		it, err := v.Find("Work/GitHub")
		if err != nil || it.Get("Password") != "s3cret" {
			t.Fatalf("find: %v %q", err, it.Get("Password"))
		}
		h := v.db.Header.FileHeaders
		seed, iv := bytes.Clone(h.MasterSeed), bytes.Clone(h.EncryptionIV)

		if err := v.Update(it, Fields{Title: "GitHub", UserName: "me", Password: "n3w", Notes: "a\nb"}, nil); err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(seed, h.MasterSeed) || bytes.Equal(iv, h.EncryptionIV) {
			t.Fatal("master seed / IV not regenerated on save")
		}
		if err := v.Add(v.Items[0].G, Fields{Title: "Mail", Password: "x"}); err != nil {
			t.Fatal(err)
		}

		v2, err := Open(p, "pw", "")
		if err != nil {
			t.Fatal("reopen:", err)
		}
		it, _ = v2.Find("GitHub")
		if it.Get("Password") != "n3w" || it.Get("Notes") != "a\nb" {
			t.Fatalf("edit not persisted: %+v", it.Fields())
		}
		if n := len(it.E.Histories[0].Entries); n != 1 || it.E.Histories[0].Entries[0].GetPassword() != "s3cret" {
			t.Fatalf("history: %d entries", n)
		}
		if _, err := v2.Find("Work/Mail"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p + ".bak"); err != nil {
			t.Fatal("no backup:", err)
		}

		// Another program (here v2) saves; v's view of the file is now stale and must refuse to write.
		it2, _ := v2.Find("Mail")
		if err := v2.Update(it2, Fields{Title: "Mail", Password: "y"}, nil); err != nil {
			t.Fatal(err)
		}
		it, _ = v.Find("GitHub")
		if err := v.Update(it, Fields{Title: "GitHub", Password: "clobber"}, nil); !errors.Is(err, ErrChanged) {
			t.Fatalf("expected ErrChanged, got %v", err)
		}
	}
}

// Fixtures: kpxc.kdbx was created by keepassxc-cli 2.7.11 (AES-KDF); argon2id.kdbx was
// written by kp and verified with `keepassxc-cli db-info` (KDF: Argon2id). Upstream
// gokeepasslib cannot open argon2id.kdbx - this is the regression test for the vendored patch.
func TestKeePassXCFixtures(t *testing.T) {
	cli := "/Applications/KeePassXC.app/Contents/MacOS/keepassxc-cli"
	if p, err := exec.LookPath("keepassxc-cli"); err == nil {
		cli = p
	}
	for _, name := range []string{"kpxc.kdbx", "argon2id.kdbx"} {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), name)
		os.WriteFile(p, b, 0o600)
		v, err := Open(p, "pw", "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		it, err := v.Find("Work/GitHub")
		if err != nil || it.Get("Password") != "s3cret" {
			t.Fatalf("%s: %v %q", name, err, it.Get("Password"))
		}
		if err := v.Update(it, Fields{Title: "GitHub", UserName: "me", Password: "fromkp"}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(cli); err != nil {
			continue // KeePassXC not installed: skip the read-back
		}
		cmd := exec.Command(cli, "show", "-q", "-s", "-a", "Password", p, "Work/GitHub")
		cmd.Stdin = strings.NewReader("pw\n")
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "fromkp" {
			t.Fatalf("%s: keepassxc-cli read-back: %v %q", name, err, out)
		}
	}
}

func TestTOTP(t *testing.T) {
	// RFC 6238 SHA1 vector: T=59 -> 94287082 (8 digits)
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	at := time.Unix(59, 0)
	cases := map[string]kp.Entry{
		"otpauth": entry("otp", "otpauth://totp/x?secret="+secret+"&digits=8&period=30"),
		"keeotp":  entry("otp", "key="+secret+"&size=8&step=30"),
		"legacy":  entry("TOTP Seed", secret, "TOTP Settings", "30;8"),
		"keepass": entry("TimeOtp-Secret-Base32", secret, "TimeOtp-Length", "8"),
	}
	for name, e := range cases {
		o, ok, err := Item{E: &e}.TOTP(at)
		if !ok || err != nil || o.Code != "94287082" || o.Left != 1 {
			t.Errorf("%s: %+v ok=%v err=%v", name, o, ok, err)
		}
	}
	e := entry("Title", "none")
	if _, ok, _ := (Item{E: &e}).TOTP(at); ok {
		t.Error("entry without TOTP reported one")
	}
}

func TestGenerate(t *testing.T) {
	if g := Generate(20); len(g) != 20 || g == Generate(20) {
		t.Fatal(g)
	}
}

func TestGenerateWith(t *testing.T) {
	o := GenOpts{Length: 40, Digits: true, Symbols: true, NoLookAlike: true}
	for range 50 {
		g := GenerateWith(o)
		if len(g) != 40 || strings.ContainsAny(g, "abcXYZ01") || !strings.ContainsAny(g, "23456789") || !strings.ContainsAny(g, "!@#$%^&*()-_=+[]{};:,.?") {
			t.Fatal(g)
		}
	}
	if g := GenerateWith(GenOpts{Length: 10}); len(g) != 10 || strings.Trim(g, "abcdefghijklmnopqrstuvwxyz") != "" {
		t.Fatalf("no groups should fall back to lower case: %q", g)
	}
}

func TestCreate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "new.kdbx")
	if err := Create(p, "pw"); err != nil {
		t.Fatal(err)
	}
	if err := Create(p, "other"); err == nil {
		t.Fatal("Create overwrote an existing database")
	}
	v, err := Open(p, "pw", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Items) != 0 {
		t.Fatalf("new database not empty: %d entries", len(v.Items))
	}
	if err := v.Add(nil, Fields{Title: "First", Password: "x"}); err != nil {
		t.Fatal(err)
	}
	cli := "/Applications/KeePassXC.app/Contents/MacOS/keepassxc-cli"
	if _, err := os.Stat(cli); err != nil {
		return
	}
	cmd := exec.Command(cli, "db-info", "-q", p)
	cmd.Stdin = strings.NewReader("pw\n")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Argon2id") || !strings.Contains(string(out), "Number of entries: 1") {
		t.Fatalf("keepassxc-cli db-info: %v\n%s", err, out)
	}
}

func TestFoldersAndOTP(t *testing.T) {
	p := newDB(t, true, entry("Title", "GitHub", "UserName", "me", "Password", "s3cret", "TOTP Seed", "OLDSEED", "TOTP Settings", "30;6"))
	v, err := Open(p, "pw", "")
	if err != nil {
		t.Fatal(err)
	}
	root, _ := v.Folder("")
	if err := v.AddFolder(root.G, "Banking"); err != nil {
		t.Fatal(err)
	}
	root, _ = v.Folder("")
	for _, bad := range []string{"banking", "a/b", " "} {
		if err := v.AddFolder(root.G, bad); err == nil {
			t.Fatalf("AddFolder(%q) accepted", bad)
		}
	}
	work, _ := v.Folder("Work")
	if err := v.RenameFolder(work, root.G, "Job"); err != nil {
		t.Fatal(err)
	}

	// set TOTP from a bare secret and move the entry to Banking in one save
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	otpURI, err := NormalizeOTP("gezd gnbv gy3t qojq gezd gnbv gy3t qojq", "GitHub", "me")
	if err != nil || !strings.HasPrefix(otpURI, "otpauth://totp/GitHub:me?") || !strings.Contains(otpURI, "secret="+secret) {
		t.Fatalf("NormalizeOTP: %q %v", otpURI, err)
	}
	if _, err := NormalizeOTP("not base32!", "x", ""); err == nil {
		t.Fatal("invalid secret accepted")
	}
	it, _ := v.Find("Job/GitHub")
	f := it.Fields()
	f.OTP = otpURI
	bank, _ := v.Folder("Banking")
	if err := v.Update(it, f, bank.G); err != nil {
		t.Fatal(err)
	}

	v2, err := Open(p, "pw", "")
	if err != nil {
		t.Fatal(err)
	}
	it, err = v2.Find("Banking/GitHub")
	if err != nil {
		t.Fatal(err)
	}
	if it.Get("TOTP Seed") != "" || it.Get("otp") != otpURI {
		t.Fatalf("legacy TOTP not replaced: seed=%q otp=%q", it.Get("TOTP Seed"), it.Get("otp"))
	}
	if _, ok := v2.Folder("Job"); !ok {
		t.Fatal("rename not persisted")
	}
	mine, _, _ := it.TOTP(time.Now())

	cli := "/Applications/KeePassXC.app/Contents/MacOS/keepassxc-cli"
	if _, err := os.Stat(cli); err != nil {
		return
	}
	cmd := exec.Command(cli, "show", "-q", "-t", p, "Banking/GitHub")
	cmd.Stdin = strings.NewReader("pw\n")
	out, err := cmd.CombinedOutput()
	after, _, _ := it.TOTP(time.Now()) // either side of a 30s boundary
	if got := strings.TrimSpace(string(out)); err != nil || got != mine.Code && got != after.Code {
		t.Fatalf("keepassxc-cli TOTP %q (err %v), kp %q/%q", out, err, mine.Code, after.Code)
	}
	cmd = exec.Command(cli, "ls", "-q", "-R", "-f", p)
	cmd.Stdin = strings.NewReader("pw\n")
	out, _ = cmd.CombinedOutput()
	for _, want := range []string{"Banking/GitHub", "Job/"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("keepassxc-cli ls missing %q:\n%s", want, out)
		}
	}
}

func TestReadOnly(t *testing.T) {
	p := newDB(t, false, entry("Title", "GitHub", "Password", "s3cret"))
	before, _ := os.ReadFile(p)
	os.Chmod(p, 0o400)
	v, err := Open(p, "pw", "")
	if err != nil {
		t.Fatal(err)
	}
	if !v.ReadOnly {
		t.Fatal("unwritable file not opened read-only")
	}
	it, _ := v.Find("GitHub")
	root, _ := v.Folder("")
	for name, err := range map[string]error{
		"update": v.Update(it, Fields{Title: "Changed"}, nil),
		"add":    v.Add(nil, Fields{Title: "New"}),
		"folder": v.AddFolder(root.G, "F"),
	} {
		if !errors.Is(err, ErrReadOnly) {
			t.Fatalf("%s: got %v, want ErrReadOnly", name, err)
		}
	}
	if it, _ := v.Find("GitHub"); it.Title() != "GitHub" || len(v.Items) != 1 || len(v.Folders) != 2 {
		t.Fatal("read-only write changed the in-memory database")
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(before, after) {
		t.Fatal("read-only vault changed the file")
	}
}

func TestOTPSettingsRoundTrip(t *testing.T) {
	const secret = "JBSWY3DPEHPK3PXP"
	custom := OTPSettings{Secret: secret, Algorithm: otp.AlgorithmSHA256, Period: 60, Digits: 8}
	steam := OTPSettings{Secret: secret, Algorithm: otp.AlgorithmSHA1, Period: 30, Digits: 6, Steam: true}
	for name, want := range map[string]OTPSettings{"custom": custom, "steam": steam, "default": {Secret: secret, Algorithm: otp.AlgorithmSHA1, Period: 30, Digits: 6}} {
		uri, err := want.URI("Site", "me")
		if err != nil {
			t.Fatal(name, err)
		}
		got, ok := otpOf(uri)
		if !ok || got.Secret != want.Secret || got.Algorithm != want.Algorithm || got.Period != want.Period || got.Steam != want.Steam || !want.Steam && got.Digits != want.Digits {
			t.Fatalf("%s: %+v -> %s -> %+v", name, want, uri, got)
		}
	}
	if code, _ := steam.Code(time.Now()); len(code.Code) != 5 {
		t.Fatalf("steam code %q", code.Code)
	}

	// KeePassXC must produce the same code for custom settings.
	cli := "/Applications/KeePassXC.app/Contents/MacOS/keepassxc-cli"
	if _, err := os.Stat(cli); err != nil {
		return
	}
	uri, _ := custom.URI("Site", "me")
	p := newDB(t, true, entry("Title", "Site", "otp", uri))
	before, _ := custom.Code(time.Now())
	cmd := exec.Command(cli, "show", "-q", "-t", p, "Work/Site")
	cmd.Stdin = strings.NewReader("pw\n")
	out, err := cmd.CombinedOutput()
	after, _ := custom.Code(time.Now())
	if got := strings.TrimSpace(string(out)); err != nil || got != before.Code && got != after.Code {
		t.Fatalf("keepassxc-cli %q (%v), kp %q/%q", out, err, before.Code, after.Code)
	}
}
