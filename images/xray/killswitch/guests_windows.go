package main

// What this PC shares its connection with, its guests, goes through the TUN
// while Xray runs. The standing filters hold guests' frames always, as no
// filter there can tell where a frame will go (rules_windows.go), and one
// permit above them lets their IPv4 in for as long as the TUN takes it. It is
// in a session of this process's own, so Windows takes it out when this
// process ends, however it does, and no boot starts with it.
//
// With Xray gone the TUN's routes are too, and guests' next frames would leave
// by the PC's own. So the permit goes at the first sign of Xray's end:
//
//   - killed or crashed, one of its threads has ended: Windows ends a process's
//     threads first, and the last of them closes what the process held, the
//     TUN with it. Only then is the process itself signalled, or that thread.
//     The route's going is no sign either, as on a kill Windows tells nobody
//     of it for up to a fifth of a second;
//   - stopped in order, the entrypoint says so first, by POST /hold;
//   - and whatever else takes the default route from the TUN, that change.
//
// On a kill the filter engine clears Xray's own filters meanwhile, and may take
// tens of ms to come to the permit. So what has no route of its own goes
// nowhere until it has, by two routes, in within one ms.

import (
	"log"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type guests struct {
	mu       sync.Mutex
	engine   uintptr   // the session the permit is in, 0 while it is out
	gateways [][6]byte // the adapters it names
	tun      uint32    // the TUN's interface index
	xray     *owner    // the Xray whose TUN it is, nil while there is none
	held     int64     // when hold was last called, in Unix ns
}

// owner is that Xray's process.
type owner struct {
	pid     uint32
	process windows.Handle
	born    int64 // in Unix ns
	leaving bool  // it is ending, or about to be stopped
}

// follow puts the permit in or out as the network is now. again is sent on
// when it may change with no change of the network.
func (g *guests) follow(now network, xray string, again chan<- struct{}) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tun = now.index
	if now.tun == 0 || !routed(now.index) {
		g.cut()
		return nil
	}
	if g.xray == nil {
		if g.xray = tunOwner(xray); g.xray == nil {
			// Held, as nothing would tell of its end. Windows may refuse to list
			// what it has loaded while that changes.
			time.AfterFunc(time.Second, func() { notify(again) })
			return nil
		}
		g.xray.leaving = g.xray.born < g.held
		go g.watch(g.xray, again)
	}
	if g.engine != 0 && slices.Equal(g.gateways, now.gateways) {
		return nil
	}
	g.out()
	if len(now.gateways) == 0 || g.xray.leaving {
		return nil
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	engine, err := guestsPermit(&pin, now.gateways).addWhileOpen()
	if err == nil {
		g.engine, g.gateways = engine, now.gateways
	}
	return err
}

// cut takes the permit out with nothing let through until it is.
func (g *guests) cut() {
	if g.engine != 0 {
		nowhere(createRoute)
		defer nowhere(deleteRoute)
		g.out()
	}
}

// out takes the permit out: by its key first, as closing the session takes a
// third of a second at times. The caller holds the lock.
func (g *guests) out() {
	if g.engine != 0 {
		key := filterKey(maxFilters - 1)
		filterDelete.Call(g.engine, uintptr(unsafe.Pointer(&key)))
		engineClose.Call(g.engine)
		g.engine = 0
	}
}

// rerouted takes the permit out when the TUN no longer has the default route.
func (g *guests) rerouted() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !routed(g.tun) {
		g.cut()
	}
}

// hold takes it out before Xray is stopped, until one started later has a TUN.
func (g *guests) hold() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.held = time.Now().UnixNano()
	if g.xray != nil {
		g.xray.leaving = true
		log.Print("Xray is to stop: guests are held")
	}
	g.out()
}

// watch waits for Xray to end, and takes the permit out, for good as far as
// this Xray goes. A thread or two of Windows' own end while it runs on, and
// when it ends itself all but one do before Windows calls it ending.
func (g *guests) watch(o *owner, again chan<- struct{}) {
	for gone := false; !gone; {
		threads := threadsOf(o.pid)
		if gone = len(threads) < 2 || ending(o.process); !gone {
			_, err := windows.WaitForMultipleObjects(append(threads, o.process), false, windows.INFINITE)
			gone = err != nil || ending(o.process)
		}
		for _, t := range threads {
			windows.CloseHandle(t)
		}
	}
	g.mu.Lock()
	o.leaving = true
	g.cut()
	g.mu.Unlock()
	windows.WaitForSingleObject(o.process, windows.INFINITE)
	g.mu.Lock()
	windows.CloseHandle(o.process)
	g.xray = nil
	g.mu.Unlock()
	notify(again)
}

