package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	kp "github.com/tobischo/gokeepasslib/v3"
	w "github.com/tobischo/gokeepasslib/v3/wrappers"
)

// ErrChanged means the file on disk changed since we opened it (e.g. KeePassXC saved it).
// KeePassXC has no per-database lock file, so this check is all that prevents clobbering.
var ErrChanged = errors.New("database was modified by another program; reopen it before saving")

// ErrReadOnly is returned by every write when the vault was opened read-only.
var ErrReadOnly = errors.New("database is open read-only")

// Vault is an unlocked database. Entry values are plaintext in memory (gokeepasslib
// keeps them as Go strings, so zeroing is not possible; drop the Vault to lock).
type Vault struct {
	Path     string
	ReadOnly bool // set by the caller, or by Open when the file isn't writable
	Items    []Item
	Folders  []Folder // root first, then by path
	db       *kp.Database
	diskSum  [32]byte
}

// Folder is a KeePass group. Like Item, its pointer is only valid until the next reindex.
type Folder struct {
	G    *kp.Group
	Path string // "" for the root group, else "Work/Dev"
}

// Name is the display name; the root shows as "Root" whatever it is called.
func (f Folder) Name() string {
	if f.Path == "" {
		return "Root"
	}
	return f.G.Name
}

// Parent is the folder path one level up ("" for top-level folders and the root).
func (f Folder) Parent() string {
	if i := strings.LastIndex(f.Path, "/"); i >= 0 {
		return f.Path[:i]
	}
	return ""
}

// Folder looks a folder up by path.
func (v *Vault) Folder(path string) (Folder, bool) {
	for _, f := range v.Folders {
		if f.Path == path {
			return f, true
		}
	}
	return Folder{}, false
}

// Item is a flattened view of one entry. Pointers go into the db tree and are
// invalidated by any structural change; reindex() rebuilds them.
type Item struct {
	E     *kp.Entry
	G     *kp.Group
	Group string // "Work/Dev", empty for entries directly in the root group
}

func (it Item) Title() string { return it.E.GetTitle() }
func (it Item) Get(k string) string {
	return it.E.GetContent(k)
}

// Path is "Group/Sub/Title", the same addressing keepassxc-cli uses (minus the leading /).
func (it Item) Path() string {
	if it.Group == "" {
		return it.Title()
	}
	return it.Group + "/" + it.Title()
}

// Create writes a new empty KDBX 4 database: ChaCha20 + Argon2id at KeePassXC's
// default cost (64 MiB, 10 iterations; gokeepasslib's own default is 1 MiB / 2).
// It never overwrites an existing file.
func Create(path, password string) error {
	db := kp.NewDatabase(kp.WithDatabaseKDBXVersion4())
	db.Credentials = kp.NewPasswordCredentials(password)
	k := db.Header.FileHeaders.KdfParameters
	k.UUID, k.Memory, k.Iterations, k.Parallelism = kp.KdfArgon2id, 64<<20, 10, 2
	root := kp.NewGroup()
	root.Name = "Root"
	db.Content.Root.Groups = []kp.Group{root} // drop the library's "Sample Entry"
	db.Content.Meta.DatabaseName = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if err := db.LockProtectedEntries(); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := kp.NewEncoder(&buf).Encode(db); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// expandPath resolves "~/" and makes the path absolute.
func expandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[1:])
		}
	}
	if abs, err := filepath.Abs(p); err == nil && p != "" {
		return abs
	}
	return p
}

