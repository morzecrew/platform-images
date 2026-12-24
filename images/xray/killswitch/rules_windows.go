package main

// The kill switch's rules, as filters for the Windows Filtering Platform.

import (
	"encoding/binary"
	"net/netip"
	"runtime"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Our keys. The filters' are fixed, one after another from ...-0100-..., so
// that PowerShell can delete them with no killswitch.exe left to ask
// (README.md, "The kill switch"): never change them or their range.
var (
	providerKey = ourKey(0)
	sublayerKey = ourKey(1)
)

const maxFilters = 256

func ourKey(n uint16) windows.GUID {
	return windows.GUID{Data1: 0xb4f12f2c, Data2: n, Data3: 0x4e77, Data4: [8]byte{0xa0, 0x0b, 0xbd, 0xe3, 0x70, 0xe4, 0xa4, 0xcb}}
}

func filterKey(i int) windows.GUID { return ourKey(uint16(0x100 + i)) }

// fwpmu.h
var (
	layerConnect4 = windows.GUID{Data1: 0xc38d57d1, Data2: 0x05a7, Data3: 0x4c33, Data4: [8]byte{0x90, 0x4f, 0x7f, 0xbc, 0xee, 0xe6, 0x0e, 0x82}}
	layerConnect6 = windows.GUID{Data1: 0x4a72393b, Data2: 0x319f, Data3: 0x44bc, Data4: [8]byte{0x84, 0xc3, 0xba, 0x54, 0xdc, 0xb3, 0xb6, 0xb4}}
	layerAccept4  = windows.GUID{Data1: 0xe1cd9fe7, Data2: 0xf4b5, Data3: 0x4273, Data4: [8]byte{0x96, 0xc0, 0x59, 0x2e, 0x48, 0x7b, 0x86, 0x50}}
	layerAccept6  = windows.GUID{Data1: 0xa3b42c97, Data2: 0x9f04, Data3: 0x4672, Data4: [8]byte{0xb8, 0x7e, 0xce, 0xe9, 0xc4, 0x83, 0x25, 0x7f}}
	layerForward4 = windows.GUID{Data1: 0xa82acc24, Data2: 0x4ee1, Data3: 0x4ee1, Data4: [8]byte{0xb4, 0x65, 0xfd, 0x1d, 0x25, 0xcb, 0x10, 0xa4}}
	layerForward6 = windows.GUID{Data1: 0x7b964818, Data2: 0x19c7, Data3: 0x493a, Data4: [8]byte{0xb7, 0x1f, 0x83, 0x2c, 0x36, 0x84, 0xd2, 0x8c}}
	layerFrameIn  = windows.GUID{Data1: 0xeffb7edb, Data2: 0x0055, Data3: 0x4f9a, Data4: [8]byte{0xa2, 0x31, 0x4f, 0xf8, 0x13, 0x1a, 0xd1, 0x91}} // FWPM_LAYER_INBOUND_MAC_FRAME_ETHERNET

	fieldFlags            = windows.GUID{Data1: 0x632ce23b, Data2: 0x5167, Data3: 0x435c, Data4: [8]byte{0x86, 0xd7, 0xe9, 0x03, 0x68, 0x4a, 0xa8, 0x0c}}
	fieldApp              = windows.GUID{Data1: 0xd78e1e87, Data2: 0x8644, Data3: 0x4ea5, Data4: [8]byte{0x94, 0x37, 0xd8, 0x09, 0xec, 0xef, 0xc9, 0x71}}
	fieldProtocol         = windows.GUID{Data1: 0x3971ef2b, Data2: 0x623e, Data3: 0x4f9a, Data4: [8]byte{0x8c, 0xb1, 0x6e, 0x79, 0xb8, 0x06, 0xb9, 0xa7}}
	fieldLocalAddress     = windows.GUID{Data1: 0xd9ee00de, Data2: 0xc1ef, Data3: 0x4617, Data4: [8]byte{0xbf, 0xe3, 0xff, 0xd8, 0xf5, 0xa0, 0x89, 0x57}}
	fieldLocalPort        = windows.GUID{Data1: 0x0c1ba1af, Data2: 0x5765, Data3: 0x453f, Data4: [8]byte{0xaf, 0x22, 0xa8, 0xf7, 0x91, 0xac, 0x77, 0x5b}} // ICMP's type too
	fieldRemoteAddress    = windows.GUID{Data1: 0xb235ae9a, Data2: 0x1d64, Data3: 0x49b8, Data4: [8]byte{0xa4, 0x4c, 0x5f, 0xf3, 0xd9, 0x09, 0x50, 0x45}}
	fieldRemotePort       = windows.GUID{Data1: 0xc35a604d, Data2: 0xd22b, Data3: 0x4e1a, Data4: [8]byte{0x91, 0xb4, 0x68, 0xf6, 0x74, 0xee, 0x67, 0x4b}} // ICMP's code too
	fieldLocalInterface   = windows.GUID{Data1: 0x4cd62a49, Data2: 0x59c3, Data3: 0x4969, Data4: [8]byte{0xb7, 0xf3, 0xbd, 0xa5, 0xd3, 0x28, 0x90, 0xa4}}
	fieldNexthopInterface = windows.GUID{Data1: 0x93ae8f5b, Data2: 0x7f6f, Data3: 0x4719, Data4: [8]byte{0x98, 0xc8, 0x14, 0xe9, 0x74, 0x29, 0xef, 0x04}}
	fieldArrivalInterface = windows.GUID{Data1: 0x618a9b6d, Data2: 0x386b, Data3: 0x4136, Data4: [8]byte{0xad, 0x6e, 0xb5, 0x15, 0x87, 0xcf, 0xb1, 0xcd}}
	fieldInterfaceMAC     = windows.GUID{Data1: 0xf6e63dce, Data2: 0x1f4b, Data3: 0x4c6b, Data4: [8]byte{0xb6, 0xef, 0x11, 0x65, 0xe7, 0x1f, 0x8e, 0xe7}}
	fieldEtherType        = windows.GUID{Data1: 0xfd08948d, Data2: 0xa219, Data3: 0x4d52, Data4: [8]byte{0xbb, 0x98, 0x1a, 0x55, 0x40, 0xee, 0x7b, 0x4e}}
)

var (
	// The local network: the private ranges, link-local, multicast and
	// broadcast.
	lan = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("255.255.255.255/32"),
		netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("ff00::/8"),
	}
	noAddress = netip.MustParsePrefix("0.0.0.0/32")
	// Tailscale's, and its resolver.
	tailnets   = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}
	meshResolv = netip.MustParsePrefix("100.100.100.100/32")
)

