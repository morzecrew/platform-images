// killswitch is the kill switch of a Windows PC whose connections go through
// Xray's TUN: filters in the Windows Filtering Platform that let nothing
// leave around it, with Xray up or down. README.md, "The kill switch", says
// what they let through and how a service runs this.
package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/windows"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("killswitch: ")
	switch {
	case len(os.Args) == 2 && os.Args[1] == "run":
		if err := run(); err != nil {
			log.Fatal(err)
		}
	case len(os.Args) == 2 && os.Args[1] == "off":
		if err := off(); err != nil {
			log.Fatal(err)
		}
		log.Print("off, until its service next starts")
	default:
		fmt.Fprintln(os.Stderr, "usage: killswitch.exe run|off")
		os.Exit(2)
	}
}

// errOff is apply's answer once `off` took the filters out.
var errOff = errors.New("the filters were taken out, by `killswitch.exe off`")

// apply puts the filters in for now, in place of those there, in one
// transaction. Again is for a change of the network, and puts nothing back
// that `off` took out meanwhile.
func (k *killswitch) apply(now network, again bool) error {
	var pin runtime.Pinner
	defer pin.Unpin()
	set := rules(&pin, k.xray, k.apps, k.tailnet, now)
	return transact(func(engine uintptr) error {
		had, err := enter(engine)
		switch {
		case err != nil:
			return err
		case again && !had:
			return errOff
		}
		return replace(engine, set)
	})
}

func off() error { return transact(remove) }

type killswitch struct {
	on      bool
	wrong   error // bypass's first wrong entry
	xray    *blob
	apps    []*blob
	tailnet bool
}

// read takes what BYPASS names, and the Xray beside this program.
func (k *killswitch) read() error {
	programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return err
	}
	k.tailnet, k.wrong = bypass(os.Getenv("BYPASS"), filepath.Join(programs, "Tailscale", "tailscaled.exe"), func(path string) error {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		id, err := appID(real)
		k.apps = append(k.apps, id)
		return err
	})
	if k.wrong != nil {
		k.apps = nil
		k.wrong = fmt.Errorf("bypass: %w; nothing goes around the TUN", k.wrong)
		log.Print(k.wrong)
	}
	if !k.on {
		return nil
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err == nil {
		k.xray, err = appID(filepath.Join(filepath.Dir(exe), "xray.exe"))
	}
	return err
}

// ServeHTTP answers a health check: 200 when what BYPASS says is right and
// the filters are in, or are to be out, else 503 and why.
func (k *killswitch) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	err := k.wrong
	if err == nil && k.on {
		if err = there(); errors.Is(err, errProviderNotFound) {
			err = errOff
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	fmt.Fprintln(w, "ok")
}

// run puts the filters in, or with KILLSWITCH=off takes them out, answers on
// KILLSWITCH_LISTEN from then on, and holds until it is stopped, which leaves
// them in, keeping the TUN's as its adapter comes and goes.
func run() error {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)

	k := &killswitch{on: os.Getenv("KILLSWITCH") != "off"}
	err := k.read()
	if err != nil {
		return err
	}
	changed := make(chan struct{}, 1)
	var now network
	if k.on {
		// Watched before it is read, so that no change is missed.
		err = watch(changed)
		if err == nil {
			now, err = current()
		}
		if err == nil {
			err = k.apply(now, false)
		}
		if err != nil {
			return fmt.Errorf("the filters are not in: %w", err)
		}
		log.Print("on: with Xray gone, nothing leaves around it")
	} else {
		if err := off(); err != nil {
			return err
		}
		log.Print("off: with Xray gone, traffic leaves around it")
	}

	failed := make(chan error, 1)
	if at := os.Getenv("KILLSWITCH_LISTEN"); at != "" {
		l, err := net.Listen("tcp", at)
		if err != nil {
			return err
		}
		go func() { failed <- http.Serve(l, k) }()
	}
	for {
		select {
		case <-stop:
			if k.on {
				log.Print("stopped; the filters stay in")
			}
			return nil
		case err := <-failed:
			return err
		case <-changed:
		}
		was := now
		if now, err = current(); err != nil {
			return err
		}
		if now.equal(was) {
			continue
		}
		switch err := k.apply(now, true); {
		case errors.Is(err, errOff):
		case err != nil:
			return err
		case was.tun != 0 && now.tun == 0:
			log.Print("the TUN is gone")
		case was.tun == 0 && now.tun != 0:
			log.Print("the TUN is there")
		}
	}
}
