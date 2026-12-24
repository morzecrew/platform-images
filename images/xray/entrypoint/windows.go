//go:build windows

package main

// On Windows the windows/amd64 payload's files run as a native service,
// unpacked wherever the service keeps them (README.md, "On Windows"):
// xray.exe, wintun.dll and the geodata lie beside this binary, where Xray
// finds its geodata itself. Windows has no exec, and sends a child no signal
// but a kill, so Xray runs as a child in a process group of its own, which
// Ctrl+Break reaches alone. A symlink needs a privilege a service's virtual
// account lacks, so geodata is copied. The location task asks Windows for
// its time zone and locale.

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
	_ "time/tzdata" // Windows has no zoneinfo for an exit's timezone
	"unsafe"
)

func init() {
	if exe, err := os.Executable(); err == nil {
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		img.Bin = filepath.Join(filepath.Dir(exe), "xray.exe")
		ownGeo = filepath.Dir(exe)
	}
}

var (
	kernel32                      = syscall.NewLazyDLL("kernel32.dll")
	generateConsoleCtrlEvent      = kernel32.NewProc("GenerateConsoleCtrlEvent")
	getDynamicTimeZoneInformation = kernel32.NewProc("GetDynamicTimeZoneInformation")
	getSystemDefaultLocaleName    = kernel32.NewProc("GetSystemDefaultLocaleName")
	icu                           = syscall.NewLazyDLL("icu.dll") // Windows 10 1903 and later
	ucalGetTimeZoneIDForWindowsID = icu.NewProc("ucal_getTimeZoneIDForWindowsID")
	ucalGetWindowsTimeZoneID      = icu.NewProc("ucal_getWindowsTimeZoneID")
)

// childAttr starts Xray in a process group of its own.
func childAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// interrupt sends Ctrl+Break to Xray's process group, which Go delivers to
// Xray as os.Interrupt. Xray takes its TUN's routes away long before it ends,
// so killswitch.exe first takes back what it lets this PC's guests send only
// while the TUN has them (README.md, "The kill switch").
func interrupt(p *os.Process) error {
	holdGuests()
	if r, _, err := generateConsoleCtrlEvent.Call(syscall.CTRL_BREAK_EVENT, uintptr(p.Pid)); r == 0 {
		return err
	}
	return nil
}

// holdGuests asks the kill switch listening at XRAY_KILLSWITCH to hold guests,
// and waits until it has. One that is not there holds them already.
func holdGuests() {
	at := os.Getenv("XRAY_KILLSWITCH")
	if at == "" {
		return
	}
	// A transport of its own: no proxy, whatever the environment names.
	client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}}
	resp, err := client.Post("http://"+at+"/hold", "", nil)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			err = errors.New(resp.Status)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "killswitch: not asked to hold guests before Xray stops: %v\n", err)
	}
}

// place copies src to dst, which must not exist.
func place(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// hostInfo reads Windows' time zone, as the machine's clock keeps it, named
// by its IANA name, and the system's default locale, not any user's.
func hostInfo(string) hostReport {
	h := hostReport{loc: time.Local, LocaleOf: "system"}
	var err error
	if h.Timezone, err = windowsZone(); err != nil {
		h.TimezoneError = err.Error()
	}
	if h.Locale, err = systemLocaleName(); err != nil {
		h.LocaleOf, h.LocaleError = "", err.Error()
	}
	return h
}

// windowsZone is the IANA name of Windows' time zone, "" when ICU has none
// for it; unnamed, the zone is still compared.
func windowsZone() (string, error) {
	var tz struct {
		syscall.Timezoneinformation
		KeyName  [128]uint16
		Disabled uint8
	}
	if r, _, err := getDynamicTimeZoneInformation.Call(uintptr(unsafe.Pointer(&tz))); uint32(r) == 0xffffffff {
		return "", err
	}
	name := icuZone(ucalGetTimeZoneIDForWindowsID, tz.KeyName[:], true)
	if !zoneName.MatchString(name) {
		name = ""
	}
	return name, nil
}

// systemLocaleName is the system's default locale, such as en-US.
func systemLocaleName() (string, error) {
	buf := make([]uint16, 85) // LOCALE_NAME_MAX_LENGTH
	if r, _, err := getSystemDefaultLocaleName.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == 0 {
		return "", err
	}
	return clean(syscall.UTF16ToString(buf)), nil
}

// A Windows time zone's id, as a suggested command may carry it in quotes.
var windowsZoneID = regexp.MustCompile(`^[A-Za-z0-9 .+()-]+$`)

// zoneSuggestion is the command that sets Windows' time zone to tz's, ""
// when ICU names none for it.
func zoneSuggestion(tz string) string {
	id, _ := syscall.UTF16FromString(tz)
	if w := icuZone(ucalGetWindowsTimeZoneID, id, false); windowsZoneID.MatchString(w) {
		return `Set-TimeZone -Id "` + w + `"`
	}
	return ""
}

// icuZone maps a time zone id through ICU's ucal_getTimeZoneIDForWindowsID,
// whose third argument is a region (none, for the zone's main one), or
// ucal_getWindowsTimeZoneID; "" when ICU is missing or maps nothing.
func icuZone(p *syscall.LazyProc, id []uint16, region bool) string {
	if p.Find() != nil || len(id) == 0 || id[0] == 0 {
		return ""
	}
	out := make([]uint16, 128)
	var status int32 // U_ZERO_ERROR; a failure is above it
	// Each pointer converted in Call's own argument list, which keeps what it
	// points at alive and in place for the call; id is NUL-terminated, so its
	// length is -1.
	var n uintptr
	if region {
		n, _, _ = p.Call(uintptr(unsafe.Pointer(&id[0])), ^uintptr(0), 0,
			uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)), uintptr(unsafe.Pointer(&status)))
	} else {
		n, _, _ = p.Call(uintptr(unsafe.Pointer(&id[0])), ^uintptr(0),
			uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)), uintptr(unsafe.Pointer(&status)))
	}
	if status > 0 || int32(n) <= 0 || int(int32(n)) >= len(out) {
		return ""
	}
	return syscall.UTF16ToString(out[:n])
}