func Open(path, password, keyfile string) (*Vault, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var creds *kp.DBCredentials
	switch {
	case keyfile != "" && password == "":
		creds, err = kp.NewKeyCredentials(keyfile)
	case keyfile != "":
		creds, err = kp.NewPasswordAndKeyCredentials(password, keyfile)
	default:
		creds = kp.NewPasswordCredentials(password)
	}
	if err != nil {
		return nil, fmt.Errorf("key file: %w", err)
	}
	db := kp.NewDatabase()
	db.Credentials = creds
	if err := kp.NewDecoder(bytes.NewReader(raw)).Decode(db); err != nil {
		return nil, fmt.Errorf("cannot open database (wrong password or key file?): %w", err)
	}
	if err := db.UnlockProtectedEntries(); err != nil {
		return nil, err
	}
	v := &Vault{Path: path, db: db, diskSum: sha256.Sum256(raw)}
	if f, err := os.OpenFile(path, os.O_WRONLY, 0); err != nil {
		v.ReadOnly = true // no write permission (or locked by the OS): browse only
	} else {
		f.Close()
	}
	v.reindex()
	return v, nil
}

func (v *Vault) Name() string { return filepath.Base(v.Path) }

func (v *Vault) reindex() {
	v.Items = v.Items[:0]
	v.Folders = v.Folders[:0]
	meta := v.db.Content.Meta
	var walk func(g *kp.Group, path string)
	walk = func(g *kp.Group, path string) {
		if meta != nil && meta.RecycleBinEnabled.Bool && !meta.RecycleBinUUID.IsZero() && g.UUID.Compare(meta.RecycleBinUUID) {
			return // same as keepassxc-cli search: trash is not listed
		}
		v.Folders = append(v.Folders, Folder{G: g, Path: path})
		for i := range g.Entries {
			v.Items = append(v.Items, Item{E: &g.Entries[i], G: g, Group: path})
		}
		for i := range g.Groups {
			sub := g.Groups[i].Name
			if path != "" {
				sub = path + "/" + sub
			}
			walk(&g.Groups[i], sub)
		}
	}
	for i := range v.db.Content.Root.Groups {
		walk(&v.db.Content.Root.Groups[i], "") // root group name is not part of paths
	}
	slices.SortStableFunc(v.Items, func(a, b Item) int {
		return strings.Compare(strings.ToLower(a.Path()), strings.ToLower(b.Path()))
	})
	slices.SortStableFunc(v.Folders, func(a, b Folder) int {
		return strings.Compare(strings.ToLower(a.Path), strings.ToLower(b.Path))
	})
}

// Find resolves an exact path, else a unique case-insensitive title.
func (v *Vault) Find(q string) (Item, error) {
	q = strings.TrimPrefix(q, "/")
	var byTitle []Item
	for _, it := range v.Items {
		if it.Path() == q {
			return it, nil
		}
		if strings.EqualFold(it.Title(), q) {
			byTitle = append(byTitle, it)
		}
	}
	switch len(byTitle) {
	case 1:
		return byTitle[0], nil
	case 0:
		return Item{}, fmt.Errorf("no entry %q", q)
	}
	var paths []string
	for _, it := range byTitle {
		paths = append(paths, it.Path())
	}
	return Item{}, fmt.Errorf("%q is ambiguous: %s", q, strings.Join(paths, ", "))
}

// Fields is what the UI can edit. Everything else on the entry is left untouched.
// OTP is the raw `otp` attribute (KeePassXC stores an otpauth:// URI there).
type Fields struct {
	Title, UserName, Password, URL, Notes, OTP string
	RemoveOTP                                  bool // drop TOTP in every format (otp, legacy TOTP Seed/Settings, TimeOtp-*)
}

func (it Item) Fields() Fields {
	return Fields{Title: it.Get("Title"), UserName: it.Get("UserName"), Password: it.Get("Password"),
		URL: it.Get("URL"), Notes: it.Get("Notes"), OTP: it.Get("otp")}
}