func notify(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default: // one is waiting already
	}
}

// tunOwner opens the process that runs xray and has the TUN: the one that
// loaded Wintun. It is nil when there is none.
func tunOwner(xray string) *owner {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "xray.exe") && hasTUN(e.ProcessID, xray) {
			process, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
			if err != nil {
				return nil
			}
			var born, exit, kernel, user windows.Filetime
			_ = windows.GetProcessTimes(process, &born, &exit, &kernel, &user)
			return &owner{pid: e.ProcessID, process: process, born: born.Nanoseconds()}
		}
	}
	return nil
}

// hasTUN says whether a process runs xray and has loaded Wintun from beside
// it.
func hasTUN(pid uint32, xray string) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPMODULE, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	wintun := filepath.Join(filepath.Dir(xray), "wintun.dll")
	runs, loaded := false, false
	m := windows.ModuleEntry32{Size: uint32(unsafe.Sizeof(windows.ModuleEntry32{}))}
	for err = windows.Module32First(snap, &m); err == nil; err = windows.Module32Next(snap, &m) {
		path := windows.UTF16ToString(m.ExePath[:])
		runs = runs || strings.EqualFold(path, xray)
		loaded = loaded || strings.EqualFold(path, wintun)
	}
	return runs && loaded
}

// threadsOf opens the threads of a process that have not ended, as many as can
// be waited on at once beside the process.
func threadsOf(pid uint32) (threads []windows.Handle) {
	const most = 63 // MAXIMUM_WAIT_OBJECTS, less one
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	e := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snap, &e); err == nil && len(threads) < most; err = windows.Thread32Next(snap, &e) {
		if e.OwnerProcessID != pid {
			continue
		}
		t, err := windows.OpenThread(windows.SYNCHRONIZE, false, e.ThreadID)
		if err != nil {
			continue
		}
		if ended, _ := windows.WaitForSingleObject(t, 0); ended != uint32(windows.WAIT_TIMEOUT) {
			windows.CloseHandle(t)
			continue
		}
		threads = append(threads, t)
	}
	return threads
}

// ending says whether Windows is ending a process, which it knows before the
// first thread goes, and says so too when it does not answer.
func ending(process windows.Handle) bool {
	var info struct { // PROCESS_EXTENDED_BASIC_INFORMATION, ntddk.h
		size  uintptr
		basic windows.PROCESS_BASIC_INFORMATION
		flags uint32
	}
	info.size = unsafe.Sizeof(info)
	const deleting = 1 << 2 // IsProcessDeleting
	err := windows.NtQueryInformationProcess(process, windows.ProcessBasicInformation, unsafe.Pointer(&info), uint32(info.size), nil)
	return err != nil || info.flags&deleting != 0
}

var (
	iphlpapi    = windows.NewLazySystemDLL("iphlpapi.dll")
	initRoute   = iphlpapi.NewProc("InitializeIpForwardEntry")
	createRoute = iphlpapi.NewProc("CreateIpForwardEntry2")
	deleteRoute = iphlpapi.NewProc("DeleteIpForwardEntry2")
)

// nowhere adds, or deletes, a route to the loopback for each half of IPv4, so
// that they are nearer than any default route. Windows drops what comes there
// for another address. They are not kept over a restart of Windows, and a new
// start and `off` delete any that a crash left.
func nowhere(does *windows.LazyProc) {
	for _, half := range []byte{0, 128} {
		var r windows.MibIpForwardRow2
		initRoute.Call(uintptr(unsafe.Pointer(&r)))
		r.InterfaceIndex = 1 // the loopback's, always
		to := (*windows.RawSockaddrInet4)(unsafe.Pointer(&r.DestinationPrefix.Prefix))
		to.Family, to.Addr[0] = windows.AF_INET, half
		r.DestinationPrefix.PrefixLength = 1
		r.NextHop.Family = windows.AF_INET // 0.0.0.0, on the link
		r.Protocol = 3                     // MIB_IPPROTO_NETMGMT, as `route add` sets
		does.Call(uintptr(unsafe.Pointer(&r)))
	}
}
