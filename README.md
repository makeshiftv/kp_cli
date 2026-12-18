# kp

A KeePassXC-compatible password vault for the terminal. Built with Go and Bubble Tea v2.

![kp: unlock, browse folders, reveal a password, fuzzy search](docs/img/demo.gif)

## Install

Download a binary for your platform from [Releases](https://github.com/makeshiftv/kp_cli/releases), rename it to `kp` and put it on your `PATH` (on macOS/Linux: `chmod +x kp`). The macOS binaries are unsigned, so Gatekeeper blocks them on first run: `xattr -d com.apple.quarantine kp`, or right-click the file and choose Open.

Or build from source (Go 1.26+):

```sh
git clone https://github.com/makeshiftv/kp_cli && cd kp_cli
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
| `c` `u` `t` `o` | copy password / username / TOTP / URL | click `copy` |
| `space` | reveal password | click `show` |
| `e` / `n` | edit / new entry in the detail pane (no pop-ups): fields, folder (`←→`), TOTP; `⏎` saves, `esc` cancels, `^g` generate, `^r` reveal | click `Edit` / `New` |
| `T` | theme picker: `↑↓` previews, `enter` keeps, `esc` restores | click `Theme` |
| `s` | settings screen: theme, clipboard clear, auto-lock, database info (`esc` back) | click `Settings` |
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

Read-only: `-r`, or the Read-only toggle on the unlock screen (`^r`). Files you can't write open read-only automatically. The header shows READ-ONLY and all editing is disabled.

Not supported yet: deleting entries or folders, attachments, YubiKey, merge. Research notes are in `docs/research/`.