// Update pushes the current entry state into history (as KeePassXC does), applies f,
// moves the entry to folder `to` if that differs from where it is, and saves.
func (v *Vault) Update(it Item, f Fields, to *kp.Group) error {
	if v.ReadOnly {
		return ErrReadOnly // refuse before touching the in-memory tree
	}
	changed := it.Fields() != f
	moved := to != nil && to != it.G
	if !changed && !moved {
		return nil
	}
	e := it.E
	now := w.Now()
	if changed {
		old := e.Clone()
		old.Histories = nil
		if len(e.Histories) == 0 {
			e.Histories = []kp.History{{}}
		}
		h := &e.Histories[0]
		h.Entries = append(h.Entries, old)
		if max := v.db.Content.Meta.HistoryMaxItems; max >= 0 && int64(len(h.Entries)) > max {
			h.Entries = h.Entries[int64(len(h.Entries))-max:]
		}
		applyFields(e, f)
		e.Times.LastModificationTime = &now
	}
	if moved {
		i := slices.IndexFunc(it.G.Entries, func(x kp.Entry) bool { return x.UUID.Compare(e.UUID) })
		moving := *e
		moving.Times.LocationChanged = &now
		it.G.Entries = slices.Delete(it.G.Entries, i, i+1) // e is invalid from here
		to.Entries = append(to.Entries, moving)
	}
	return v.saveAndReindex()
}

// AddFolder creates folder `name` inside parent and saves.
func (v *Vault) AddFolder(parent *kp.Group, name string) error {
	if v.ReadOnly {
		return ErrReadOnly // refuse before touching the in-memory tree
	}
	name = strings.TrimSpace(name)
	if err := checkFolderName(parent, name, nil); err != nil {
		return err
	}
	g := kp.NewGroup()
	g.Name = name
	g.IconID = 48 // KeePassXC's folder icon
	parent.Groups = append(parent.Groups, g)
	return v.saveAndReindex()
}

// RenameFolder renames f (parent is its parent group, nil for the root) and saves.
func (v *Vault) RenameFolder(f Folder, parent *kp.Group, name string) error {
	if v.ReadOnly {
		return ErrReadOnly // refuse before touching the in-memory tree
	}
	name = strings.TrimSpace(name)
	if name == f.G.Name {
		return nil
	}
	if err := checkFolderName(parent, name, f.G); err != nil {
		return err
	}
	f.G.Name = name
	now := w.Now()
	f.G.Times.LastModificationTime = &now
	return v.saveAndReindex()
}

func checkFolderName(parent *kp.Group, name string, self *kp.Group) error {
	switch {
	case name == "":
		return errors.New("folder name is empty")
	case strings.Contains(name, "/"):
		return errors.New(`folder name can't contain "/"`)
	}
	if parent != nil {
		for i := range parent.Groups {
			if g := &parent.Groups[i]; g != self && strings.EqualFold(g.Name, name) {
				return fmt.Errorf("%q already exists here", name)
			}
		}
	}
	return nil
}

// NormalizeOTP turns a typed secret (default settings) or otpauth:// URI into
// the `otp` attribute value KeePassXC writes. Empty input means "no TOTP".
func NormalizeOTP(in, title, user string) (string, error) {
	if strings.TrimSpace(in) == "" {
		return "", nil
	}
	s := DefaultOTP()
	s.Secret = in
	return s.URI(title, user)
}

// Add creates an entry in group g (nil = root group) and saves.
func (v *Vault) Add(g *kp.Group, f Fields) error {
	if v.ReadOnly {
		return ErrReadOnly // refuse before touching the in-memory tree
	}
	if g == nil {
		g = &v.db.Content.Root.Groups[0]
	}
	e := kp.NewEntry()
	applyFields(&e, f)
	g.Entries = append(g.Entries, e)
	return v.saveAndReindex()
}

func applyFields(e *kp.Entry, f Fields) {
	setValue(e, "Title", f.Title, false)
	setValue(e, "UserName", f.UserName, false)
	setValue(e, "Password", f.Password, true)
	setValue(e, "URL", f.URL, false)
	setValue(e, "Notes", f.Notes, false)
	if f.RemoveOTP {
		e.Values = slices.DeleteFunc(e.Values, func(v kp.ValueData) bool {
			return v.Key == "otp" || v.Key == "TOTP Seed" || v.Key == "TOTP Settings" || strings.HasPrefix(v.Key, "TimeOtp-")
		})
		return
	}
	switch prev := e.GetContent("otp"); {
	case f.OTP == "":
		e.Values = slices.DeleteFunc(e.Values, func(v kp.ValueData) bool { return v.Key == "otp" })
	case f.OTP != prev:
		setValue(e, "otp", f.OTP, true)
		// a new secret must win: legacy attributes take priority over otp in KeePassXC
		e.Values = slices.DeleteFunc(e.Values, func(v kp.ValueData) bool { return v.Key == "TOTP Seed" || v.Key == "TOTP Settings" })
	}
}

