package main

import (
	"os"
	"testing"
)

// TestDemoVault writes the fake vault used for the README screenshots (make screenshots).
// Password: demo. Skipped unless KP_DEMO names the file to create.
func TestDemoVault(t *testing.T) {
	path := os.Getenv("KP_DEMO")
	if path == "" {
		t.Skip("set KP_DEMO=path/demo.kdbx to write the demo vault")
	}
	if err := Create(path, "demo"); err != nil {
		t.Fatal(err)
	}
	v, err := Open(path, "demo", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range [][2]string{{"", "Work"}, {"Work", "Dev"}, {"", "Personal"}, {"", "Finance"}} {
		p, _ := v.Folder(f[0])
		if err := v.AddFolder(p.G, f[1]); err != nil {
			t.Fatal(err)
		}
	}
	const otp = "JBSWY3DPEHPK3PXP" // the well-known example secret
	for _, e := range []struct {
		dir string
		f   Fields
	}{
		{"Work/Dev", Fields{Title: "GitHub", UserName: "alex.doe", URL: "https://github.com", OTP: otp, Notes: "Recovery codes in the safe."}},
		{"Work/Dev", Fields{Title: "AWS Console", UserName: "alex.doe@example.com", URL: "https://console.aws.amazon.com", OTP: otp}},
		{"Work/Dev", Fields{Title: "Docker Hub", UserName: "alexdoe", URL: "https://hub.docker.com"}},
		{"Work", Fields{Title: "Jira", UserName: "alex.doe@example.com", URL: "https://example.atlassian.net"}},
		{"Work", Fields{Title: "Slack", UserName: "alex.doe@example.com", URL: "https://example.slack.com"}},
		{"Work", Fields{Title: "VPN", UserName: "adoe", Notes: "Server: vpn.example.com"}},
		{"Personal", Fields{Title: "Gmail", UserName: "alex.doe@example.com", URL: "https://mail.google.com", OTP: otp}},
		{"Personal", Fields{Title: "Netflix", UserName: "alex.doe@example.com", URL: "https://netflix.com"}},
		{"Personal", Fields{Title: "Spotify", UserName: "alexdoe", URL: "https://open.spotify.com"}},
		{"Personal", Fields{Title: "Home Wi-Fi", Notes: "SSID: doe-home"}},
		{"Finance", Fields{Title: "Example Bank", UserName: "alex.doe", URL: "https://bank.example.com", OTP: otp}},
		{"Finance", Fields{Title: "Brokerage", UserName: "alex.doe@example.com", URL: "https://invest.example.com"}},
		{"", Fields{Title: "Router admin", UserName: "admin", URL: "http://192.168.1.1"}},
	} {
		e.f.Password = Generate(20)
		if e.f.OTP != "" {
			if e.f.OTP, err = NormalizeOTP(e.f.OTP, e.f.Title, e.f.UserName); err != nil {
				t.Fatal(err)
			}
		}
		g, _ := v.Folder(e.dir)
		if err := v.Add(g.G, e.f); err != nil {
			t.Fatal(err)
		}
	}
}