// rule is one filter: the heaviest that matches in its layer decides.
type rule struct {
	name   string
	layer  windows.GUID
	weight uint8
	action uint32
	when   []condition // those of one field match when any of them does
}

const (
	weightBlock = iota // everything not permitted below
	weightPermit
	weightNoDNS // over the LAN, the tailnet and what bypass names
	weightMeshDNS
	weightInside
)

// rules is what leaves this PC, and what may reach it: whatever Xray sends;
// what stays on this PC; what goes through the TUN; DNS to a mesh VPN's
// resolver and to no other; DHCP, neighbour discovery and the LAN; and what
// bypass names. Nothing else, in either direction, nor when this PC forwards
// it for others. The conditions point at what pin holds.
func rules(pin *runtime.Pinner, xray *blob, apps []*blob, tailnet bool, now network) []rule {
	program := func(id *blob) condition {
		pin.Pin(id)
		pin.Pin(id.data)
		return condition{fieldApp, matchEqual, value{typeByteBlob, uintptr(unsafe.Pointer(id))}}
	}
	number := func(field windows.GUID, kind uint32, n uintptr) condition {
		return condition{field, matchEqual, value{kind, n}}
	}
	on := func(field windows.GUID, luid uint64) condition {
		p := new(uint64)
		*p = luid
		pin.Pin(p)
		return condition{field, matchEqual, value{typeUint64, uintptr(unsafe.Pointer(p))}}
	}
	// within matches an address in any of prefixes that are of the family.
	within := func(field windows.GUID, v6 bool, prefixes ...netip.Prefix) (when []condition) {
		for _, p := range prefixes {
			if p.Addr().Is6() != v6 {
				continue
			}
			if v6 {
				m := &v6Mask{p.Addr().As16(), uint8(p.Bits())}
				pin.Pin(m)
				when = append(when, condition{field, matchEqual, value{typeV6Mask, uintptr(unsafe.Pointer(m))}})
				continue
			}
			a := p.Addr().As4()
			m := &v4Mask{binary.BigEndian.Uint32(a[:]), ^uint32(0) << (32 - p.Bits())}
			pin.Pin(m)
			when = append(when, condition{field, matchEqual, value{typeV4Mask, uintptr(unsafe.Pointer(m))}})
		}
		return when
	}
	udp := number(fieldProtocol, typeUint8, windows.IPPROTO_UDP)
	dns := []condition{udp, number(fieldProtocol, typeUint8, windows.IPPROTO_TCP), number(fieldRemotePort, typeUint16, 53)}
	near := lan
	if tailnet {
		near = slices.Concat(lan, tailnets)
	}

	var all []rule
	for _, l := range []struct {
		key windows.GUID
		via windows.GUID // the interface beside the local address's own
		v6  bool
	}{
		{layerConnect4, fieldNexthopInterface, false},
		{layerAccept4, fieldArrivalInterface, false},
		{layerConnect6, fieldNexthopInterface, true},
		{layerAccept6, fieldArrivalInterface, true},
	} {
		permit := func(name string, weight uint8, when ...condition) {
			all = append(all, rule{name, l.key, weight, actionPermit, when})
		}
		block := func(name string, weight uint8, when ...condition) {
			all = append(all, rule{name, l.key, weight, actionBlock, when})
		}
		permit("Xray", weightInside, program(xray))
		permit("loopback", weightInside, condition{fieldFlags, matchFlagsAllSet, value{typeUint32, 1}})
		// By its LUID, and by its own addresses: Windows may give the LUID
		// of a TUN that has gone to another adapter.
		if own := within(fieldLocalAddress, l.v6, now.addresses...); len(own) > 0 {
			permit("the TUN", weightInside, append(own, on(fieldLocalInterface, now.tun), on(l.via, now.tun))...)
		}
		if !l.v6 {
			permit("DNS to a mesh VPN's resolver", weightMeshDNS, append(within(fieldRemoteAddress, false, meshResolv), dns...)...)
		}
		block("DNS", weightNoDNS, dns...)
		permit("the local network", weightPermit, within(fieldRemoteAddress, l.v6, near...)...)
		if l.v6 {
			permit("DHCPv6", weightPermit, udp, number(fieldLocalPort, typeUint16, 546), number(fieldRemotePort, typeUint16, 547))
			// ICMPv6 133 to 137: router and neighbour discovery, and redirects.
			ndp := []condition{number(fieldProtocol, typeUint8, windows.IPPROTO_ICMPV6), number(fieldRemotePort, typeUint16, 0)}
			for kind := uintptr(133); kind <= 137; kind++ {
				ndp = append(ndp, number(fieldLocalPort, typeUint16, kind))
			}
			permit("neighbour discovery", weightPermit, ndp...)
		} else {
			permit("DHCP", weightPermit, udp, number(fieldLocalPort, typeUint16, 68), number(fieldRemotePort, typeUint16, 67))
			// A guest's first question to this PC's DHCP server, before it has
			// an address of the local network.
			permit("DHCP from a guest", weightPermit, append(within(fieldRemoteAddress, false, noAddress),
				udp, number(fieldLocalPort, typeUint16, 67), number(fieldRemotePort, typeUint16, 68))...)
		}
		if len(apps) > 0 {
			var named []condition
			for _, id := range apps {
				named = append(named, program(id))
			}
			permit("bypass", weightPermit, named...)
		}
		block("everything else", weightBlock)
	}
	// What this PC routes for another device never meets the layers above, and
	// these know no program and no port, so it goes nowhere, with Xray up too.
	all = append(all, rule{"forwarded", layerForward4, weightBlock, actionBlock, nil}, rule{"forwarded", layerForward6, weightBlock, actionBlock, nil})
	// What Windows' two NATs forward, WinNAT and Internet Connection Sharing
	// (ICS), meets no IP layer at all, so guests are held where their frames
	// come in, which tells IP by a frame's type and knows no address: they
	// reach nothing over IP, this PC included, but by guestsPermit.
	frame := func(name string, weight uint8, action uint32, when ...condition) {
		all = append(all, rule{name, layerFrameIn, weight, action,
			append(when, number(fieldEtherType, typeUint16, 0x0800), number(fieldEtherType, typeUint16, 0x86dd))})
	}
	// Hyper-V makes an adapter for each virtual switch this PC is on, WSL2's,
	// the Default Switch, a NAT or an internal one, and gives it a MAC address
	// of its own range: by the range, so that one made while nothing of ours
	// runs is held too. An external switch's, which this PC goes out by, has
	// the network card's. On a virtual machine the card is in the range.
	low, high := new([6]byte), &[6]byte{3: 0xff, 0xff, 0xff}
	copy(low[:], virtualSwitch[:])
	copy(high[:], virtualSwitch[:])
	pin.Pin(low)
	pin.Pin(high)
	made := &valueRange{value{typeMAC, uintptr(unsafe.Pointer(low))}, value{typeMAC, uintptr(unsafe.Pointer(high))}}
	pin.Pin(made)
	frame("guests of a virtual switch", weightBlock, actionBlock, condition{fieldInterfaceMAC, matchRange, value{typeRange, uintptr(unsafe.Pointer(made))}})
	each := func(luids []uint64) (when []condition) {
		for _, luid := range luids {
			when = append(when, on(fieldLocalInterface, luid))
		}
		return when
	}
	if len(now.virtual) > 0 {
		frame("this PC's card, as a virtual machine", weightPermit, actionPermit, each(now.virtual)...)
	}
	if len(now.shared) > 0 {
		frame("a hotspot's guests", weightBlock, actionBlock, each(now.shared)...)
	}
	return all
}

// guestsPermit lets in the IPv4 of guests on the adapters with these MACs,
// above the holds on their frames: the TUN takes no IPv6. It is never one of
// rules (guests_windows.go).
func guestsPermit(pin *runtime.Pinner, gateways [][6]byte) rule {
	when := []condition{{fieldEtherType, matchEqual, value{typeUint16, 0x0800}}}
	for _, mac := range gateways {
		p := &mac
		pin.Pin(p)
		when = append(when, condition{fieldInterfaceMAC, matchEqual, value{typeMAC, uintptr(unsafe.Pointer(p))}})
	}
	return rule{"guests, while the TUN is up", layerFrameIn, weightPermit, actionPermit, when}
}