// setValue keeps an existing Protected flag; new values get `protect`.
func setValue(e *kp.Entry, key, val string, protect bool) {
	if i := e.GetIndex(key); i >= 0 {
		e.Values[i].Value.Content = val
		return
	}
	e.Values = append(e.Values, kp.ValueData{Key: key, Value: kp.V{Content: val, Protected: w.NewBoolWrapper(protect)}})
}

func (v *Vault) saveAndReindex() error {
	err := v.Save()
	v.reindex() // the tree changed in memory either way
	return err
}

// Save writes the database safely:
//  1. refuse if the file changed on disk since open/last save,
//  2. fresh master seed / IV / KDF salt (gokeepasslib reuses them; with ChaCha20
//     that is key+nonce reuse - the KDBX spec and KeePassXC regenerate every save),
//  3. encode in memory, write temp file in the same dir, fsync,
//  4. keep the previous file as <name>.bak, rename temp over the original.
func (v *Vault) Save() error {
	if v.ReadOnly {
		return ErrReadOnly
	}
	cur, err := os.ReadFile(v.Path)
	if err != nil {
		return err
	}
	if sha256.Sum256(cur) != v.diskSum {
		return ErrChanged
	}

	h := v.db.Header.FileHeaders
	rand.Read(h.MasterSeed)
	rand.Read(h.EncryptionIV)
	if h.KdfParameters != nil {
		rand.Read(h.KdfParameters.Salt[:])
	} else {
		rand.Read(h.TransformSeed)
	}

	var buf bytes.Buffer
	if err := v.db.LockProtectedEntries(); err != nil {
		return err
	}
	encErr := kp.NewEncoder(&buf).Encode(v.db)
	if err := v.db.UnlockProtectedEntries(); err != nil {
		return err
	}
	if encErr != nil {
		return encErr
	}

	mode := os.FileMode(0o600)
	if st, err := os.Stat(v.Path); err == nil {
		mode = st.Mode().Perm()
	}
	if err := os.WriteFile(v.Path+".bak", cur, mode); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(v.Path), ".kp-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// ponytail: os.Rename is atomic on Unix only; on Windows a crash mid-rename leaves .bak as the copy to restore.
	if err := os.Rename(tmp.Name(), v.Path); err != nil {
		return err
	}
	v.diskSum = sha256.Sum256(buf.Bytes())
	return nil
}

// OTP is a generated TOTP code and how long it stays valid.
type OTP struct {
	Code         string
	Left, Period int
}

// OTPSettings mirrors KeePassXC's "Set up TOTP" dialog: a secret plus
// Default (RFC 6238: SHA-1, 30 s, 6 digits), Steam, or custom settings.
type OTPSettings struct {
	Secret    string
	Algorithm otp.Algorithm
	Period    int
	Digits    int
	Steam     bool
}

func DefaultOTP() OTPSettings {
	return OTPSettings{Algorithm: otp.AlgorithmSHA1, Period: 30, Digits: 6}
}

// IsDefault reports RFC 6238 defaults (what KeePassXC calls "Default settings").
func (s OTPSettings) IsDefault() bool {
	return !s.Steam && s.Algorithm == otp.AlgorithmSHA1 && s.Period == 30 && s.Digits == 6
}

