//go:build !windows

package main

// The host's side of what Windows does otherwise (windows.go): Xray is
// stopped by SIGTERM, geodata is linked, and the host's timezone and locale
// are read from its files, or as the Mac's console user.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// childAttr is how Xray is started: as any child.
func childAttr() *syscall.SysProcAttr { return nil }

// interrupt asks Xray to exit.
func interrupt(p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// place links src at dst.
func place(src, dst string) error { return os.Symlink(src, dst) }

// zoneSuggestion is the command that sets the host's timezone to tz.
func zoneSuggestion(tz string) string {
	if runtime.GOOS == "darwin" {
		return "sudo systemsetup -settimezone " + tz
	}
	return "sudo timedatectl set-timezone " + tz
}

// hostInfo reads the host's timezone and locale, with its / at root.
func hostInfo(root string) hostReport {
	h := hostReport{}
	var err error
	if h.Timezone, h.loc, err = hostZone(root); err != nil {
		h.TimezoneError = err.Error()
	}
	if runtime.GOOS == "darwin" {
		h.LocaleOf = "console user"
		h.Locale, h.Languages, err = consoleLocale()
	} else {
		h.LocaleOf = "system"
		h.Locale, err = systemLocale(root)
	}
	if err != nil {
		h.LocaleOf, h.LocaleError = "", err.Error()
	}
	return h
}

// consoleLocale is the macOS console user's AppleLocale and AppleLanguages,
// read as that user, as their apps read them.
func consoleLocale() (string, []string, error) {
	fi, err := os.Stat("/dev/console")
	if err != nil {
		return "", nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid == 0 {
		return "", nil, errors.New("no one is logged in at the console")
	}
	uid := strconv.FormatUint(uint64(st.Uid), 10)
	read := func(key string) (string, error) {
		out, err := exec.Command("/bin/launchctl", "asuser", uid, "/usr/bin/sudo", "-n", "-u", "#"+uid,
			"/usr/bin/defaults", "read", "-g", key).Output()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			err = fmt.Errorf("defaults read -g %s: %s", key, clean(strings.TrimSpace(string(ee.Stderr))))
		}
		return string(out), err
	}
	locale, err := read("AppleLocale")
	langs, err2 := read("AppleLanguages")
	if err != nil && err2 != nil {
		return "", nil, err
	}
	return clean(strings.TrimSpace(locale)), defaultsArray(langs), nil
}
