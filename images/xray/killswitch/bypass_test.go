package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestBypass(t *testing.T) {
	const daemon = `C:\Program Files\Tailscale\tailscaled.exe`
	here := []string{daemon, `C:\Program Files\App\app.exe`, `D:\b.EXE`}
	for _, c := range []struct {
		text    string
		apps    []string
		tailnet bool
		wrong   string // the entry the error names
	}{
		{text: ""},
		{text: "# One entry per line, such as tailscale or uid:1001"},
		{text: "tailscale", apps: here[:1], tailnet: true},
		{text: " tailscale # the mesh VPN\r\n\r\napp:C:\\Program Files\\App\\app.exe\r\n", apps: here[:2], tailnet: true},
		{text: `app:D:\b.EXE`, apps: here[2:]},
		{text: "app:D:\\b.EXE\nmark:0x80000", wrong: "mark:0x80000"},
		{text: "uid:1001", wrong: "uid:1001"},
		{text: "net:203.0.113.0/24 port 443", wrong: "net:203.0.113.0/24 port 443"},
		{text: "group:_tailscale", wrong: "group:_tailscale"},
		{text: "Tailscale", wrong: "Tailscale"},
		{text: "tailscale D:\\b.EXE", wrong: "tailscale D:\\b.EXE"},
		{text: `app:`, wrong: "app:"},
		{text: `app:b.exe`, wrong: "app:b.exe"},
		{text: `app:"D:\b.EXE"`, wrong: `app:"D:\b.EXE"`},
		{text: `app:\\server\share\b.exe`, wrong: `app:\\server\share\b.exe`},
		{text: `app:D:\b.dll`, wrong: `app:D:\b.dll`},
		{text: `app:D:\gone.exe`, wrong: `app:D:\gone.exe`},
	} {
		var apps []string
		tailnet, err := bypass(c.text, daemon, func(p string) error {
			if !slices.Contains(here, p) {
				return errors.New("no such program")
			}
			apps = append(apps, p)
			return nil
		})
		if err == nil && !slices.Equal(apps, c.apps) || tailnet != c.tailnet {
			t.Errorf("%q: %q, tailnet %v", c.text, apps, tailnet)
		}
		if (err != nil) != (c.wrong != "") || err != nil && !strings.Contains(err.Error(), c.wrong) {
			t.Errorf("%q: %v", c.text, err)
		}
	}
}
