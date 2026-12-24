package main

// The calls into the Windows Filtering Platform, through fwpuclnt.dll. The
// structures are laid out for amd64, the one platform this is built for.

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	fwpuclnt          = windows.NewLazySystemDLL("fwpuclnt.dll")
	engineOpen        = fwpuclnt.NewProc("FwpmEngineOpen0")
	engineClose       = fwpuclnt.NewProc("FwpmEngineClose0")
	transactionBegin  = fwpuclnt.NewProc("FwpmTransactionBegin0")
	transactionCommit = fwpuclnt.NewProc("FwpmTransactionCommit0")
	transactionAbort  = fwpuclnt.NewProc("FwpmTransactionAbort0")
	providerAdd       = fwpuclnt.NewProc("FwpmProviderAdd0")
	providerGet       = fwpuclnt.NewProc("FwpmProviderGetByKey0")
	providerDelete    = fwpuclnt.NewProc("FwpmProviderDeleteByKey0")
	sublayerAdd       = fwpuclnt.NewProc("FwpmSubLayerAdd0")
	sublayerDelete    = fwpuclnt.NewProc("FwpmSubLayerDeleteByKey0")
	filterAdd         = fwpuclnt.NewProc("FwpmFilterAdd0")
	filterDelete      = fwpuclnt.NewProc("FwpmFilterDeleteByKey0")
	getAppID          = fwpuclnt.NewProc("FwpmGetAppIdFromFileName0")
	freeMemory        = fwpuclnt.NewProc("FwpmFreeMemory0")
)

const (
	authnWinNT = 10 // RPC_C_AUTHN_WINNT

	errFilterNotFound   = windows.Errno(0x80320003) // FWP_E_FILTER_NOT_FOUND
	errProviderNotFound = windows.Errno(0x80320005) // FWP_E_PROVIDER_NOT_FOUND
	errAlreadyExists    = windows.Errno(0x80320009) // FWP_E_ALREADY_EXISTS
	errSublayerNotFound = windows.Errno(0x80320007) // FWP_E_SUBLAYER_NOT_FOUND

	sessionDynamic = 1 // of an engine session: what it adds goes with it

	flagPersistent = 1 // of a filter, a provider and a sublayer
	flagBoottime   = 2 // of a filter, never with persistent

	actionBlock  = 0x1001
	actionPermit = 0x1002

	typeUint8    = 1
	typeUint16   = 2
	typeUint32   = 3
	typeUint64   = 4
	typeByteBlob = 12
	typeMAC      = 18 // FWP_BYTE_ARRAY6_TYPE
	typeV4Mask   = 0x100
	typeV6Mask   = 0x101
	typeRange    = 0x102

	matchEqual       = 0
	matchRange       = 5
	matchFlagsAllSet = 6
)

type (
	display struct{ name, description *uint16 }
	blob    struct {
		size uint32
		data *byte
	}
	// value is FWP_VALUE0 and FWP_CONDITION_VALUE0: a number of 32 bits at
	// most, or a pointer, which a runtime.Pinner keeps in place.
	value struct {
		kind uint32
		v    uintptr
	}
	condition struct {
		field windows.GUID
		match uint32
		value value
	}
	session struct {
		key        windows.GUID
		display    display
		flags      uint32
		txnWait    uint32
		processID  uint32
		sid        *windows.SID
		username   *uint16
		kernelMode int32
	}
	provider struct {
		key         windows.GUID
		display     display
		flags       uint32
		data        blob
		serviceName *uint16
	}
	sublayer struct {
		key      windows.GUID
		display  display
		flags    uint32
		provider *windows.GUID
		data     blob
		weight   uint16
	}
	filter struct {
		key             windows.GUID
		display         display
		flags           uint32
		provider        *windows.GUID
		data            blob
		layer           windows.GUID
		sublayer        windows.GUID
		weight          value
		conditions      uint32
		condition       *condition
		action          uint32
		callout         windows.GUID
		_               uint32
		providerContext windows.GUID
		_               uintptr
		id              uint64
		effectiveWeight value
	}
	valueRange struct{ low, high value }
	v4Mask     struct{ address, mask uint32 } // in host byte order
	v6Mask     struct {
		address [16]byte
		length  uint8
	}
)

// call makes one of the calls above, each of which returns its error code.
//
//go:uintptrescapes
func call(p *windows.LazyProc, args ...uintptr) error {
	if r, _, _ := p.Call(args...); r != 0 {
		return fmt.Errorf("%s: %w", p.Name, windows.Errno(r))
	}
	return nil
}

