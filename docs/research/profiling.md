# kp: profiling report

Measured 2026-12-18 on an Apple M4 (10 cores, 24 GB), macOS, Go 1.26.0. Versions from go.mod: bubbletea
v2.4.1, lipgloss v2.1.1, bubbles v2.2.2, gokeepasslib v3.7.1 (vendored), tobischo/argon2 v0.2.0.

Benchmarks are in `bench_test.go`. They use synthetic vaults of 100, 1,000 and 10,000 entries, with 50
entries per folder, created at kp's own KDF cost. Live numbers come from running the real binary in a
pseudo-terminal at 160×48, with an isolated `HOME`.

## Summary

kp is fast enough everywhere a person would notice. Unlock and save take 0.2–0.4 s, almost all of it
Argon2. One frame costs about 1.8 ms whether the vault holds 100 entries or 10,000. Search over 10,000
entries takes 4.6 ms per keystroke. When idle, kp writes nothing to the terminal and uses 0.7 % of one
core.

The weak spot is memory. A password manager showing an empty vault holds **83–150 MB RSS**. Two causes
add up:

- The 64 MiB Argon2 buffer leaves Go's GC target sized for it.
- Every frame allocates about 2.4 MB of garbage. About 0.5 MB of that is copies of the 149 KB `model`
  struct.

Both have small fixes.

---

## Findings (ranked)

### 1. RSS stays at 80–150 MB after unlock, and grows while idle
- **What:** Unlocking runs Argon2id at 64 MiB (kdbx.go:102). After the buffer is freed, the GC goal is
  still sized for that peak, so garbage from each frame piles up until it reaches the goal. The
  once-a-second tick (tui.go:276) renders a frame even when idle.
- **Measured:** live TUI, empty vault: 92 MB right after unlock, **146 MB after 30 s idle**. With 10,000
  entries: 150 MB, dropping to about 82 MB only after about 70 s, when the scavenger runs.
- **Smallest fix:** call `debug.FreeOSMemory()` once in the `unlockedMsg` success branch (tui.go:300).
  It also fits in `lock()` next to the existing `runtime.GC()` (tui.go:930).
- **Verified:** with that one line, the empty vault stays flat at **83 MB**. The 10,000-entry vault drops
  from 149 MB to **75 MB within 30 s**. RSS on macOS still counts pages marked free until the system
  needs them, so the drop is not instant.
- **Effort:** S (1 line plus an import).

### 2. Each `model` is 149 KB and gets copied several times per frame
- **What:** `unsafe.Sizeof(model{})` = 149,440 bytes. The edit `form` alone is 54,736 bytes, because it
  holds many `textinput.Model`s and a `textarea`. bubbletea's `Update`/`View` take the model by value.
  Small value-receiver helpers called from the view also copy it, and the allocation profile shows those
  copies landing on the heap: `bodyH()` (tui.go:949), `narrow()` (tui.go:947), `pageRows()` (tui.go:952)
  and `selectedRow()`.
- **Measured:** in `ViewMain/10000`, about 25 % of the 2.0 MB allocated per frame is these copies:
  viewMain 958 MB and pageRows 470 MB, out of 6.4 GB over the run.
- **Smallest fix:** turn the helpers into plain functions of the fields they read: `bodyH(h int)`,
  `narrow(w int)`, `pageRows(h int)`. The bigger fix is to make `form` a pointer
  (`form *form`, nil when not editing), which cuts every `Update` copy by about 55 KB.
- **Effort:** S for the helpers; M for `*form`, which touches editor.go throughout.

### 3. Every frame rebuilds a full-screen cell buffer
- **What:** `View()` paints a w×h background layer (tui.go:976). `lipgloss.NewCompositor`
  (tui.go:994) then allocates a fresh ultraviolet buffer for the whole screen every frame. That buffer
  is 43 % of the bytes allocated per frame, and a further 8 % goes to `strings.Builder` for blank
  pane boxes.
- **Measured:** 1.5–1.9 ms and 2.0–2.5 MB per frame at 160×48. The time does not grow with vault size;
  it grows with the number of visible rows. The real bubbletea loop, profiled with 300 keypresses on a
  10,000-entry vault, costs about 3.5 ms of CPU per key. Half of that is View; the rest is GC and
  `madvise` churn from that garbage.
- **Fix:** no small one. The compositor is also what makes clicks work (`comp.Hit`). Leave it; fixes 1
  and 2 remove most of the GC pressure. Revisit only if frames pass 8 ms on slow terminals.
- **Effort:** L (would mean a hand-rolled layout without layers).

### 4. Argon2 runs the generic Go code on arm64 and dominates unlock and save
- **What:** `tobischo/argon2` has SIMD assembly only for amd64 (`blamka_amd64.s`). On Apple silicon,
  `processBlockGeneric` does all the work. About 170 ms of every save is the KDF; XML encoding takes
  7 ms at 1,000 entries and about 90 ms at 10,000, and fsync about 3 ms.