// OTPSettings reads the entry's TOTP in every format KeePassXC reads, in its
// priority order: legacy `TOTP Seed`/`TOTP Settings`, then `otp` (otpauth:// or
// KeeOtp), then KeePass 2 `TimeOtp-*`.
func (it Item) OTPSettings() (OTPSettings, bool, error) {
	s := DefaultOTP()
	if seed := it.Get("TOTP Seed"); seed != "" {
		s.Secret = seed
		step, digits, _ := strings.Cut(it.Get("TOTP Settings"), ";")
		s.Period = atoi(step, 30)
		if digits == "S" {
			s.Steam = true
		} else {
			s.Digits = atoi(digits, 6)
		}
	} else if raw := strings.TrimSpace(it.Get("otp")); strings.HasPrefix(raw, "otpauth://") {
		k, err := otp.NewKeyFromURL(raw)
		if err != nil {
			return s, true, err
		}
		s.Secret, s.Period, s.Digits, s.Algorithm = k.Secret(), int(k.Period()), k.Digits().Length(), k.Algorithm()
		s.Steam = k.Encoder() == otp.EncoderSteam
	} else if raw != "" { // KeeOtp: key=...&size=6&step=30&otpHashMode=Sha256
		q, _ := url.ParseQuery(raw)
		s.Secret, s.Digits, s.Period, s.Algorithm = q.Get("key"), atoi(q.Get("size"), 6), atoi(q.Get("step"), 30), algo(q.Get("otpHashMode"))
	} else if sec := it.Get("TimeOtp-Secret-Base32"); sec != "" {
		s.Secret, s.Digits, s.Period = sec, atoi(it.Get("TimeOtp-Length"), 6), atoi(it.Get("TimeOtp-Period"), 30)
		s.Algorithm = algo(it.Get("TimeOtp-Algorithm"))
	} else {
		return s, false, nil
	}
	return s, true, nil
}

// TOTP returns the current code, or ok=false if the entry has none.
func (it Item) TOTP(now time.Time) (OTP, bool, error) {
	s, ok, err := it.OTPSettings()
	if !ok || err != nil {
		return OTP{}, ok, err
	}
	o, err := s.Code(now)
	return o, true, err
}

func (s OTPSettings) Code(now time.Time) (OTP, error) {
	o := totp.ValidateOpts{Algorithm: s.Algorithm}
	// Clamp like KeePassXC (Totp.cpp): digits 1-10, period 1-86400.
	o.Digits = otp.Digits(min(max(s.Digits, 1), 10))
	o.Period = uint(min(max(s.Period, 1), 86400))
	if s.Steam {
		o.Digits, o.Encoder = 5, otp.EncoderSteam
	}
	secret := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s.Secret), " ", ""))
	if secret == "" {
		return OTP{}, errors.New("no secret")
	}
	code, err := totp.GenerateCodeCustom(secret, now, o)
	p := int(o.Period)
	return OTP{code, p - int(now.Unix()%int64(p)), p}, err
}

// URI is the `otp` attribute value KeePassXC writes for these settings. The
// secret field may also hold a whole otpauth:// URI (pasted from a QR code).
func (s OTPSettings) URI(title, user string) (string, error) {
	if raw := strings.TrimSpace(s.Secret); strings.HasPrefix(raw, "otpauth://") {
		e := kp.NewEntry()
		e.Values = []kp.ValueData{{Key: "otp", Value: kp.V{Content: raw}}}
		parsed, _, err := Item{E: &e}.OTPSettings()
		if err != nil {
			return "", errors.New("not a valid otpauth:// URI")
		}
		s = parsed
	}
	if _, err := s.Code(time.Now()); err != nil {
		return "", errors.New("not a valid TOTP secret (base32 expected)")
	}
	secret := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s.Secret), " ", ""))
	label := url.PathEscape(title)
	if user != "" {
		label += ":" + url.PathEscape(user)
	}
	q := url.Values{"secret": {secret}, "period": {strconv.Itoa(s.Period)}, "digits": {strconv.Itoa(s.Digits)}}
	if title != "" {
		q.Set("issuer", title)
	}
	if s.Algorithm != otp.AlgorithmSHA1 {
		q.Set("algorithm", s.Algorithm.String())
	}
	if s.Steam {
		q.Set("encoder", "steam")
		q.Set("digits", "5")
	}
	return "otpauth://totp/" + label + "?" + q.Encode(), nil
}

