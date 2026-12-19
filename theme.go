package main

import (
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"

	"charm.land/lipgloss/v2"
)

// Theme colors are hex. Dark-theme text/muted greys follow tlink (Fg ~75%, Muted ~50% lightness)
// so body text isn't glaring white. Colors are hex, or ANSI indexes for "Terminal" (follows the user's palette).
// Bg is painted as the terminal default background (OSC 11) so light themes work in dark terminals.
type Theme struct {
	Name                                                     string
	Bg, Surface, Fg, Muted, Border, Accent, Accent2, Ok, Err string
	OnAccent                                                 string // text on accent blocks; "" = Bg
}

var themes = []Theme{
	{"Terminal", "", "", "", "8", "8", "5", "4", "2", "1", ""},
	{"Catppuccin Mocha", "#1E1E2E", "#313244", "#A6ADC8", "#7F849C", "#45475A", "#CBA6F7", "#89B4FA", "#A6E3A1", "#F38BA8", ""},
	{"Tokyo Night", "#1A1B26", "#292E42", "#9AA5CE", "#737AA2", "#3B4261", "#7AA2F7", "#BB9AF7", "#9ECE6A", "#F7768E", ""},
	{"Nord", "#2E3440", "#3B4252", "#C0C8D6", "#7B88A1", "#4C566A", "#88C0D0", "#B48EAD", "#A3BE8C", "#BF616A", ""},
	{"Dracula", "#282A36", "#44475A", "#BFBFB9", "#757A9C", "#44475A", "#BD93F9", "#FF79C6", "#50FA7B", "#FF5555", ""},
	{"Gruvbox", "#282828", "#3C3836", "#BDAE93", "#928374", "#504945", "#FABD2F", "#83A598", "#B8BB26", "#FB4934", ""},
	// from tlink (its nord/catppuccin match the ones above): no painted background, like tlink;
	// Accent2 = tlink's accent3 (info/keys), OnAccent = tlink's onAccent
	{"Neon", "", "#374151", "#B8BCC4", "#6B7280", "#374151", "#FF5FAF", "#22D3EE", "#4ADE80", "#F87171", "#0B0B10"},
	{"Gruvbox Orange", "", "#3C3836", "#BDAE93", "#928374", "#3C3836", "#FE8019", "#83A598", "#B8BB26", "#FB4934", "#1D2021"},
	{"Mono", "", "#404040", "#B5B5B5", "#737373", "#404040", "#FFFFFF", "#D4D4D4", "#D4D4D4", "#FFFFFF", "#000000"},
	{"Catppuccin Latte", "#EFF1F5", "#DCE0E8", "#4C4F69", "#7C7F93", "#CCD0DA", "#8839EF", "#1E66F5", "#40A02B", "#D20F39", ""},
	{"Solarized Light", "#FDF6E3", "#EEE8D5", "#586E75", "#93A1A1", "#D9D2C2", "#268BD2", "#D33682", "#859900", "#DC322F", ""},
	{"Light", "#FFFFFF", "#D1D5DB", "#1F2937", "#6B7280", "#D1D5DB", "#C026D3", "#0E7490", "#15803D", "#DC2626", ""}, // painted: tlink's assumes a light terminal
}

func themeByName(name string) Theme {
	for _, t := range themes {
		if t.Name == name {
			return t
		}
	}
	return themes[0]
}

// col returns nil for "" so "no color" means "terminal default".
func col(s string) color.Color {
	if s == "" {
		return nil
	}
	return lipgloss.Color(s)
}

type Config struct {
	Database     string  `json:"database,omitempty"`   // last opened, so plain `kp` reopens it
	BrowseDir    string  `json:"browse_dir,omitempty"` // file browser starts here next time
	Theme        string  `json:"theme"`
	ClearSeconds int     `json:"clear_seconds"`
	LockMinutes  int     `json:"lock_minutes"`
	ReadOnly     bool    `json:"read_only,omitempty"`  // unlock screen's read-only toggle
	Square       bool    `json:"square_buttons"`       // no rounded button caps (they need a Nerd Font)
	ListFrac     float64 `json:"list_width,omitempty"` // list's share of the width, set by dragging the split; 0 = default
}

// configHome pins where the config lives. `make` sets it to this project's .kp
// folder (-ldflags -X); builds without it use the OS config folder.
var configHome string

func configPath() string {
	if configHome != "" {
		return filepath.Join(configHome, "config.json")
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "kp", "config.json")
}

func loadConfig() Config {
	// Terminal.app's stock fonts lack the Nerd Font caps, so square buttons there unless set.
	c := Config{Theme: "Nord", ClearSeconds: 15, LockMinutes: 5, Square: os.Getenv("TERM_PROGRAM") == "Apple_Terminal"}
	if b, err := os.ReadFile(configPath()); err == nil {
		json.Unmarshal(b, &c) // bad file = defaults; settings screen rewrites it
	}
	c.ClearSeconds = min(max(c.ClearSeconds, 5), 120)
	c.LockMinutes = min(max(c.LockMinutes, 1), 60)
	return c
}

func (c Config) save() error {
	p := configPath()
	if p == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, b, 0o600)
}