- **Security note:** kp fixes the cost at 64 MiB × 10 iterations × 2 lanes. At 0.17 s on an M4, that
  is well below a 1-second unlock target, so brute-forcing a weak master password is several times
  cheaper than it could be. Raising iterations until unlock takes about 0.5–1 s on the creating machine
  (benchmark once in `Create`) would make each guess several times more expensive.
- **Smallest fix:** none needed for speed. For strength, calibrate `Iterations` in `Create`
  (kdbx.go:102). Existing files keep their own parameters.
- **Effort:** S–M.

### 5. Search rebuilds its haystack on every keystroke
- **What:** `refilter` concatenates title, user, group and URL for every entry on each keystroke
  (folders.go:35).
- **Measured:** 4.6 ms and 1.6 MB per keystroke at 10,000 entries; 0.4 ms at 1,000.
- **Fix:** not needed below about 50,000 entries. If it ever is, build the haystack once in `reindex`.
- **Effort:** S.

---

## Numbers

### Vault operations (`go test -bench`)

| Operation | 100 | 1,000 | 10,000 |
|---|---|---|---|
| Save (KDF + XML + fsync + .bak) | 172 ms | 182 ms | 259 ms |
| File size | 8 KiB | 65 KiB | 643 KiB |
| Reindex (after every edit) | 0.01 ms | 0.14 ms | 1.4 ms |
| Search, per keystroke | 0.04 ms | 0.43 ms | 4.6 ms |
| Open a folder | 0.3 µs | 1.7 µs | 16 µs |

| Unlock (CLI `kp ls`, wall / peak memory) | |
|---|---|
| `testdata/kpxc.kdbx` (KeePassXC, AES-KDF) | 0.14 s / 4 MB |
| empty vault created by kp (Argon2id 64 MiB) | 0.18 s / 68 MB |
| 10,000-entry vault created by kp | 0.38 s / 133 MB |

### Rendering (160×48)

| Frame | Time | Allocated |
|---|---|---|
| Unlock screen | 0.9 ms | 1.2 MB |
| Main screen, 100 / 1,000 / 10,000 entries | 1.5 / 1.7 / 1.9 ms | 2.0 MB |
| `↓` key (Update + View) | 1.5–1.9 ms | 2.4–2.5 MB |
| Idle tick (Update + View) | 1.8 ms | 2.2 MB |

### Live process (real binary in a pty)

| | Empty vault | 10,000 entries |
|---|---|---|
| RSS before unlock | 17 MB | 17 MB |
| RSS after unlock | 92 MB | 150 MB |
| RSS after 30 s idle | 146 MB | 150 MB |
| Idle CPU | 0.7 % | 0.8 % |
| Bytes written to the terminal while idle | 0 | 0 |
| CPU per keypress (`j`) | 8 ms | 7.5 ms |

The pty CPU figure includes terminal I/O and input parsing; the in-process loop profile puts kp's own
share at about 3.5 ms. Either is well under the 16 ms of a 60 Hz frame. The binary is 7.6 MB, and
`kp --version` starts in under 10 ms with 6 MB RSS.

---

## Update: fixes 1 and 2 applied

- `debug.FreeOSMemory()` runs after unlock and after create. `lock()` now calls it in place of
  `runtime.GC()`.
- `model.form` and `model.st` are now pointers. `model` went from 149,440 to 55,544 bytes, under Go's
  64 KB limit for implicit stack copies, so a by-value copy no longer allocates on the heap.
  `model_size_test.go` fails if `model` grows past 64 KiB again.

Allocation per frame (`go test -bench`, 160×48):

| | Before | After |
|---|---|---|
| Main screen, 10,000 entries | 2.02 MB, 1.86 ms | **1.23 MB**, 1.81 ms |
| `↓` key, 10,000 entries | 2.49 MB, 1.94 ms | **1.29 MB**, 1.82 ms |
| Idle tick | 2.18 MB, 1.79 ms | **1.28 MB**, 1.69 ms |

Physical footprint of the live process (`footprint -p`, which is what Activity Monitor shows). The RSS
figures earlier in this report overstate memory on macOS, because RSS keeps counting pages Go has
already handed back:

| | Before | After |
|---|---|---|
| Empty vault, right after unlock | 89 MB | **15 MB** |
| Empty vault, after 30 s idle | 19 MB | 16 MB |
| 10,000 entries, right after unlock | 75 MB | **61 MB** |
| 10,000 entries, after 30 s idle | 79 MB | 78 MB |
| Idle CPU | 0.6 % | 0.4–0.5 % |

The steady state with 10,000 entries is the normal Go heap goal: about 2× the decoded vault. Lowering it
would take `GOGC` or a memory limit, and isn't worth it at this size.

## Reproduce

```sh
go test -run '^$' -bench . -benchmem                     # every table above
go test -run '^$' -bench 'ViewMain/10000$' -cpuprofile cpu.out -memprofile mem.out -o kp.test
go tool pprof -top -cum -focus model.View kp.test cpu.out
go tool pprof -sample_index=alloc_space -list 'kp.model.viewMain' kp.test mem.out
```

Run the live TUI measurements with a binary from `go build`, not `make`, and with `HOME` set to a
scratch folder. A `make` build saves the last-opened database into this checkout's `.kp/config.json`.
