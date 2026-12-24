package main

import (
	"fmt"
	"regexp"
	"strings"
)

// A program's full path, as app: takes it.
var programPath = regexp.MustCompile(`(?i)^[a-z]:\\[^"/:*?<>|]+\.exe$`)

// bypass reads BYPASS and hands program each program its entries name, which
// says when that is none here. tailnet says tailscale is one of them, which
// lets out whatever goes to the tailnet too. The first wrong entry is the
// error, and then nothing may go around the TUN.
func bypass(text, tailscaled string, program func(path string) error) (tailnet bool, err error) {
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "#")
		entry := strings.TrimSpace(line)
		path, app := strings.CutPrefix(entry, "app:")
		switch {
		case entry == "":
			continue
		case entry == "tailscale":
			path, tailnet = tailscaled, true
		case !app:
			return false, fmt.Errorf("not an entry on Windows, which takes tailscale and app:<full path of an .exe>: %s", entry)
		case !programPath.MatchString(path):
			return false, fmt.Errorf(`app: takes a program's full path, such as app:C:\Program Files\App\app.exe: %s`, entry)
		}
		if err := program(path); err != nil {
			return false, fmt.Errorf("%s: %w", entry, err)
		}
	}
	return tailnet, nil
}
