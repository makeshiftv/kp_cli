<h1><img src="docs/img/logo.svg" alt="kp" height="56"></h1>

A KeePassXC-compatible password vault for the terminal. Built with Go and Bubble Tea v2.

![kp: unlock, browse folders, reveal a password, fuzzy search](docs/img/demo.gif)

## Install

Download a binary for your platform from [Releases](https://github.com/makeshiftv/kp_tui/releases), rename it to `kp` and put it on your `PATH` (on macOS/Linux: `chmod +x kp`). The macOS binaries are unsigned, so Gatekeeper blocks them on first run: `xattr -d com.apple.quarantine kp`, or right-click the file and choose Open.

Or build from source (Go 1.26+):

```sh
git clone https://github.com/makeshiftv/kp_tui && cd kp_tui
make install               # config is kept in this checkout's .kp/
```

`go install …@latest` does not work: the module vendors a patched gokeepasslib through a `replace` directive.

## Usage

```sh
make build                 # or: make install
kp                         # first run: open an existing .kdbx or create a new one (^f browses files)
kp ~/vault.kdbx            # TUI; next time just `kp`
kp -r ~/vault.kdbx         # read-only: browse and copy, nothing can be changed
kp ls   vault.kdbx
kp show vault.kdbx Work/GitHub -a UserName
kp clip vault.kdbx GitHub -t              # copy TOTP, clears after 15s
kp generate -l 24
```

## Screenshots

| Browse folders, TOTP codes | Fuzzy search across all folders |
|---|---|
| ![Entry detail with TOTP](docs/img/main.png) | ![Fuzzy search](docs/img/search.png) |
| **Edit in the pane** | **Password generator (`^g`)** |
| ![Editing an entry](docs/img/edit.png) | ![Password generator](docs/img/generate.png) |

Themes (`T` previews live):

![Theme picker](docs/img/themes.gif)

Every image comes from a fake vault. Regenerate them with `make screenshots` (needs [vhs](https://github.com/charmbracelet/vhs)).

## TUI

| Key | Action | Mouse |
|---|---|---|
| `/` | fuzzy search across all folders (title, user, folder, URL) | click search box |
| `↑↓` `j k` `pgup pgdn` | move | click row, wheel |
| `enter` / `esc` | open the selected folder or `‹ Back` row / step back (detail, search, then up a folder) | click a folder twice, click `‹ Back` or the path bar |
| `F` / `r` | new folder here / rename selected folder | click `Folder` / `Rename` |
| `m` | move the selected entry or folder to another folder (a picker in the pane); in the recycle bin this is **Restore** | click `Move` / `Restore` |
| `d` | delete the selected entry or folder: asks in the pane, then moves it to the recycle bin (permanent inside the bin) | click `Delete` |
| `→` / `←` | focus the detail pane / back to the list; while it's focused `↑↓` `pgup pgdn` `home end` scroll it | |
| `^d` / `^u` | scroll the detail pane half a page (long notes, many attributes) | wheel over the pane |
| `c` `u` `t` `o` | copy password / username / TOTP / URL | click `copy` |
| `1`–`9` | copy custom attribute 1–9 (in the detail pane's order) | click `copy` |
| `space` | reveal password | click `show` |
| `e` / `n` | edit / new entry in the detail pane (no pop-ups): fields, folder (`←→`), TOTP, custom attributes; `⏎` saves, `esc` cancels, `^g` generate, `^r` reveal | click `Edit` / `New` |
| `T` | theme picker: `↑↓` previews, `enter` keeps, `esc` restores | click `Theme` |
| `s` | settings screen: theme, clipboard clear, auto-lock, master password, key file, database info (`esc` back) | click `Settings` |
| `L` | lock | click `Lock` |
| `q` | quit (clears clipboard) | |

File browser on the start screen (`^f` or the Browse button): `enter` opens a folder or picks a file, `←` goes up, `~` goes home, `.` shows hidden files, `a` shows all files. In create mode it picks a folder (`u`). Every control is clickable.

Unlock screen: `^r` toggles read-only (remembered), `esc` goes to the start screen to pick another database; `esc` there comes back.

Settings live in this checkout's `.kp/config.json` for `make build` / `make install` builds (plain `go build` uses `<user config dir>/kp/config.json`). Settings shows the config path and version. The "Terminal" theme uses your terminal's own colors; Neon, Gruvbox Orange, Mono and Light come from tlink.

## Safety

- The clipboard is cleared after the timeout, but only if it still holds what kp copied. Over SSH it uses the terminal clipboard (OSC52).
- Saving refuses to run if the file changed on disk since kp opened it (KeePassXC keeps no lock file). Each save writes `<db>.bak`, then a temp file renamed over the original.
- Every save uses a fresh master seed, IV and KDF salt. Edits push the old version into entry history, as KeePassXC does.
- Idle auto-lock drops the decrypted database. Go can't reliably wipe memory, so this is best-effort.
- `third_party/gokeepasslib` is upstream v3.7.1 plus an Argon2id fix (see `KP_PATCHES.md`).

New databases are KDBX 4 with ChaCha20 and Argon2id at KeePassXC's default cost (64 MiB, 10 iterations). KeePassXC opens them.

TOTP is a section of the entry editor (or click **Set up TOTP** in the detail pane), modelled on KeePassXC's dialog: a secret key (base32, or paste a whole `otpauth://` URI), then Default (RFC 6238), Steam, or Custom (algorithm, time step, code size), with a live code preview. Emptying the secret removes TOTP. It is stored as KeePassXC stores it (an `otp` attribute with an `otpauth://` URI), so codes match KeePassXC.

Custom attributes (KeePassXC's "Additional attributes") are a section of the editor: `⏎` on **+ Add attribute** adds a name/value row, `^p` protects the value (masked like a password, `^r` reveals), `^d` removes the row. The detail pane lists them with a copy button (`1`–`9` for the first nine); `kp show -a <name>` prints one.

Notes in the editor grow with their text, and the form scrolls to keep the cursor in view (wheel too). `^o` opens them full-pane; `esc` returns to the form.

Deleting works as in KeePassXC: entries and folders go to the Recycle Bin (created on first delete), which is listed like a folder but left out of search, `ls` and entry lookup. Deleting inside the bin is permanent and recorded so a KeePassXC merge won't bring it back. To restore an entry or folder, select it in the bin and press `m` (Restore), then pick where it goes. The bin is always on: kp turns it on in any database it opens (saved with the next change), and the bin itself can't be deleted or moved.

Settings → Master password sets a new one (typed twice); the key file, if any, stays part of the key. With a key file, an empty password means key file only.

Settings → Key file adds, swaps or removes the key file (empty path = none), keeping the password. `^g` writes a new random key file beside the database (`<name>.keyx`, KeePassXC's format; never overwrites), then `⏎` switches to it. Keep a copy: without the key file the database can't be opened.

Read-only: `-r`, or the Read-only toggle on the unlock screen (`^r`). Files you can't write open read-only automatically. The header shows READ-ONLY and all editing is disabled.

Not supported yet: attachments, YubiKey, merge. Research notes are in `docs/research/`.
