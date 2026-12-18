package main

import (
	"bufio"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"
)

const usage = `kp - KeePass (KeePassXC-compatible) vault in your terminal

Usage:
  kp [db.kdbx] [-k keyfile] [-r]            open the TUI; -r opens read-only (remembers the
                                            last database; with none, pick or create one)
  kp ls       <db.kdbx>                     list entry paths
  kp show     <db.kdbx> <entry> [-s] [-a attr] [-t]
                                            print entry (-s show password, -a one attribute, -t TOTP code)
  kp clip     <db.kdbx> <entry> [-a attr] [-t] [-c secs]
                                            copy password (or attr / TOTP), clear after secs
  kp generate [-l length]                   print a random password

<entry> is "Group/Sub/Title" or a unique title. The password is read from the
terminal, or from stdin when piped. All commands take -k keyfile.
`

var version = "dev" // set by `make build` from git describe

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "kp:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "open"
	if len(args) > 0 {
		switch args[0] {
		case "ls", "show", "clip", "generate", "open":
			cmd, args = args[0], args[1:]
		case "-v", "--version", "version":
			fmt.Println("kp", version)
			return nil
		case "-h", "--help", "help":
			fmt.Print(usage)
			return nil
		}
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	keyfile := fs.String("k", "", "key file")
	readOnly := fs.Bool("r", false, "open read-only")
	attr := fs.String("a", "", "attribute")
	showPw := fs.Bool("s", false, "show protected values")
	totpFlag := fs.Bool("t", false, "TOTP code")
	clearSecs := fs.Int("c", 0, "clipboard clear seconds")
	length := fs.Int("l", 20, "password length")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}

	if cmd == "generate" {
		fmt.Println(Generate(*length))
		return nil
	}

	cfg := loadConfig()
	if cmd == "open" {
		// No path (or last one gone): start screen. Missing explicit path: start screen, create mode.
		path := ""
		if _, err := os.Stat(cfg.Database); cfg.Database != "" && err == nil {
			path = cfg.Database
		}
		if len(pos) > 0 {
			path = pos[0]
		}
		m := newModel(path, *keyfile)
		m.readOnly = m.readOnly || *readOnly // -r forces it on without changing the saved toggle
		_, err := tea.NewProgram(m).Run()
		return err
	}

	if len(pos) < 1 || (cmd != "ls" && len(pos) < 2) {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("missing arguments")
	}
	pw, err := readPassword(pos[0])
	if err != nil {
		return err
	}
	v, err := Open(pos[0], pw, *keyfile)
	if err != nil {
		return err
	}

	if cmd == "ls" {
		for _, it := range v.Items {
			if !it.Trashed {
				fmt.Println(it.Path())
			}
		}
		return nil
	}

	it, err := v.Find(pos[1])
	if err != nil {
		return err
	}
	value := func() (string, error) {
		switch {
		case *totpFlag:
			o, has, err := it.TOTP(time.Now())
			if !has {
				return "", errors.New("entry has no TOTP")
			}
			return o.Code, err
		case *attr != "":
			if it.E.Get(*attr) == nil {
				return "", fmt.Errorf("entry has no attribute %q", *attr)
			}
			return it.Get(*attr), nil
		}
		return it.Get("Password"), nil
	}

	switch cmd {
	case "show":
		if *totpFlag || *attr != "" {
			s, err := value()
			if err != nil {
				return err
			}
			fmt.Println(s)
			return nil
		}
		for _, k := range []string{"Title", "UserName", "Password", "URL", "Notes"} {
			val := it.Get(k)
			if e := it.E.Get(k); e != nil && e.Value.Protected.Bool && !*showPw {
				val = "PROTECTED"
			}
			fmt.Printf("%s: %s\n", k, val)
		}
		return nil
	case "clip":
		s, err := value()
		if err != nil {
			return err
		}
		secs := *clearSecs
		if secs <= 0 {
			secs = cfg.ClearSeconds
		}
		return clipAndWait(s, time.Duration(secs)*time.Second)
	}
	return nil
}

// clipAndWait copies, waits, then clears only if the clipboard still holds s.
// It stays in the foreground like keepassxc-cli; ctrl+c clears immediately.
func clipAndWait(s string, d time.Duration) error {
	osc := false
	if err := clipWrite(s); err != nil {
		if !errors.Is(err, errNoClipboard) {
			return err
		}
		osc = true // SSH / headless: ask the terminal to set the clipboard
		fmt.Fprintf(os.Stderr, "\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(s)))
	}
	fmt.Fprintf(os.Stderr, "Copied. Clearing in %s (ctrl+c to clear now)\n", d)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	select {
	case <-time.After(d):
	case <-sig:
	}
	if osc {
		fmt.Fprint(os.Stderr, "\x1b]52;c;\a")
	} else {
		clipClearIf(s)
	}
	fmt.Fprintln(os.Stderr, "Clipboard cleared.")
	return nil
}

func readPassword(db string) (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintf(os.Stderr, "Password for %s: ", db)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// parseInterspersed lets flags appear after positional args: `kp show db.kdbx Entry -a URL`.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}
