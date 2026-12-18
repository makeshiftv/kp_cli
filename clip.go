package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// errNoClipboard means no local clipboard tool; callers fall back to OSC52.
var errNoClipboard = errors.New("no clipboard tool found")

// Clipboard via the OS tools, same approach as keepassxc-cli (Utils.cpp): pbcopy,
// wl-copy, xclip, xsel, PowerShell. Zero deps, no cgo. Over SSH the local tools
// would write the *remote* clipboard, so we report errNoClipboard and the TUI uses OSC52.
func clipTools() (write, read []string) {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return nil, nil
	}
	has := func(b string) bool { _, err := exec.LookPath(b); return err == nil }
	switch {
	case runtime.GOOS == "darwin":
		return []string{"pbcopy"}, []string{"pbpaste"}
	case runtime.GOOS == "windows":
		// Value passed through env, not stdin: avoids console code-page mangling of non-ASCII.
		return []string{"powershell", "-NoProfile", "-Command", "Set-Clipboard -Value $env:KP_CLIP"},
			[]string{"powershell", "-NoProfile", "-Command", "Get-Clipboard -Raw"}
	case os.Getenv("WAYLAND_DISPLAY") != "" && has("wl-copy"):
		return []string{"wl-copy"}, []string{"wl-paste", "-n"}
	case has("xclip"):
		return []string{"xclip", "-selection", "clipboard"}, []string{"xclip", "-o", "-selection", "clipboard"}
	case has("xsel"):
		return []string{"xsel", "-ib"}, []string{"xsel", "-ob"}
	}
	return nil, nil
}

func clipWrite(s string) error {
	wr, _ := clipTools()
	if wr == nil {
		return errNoClipboard
	}
	cmd := exec.Command(wr[0], wr[1:]...)
	if runtime.GOOS == "windows" {
		cmd.Env = append(os.Environ(), "KP_CLIP="+s)
	} else {
		cmd.Stdin = strings.NewReader(s)
	}
	return cmd.Run()
}

func clipRead() (string, error) {
	_, rd := clipTools()
	if rd == nil {
		return "", errNoClipboard
	}
	out, err := exec.Command(rd[0], rd[1:]...).Output()
	return string(out), err
}

// clipClearIf clears the clipboard only if it still holds s, like KeePassXC's GUI,
// so we never wipe something the user copied afterwards.
func clipClearIf(s string) {
	// PowerShell appends a newline on read; compare both forms.
	if cur, err := clipRead(); err == nil && (cur == s || strings.TrimRight(cur, "\r\n") == s) {
		clipWrite("")
	}
}