func atoi(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

func algo(s string) otp.Algorithm {
	s = strings.ToUpper(s)
	switch {
	case strings.Contains(s, "512"):
		return otp.AlgorithmSHA512
	case strings.Contains(s, "256"):
		return otp.AlgorithmSHA256
	}
	return otp.AlgorithmSHA1
}

// GenOpts are the password generator's settings, like KeePassXC's.
type GenOpts struct {
	Length                        int
	Upper, Lower, Digits, Symbols bool
	NoLookAlike                   bool // drop l I O 0 1
}

func DefaultGen() GenOpts { return GenOpts{20, true, true, true, true, true} }

// sets are the enabled character groups; lower case if none is enabled.
func (o GenOpts) sets() []string {
	var sets []string
	for _, g := range []struct {
		on    bool
		chars string
	}{
		{o.Upper, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"}, {o.Lower, "abcdefghijklmnopqrstuvwxyz"},
		{o.Digits, "0123456789"}, {o.Symbols, "!@#$%^&*()-_=+[]{};:,.?"},
	} {
		if g.on {
			if o.NoLookAlike {
				g.chars = strings.Map(func(r rune) rune {
					if strings.ContainsRune("lIO01", r) {
						return -1
					}
					return r
				}, g.chars)
			}
			sets = append(sets, g.chars)
		}
	}
	if len(sets) == 0 {
		return GenOpts{Lower: true, NoLookAlike: o.NoLookAlike}.sets()
	}
	return sets
}

// Bits is the password's entropy.
func (o GenOpts) Bits() float64 {
	return float64(o.Length) * math.Log2(float64(len(strings.Join(o.sets(), ""))))
}

// GenerateWith returns a random password with at least one character of every enabled group.
func GenerateWith(o GenOpts) string {
	sets := o.sets()
	all := strings.Join(sets, "")
	n := max(o.Length, len(sets))
	b := make([]byte, n)
	for {
		for i := range b {
			j, _ := rand.Int(rand.Reader, big.NewInt(int64(len(all))))
			b[i] = all[j.Int64()]
		}
		ok := true
		for _, set := range sets {
			ok = ok && strings.ContainsAny(string(b), set)
		}
		if ok {
			return string(b)
		}
	}
}

// Generate returns a random password containing lower, upper, digit and symbol.
func Generate(n int) string {
	o := DefaultGen()
	o.Length = max(n, 8)
	return GenerateWith(o)
}

// Info describes the file format, e.g. "KDBX 4.0 · ChaCha20 · Argon2id 64 MiB × 10".
func (v *Vault) Info() string {
	h := v.db.Header
	parts := []string{fmt.Sprintf("KDBX %d.%d", h.Signature.MajorVersion, h.Signature.MinorVersion)}
	switch c := h.FileHeaders.CipherID; {
	case bytes.Equal(c, kp.CipherAES):
		parts = append(parts, "AES-256")
	case bytes.Equal(c, kp.CipherChaCha20):
		parts = append(parts, "ChaCha20")
	case bytes.Equal(c, kp.CipherTwoFish):
		parts = append(parts, "Twofish")
	}
	k := h.FileHeaders.KdfParameters
	switch {
	case k == nil:
		parts = append(parts, fmt.Sprintf("AES-KDF %d rounds", h.FileHeaders.TransformRounds))
	case bytes.Equal(k.UUID, kp.KdfArgon2), bytes.Equal(k.UUID, kp.KdfArgon2id):
		name := "Argon2d"
		if bytes.Equal(k.UUID, kp.KdfArgon2id) {
			name = "Argon2id"
		}
		parts = append(parts, fmt.Sprintf("%s %d MiB × %d", name, k.Memory>>20, k.Iterations))
	default:
		parts = append(parts, fmt.Sprintf("AES-KDF %d rounds", k.Rounds))
	}
	return strings.Join(parts, " · ")
}