func wide(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

// withEngine runs f on the filter engine.
func withEngine(f func(engine uintptr) error) error {
	var engine uintptr
	if err := call(engineOpen, 0, authnWinNT, 0, 0, uintptr(unsafe.Pointer(&engine))); err != nil {
		return err
	}
	defer engineClose.Call(engine)
	return f(engine)
}

// transact runs f in one transaction: all it changed takes effect at once,
// or, on an error or a crash, none of it does.
func transact(f func(engine uintptr) error) error {
	return withEngine(func(engine uintptr) error {
		if err := call(transactionBegin, engine, 0); err != nil {
			return err
		}
		if err := f(engine); err != nil {
			transactionAbort.Call(engine)
			return err
		}
		return call(transactionCommit, engine)
	})
}

// clear deletes our filters by the first n of their keys, and says whether the
// first half of all of them holds any. It asks for each key there may be, as
// another build may have put in more, or at other layers.
func clear(engine uintptr, n int) (first bool, err error) {
	for i := range n {
		key := filterKey(i)
		err := call(filterDelete, engine, uintptr(unsafe.Pointer(&key)))
		if err != nil && !errors.Is(err, errFilterNotFound) {
			return false, err
		}
		first = first || err == nil && i < maxFilters/2
	}
	return first, nil
}

// remove deletes the filters, the sublayer and the provider.
func remove(engine uintptr) error {
	if _, err := clear(engine, maxFilters); err != nil {
		return err
	}
	key := sublayerKey
	if err := call(sublayerDelete, engine, uintptr(unsafe.Pointer(&key))); err != nil && !errors.Is(err, errSublayerNotFound) {
		return err
	}
	key = providerKey
	if err := call(providerDelete, engine, uintptr(unsafe.Pointer(&key))); err != nil && !errors.Is(err, errProviderNotFound) {
		return err
	}
	return nil
}

// there says whether the provider is in, and so the filters: they come and go
// with it, in one transaction.
func there() error {
	return withEngine(func(engine uintptr) error {
		key := providerKey
		var p *provider
		if err := call(providerGet, engine, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&p))); err != nil {
			return err
		}
		freeMemory.Call(uintptr(unsafe.Pointer(&p)))
		return nil
	})
}

// enter puts in the provider and the sublayer, and says whether they were
// there.
//
// The provider names no service, or the engine would leave its filters out
// at a boot that does not start that service. The sublayer is the heaviest
// there is, as Xray's own leak block's: a block here holds whatever another
// sublayer permits, and a permit here leaves the others, Windows Firewall's
// among them, to block.
func enter(engine uintptr) (bool, error) {
	name := display{name: wide("dotdash kill switch")}
	p := provider{key: providerKey, display: name, flags: flagPersistent}
	err := call(providerAdd, engine, uintptr(unsafe.Pointer(&p)), 0)
	had := errors.Is(err, errAlreadyExists)
	if err != nil && !had {
		return false, err
	}
	s := sublayer{key: sublayerKey, display: name, flags: flagPersistent, provider: &p.key, weight: 0xffff}
	if err := call(sublayerAdd, engine, uintptr(unsafe.Pointer(&s)), 0); err != nil && !errors.Is(err, errAlreadyExists) {
		return false, err
	}
	return had, nil
}

// replace puts the rules in, in place of those there, each as two filters: a
// persistent one, which the filter engine holds from its start on, and a
// boot-time one, which tcpip.sys holds from its own start until then.
// Windows takes no filter with both flags, and swaps the two sets at once.
//
// The new ones take the half of the keys the old ones do not hold: a filter
// added under a key deleted in the same transaction is in the engine, but
// Windows loses its boot-time copy, so the next boot starts without it. The
// last key is guestsPermit's, which stays as it is.
func replace(engine uintptr, rules []rule) error {
	if len(rules)*2 >= maxFilters/2 {
		return fmt.Errorf("%d rules are more than there are filter keys", len(rules))
	}
	from := 0
	if first, err := clear(engine, maxFilters-1); err != nil {
		return err
	} else if first {
		from = maxFilters / 2
	}
	for i, r := range rules {
		for j, flags := range []uint32{flagPersistent, flagBoottime} {
			if err := r.add(engine, from+i*2+j, flags); err != nil {
				return err
			}
		}
	}
	return nil
}

// add puts a rule in as one filter, under the key i.
func (r rule) add(engine uintptr, i int, flags uint32) error {
	ours := providerKey
	f := filter{
		key:        filterKey(i),
		display:    display{name: wide("dotdash kill switch: " + r.name)},
		flags:      flags,
		provider:   &ours,
		layer:      r.layer,
		sublayer:   sublayerKey,
		weight:     value{typeUint8, uintptr(r.weight)},
		conditions: uint32(len(r.when)),
		action:     r.action,
	}
	if len(r.when) > 0 {
		f.condition = &r.when[0]
	}
	if err := call(filterAdd, engine, uintptr(unsafe.Pointer(&f)), 0, 0); err != nil {
		return fmt.Errorf("%s: %w", r.name, err)
	}
	return nil
}

// addWhileOpen adds a rule under the last key, in a session of its own whose
// handle it gives: the filter goes when that is closed, as it is when this
// process ends. No handle is given once `off` took the sublayer out.
func (r rule) addWhileOpen() (uintptr, error) {
	var engine uintptr
	if err := call(engineOpen, 0, authnWinNT, 0, uintptr(unsafe.Pointer(&session{flags: sessionDynamic})), uintptr(unsafe.Pointer(&engine))); err != nil {
		return 0, err
	}
	// A `run` killed a moment ago may have one Windows is still to take out.
	key := filterKey(maxFilters - 1)
	filterDelete.Call(engine, uintptr(unsafe.Pointer(&key)))
	err := r.add(engine, maxFilters-1, 0)
	if err != nil {
		engineClose.Call(engine)
		engine = 0
	}
	if errors.Is(err, errSublayerNotFound) || errors.Is(err, errProviderNotFound) {
		err = nil
	}
	return engine, err
}

// appID is how the filter engine names a program: by its path on its volume.
func appID(path string) (*blob, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var id *blob
	if err := call(getAppID, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&id))); err != nil {
		return nil, err
	}
	defer freeMemory.Call(uintptr(unsafe.Pointer(&id)))
	data := append([]byte(nil), unsafe.Slice(id.data, id.size)...)
	return &blob{size: id.size, data: &data[0]}, nil
}
