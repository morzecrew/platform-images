package main

// The network the filters name: the TUN's adapter, which comes and goes with
// Xray, and the adapters this PC shares its connection on.

import (
	"bytes"
	"crypto/md5"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tunName is the name of Xray's tun inbound, which its adapter takes.
const tunName = "dotdash"

// propVirtual is IF_TYPE_PROP_VIRTUAL, a Wintun adapter's type.
const propVirtual = 53

// network is what the filters name, as it is now.
type network struct {
	tun       uint64         // the TUN's LUID, 0 while there is none
	index     uint32         // and its interface index
	addresses []netip.Prefix // the TUN's, each whole
	shared    []uint64       // the LUIDs of the adapters ICS shares its connection on
	virtual   []uint64       // the LUIDs of its own network cards, on a virtual machine
	gateways  [][6]byte      // the MACs of its adapters that are a virtual switch's guests' gateway
}

// equal says whether the standing filters name the same in both.
func (a network) equal(b network) bool {
	return a.tun == b.tun && slices.Equal(a.addresses, b.addresses) && slices.Equal(a.shared, b.shared) && slices.Equal(a.virtual, b.virtual)
}

// icsHost is this PC's own address on a mobile hotspot, or on another
// network it shares its connection with. Its guests are never let in: while
// Windows shares the PC's own connection it sends Xray's into the TUN, and
// nothing gets out at all.
var icsHost = netip.MustParsePrefix("192.168.137.1/32")

// virtualSwitch begins the MAC address Hyper-V gives this PC's adapter on a
// virtual switch. On a NAT's, the adapter is the guests' gateway, so it has an
// address. WSL2's mirrored mode has one with none, and is never let in: its
// guest picks the way out itself, and as a TUN starts Windows sends what it
// sent into the TUN by the PC's own network, for half a second.
var virtualSwitch = [3]byte{0x00, 0x15, 0x5d}

// current reads the network. The TUN is known by the GUID Xray gives its
// adapter, the MD5 of its name, as any adapter can be renamed, the PC's own
// network's too, and its own cards as a virtual machine by their driver.
func current() (network, error) {
	var now network
	sum := md5.Sum([]byte(tunName))
	guid := (*windows.GUID)(unsafe.Pointer(&sum[0])).String()
	size := uint32(16 << 10)
	var buf []byte
	for {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC,
			windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER,
			0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if errors.Is(err, windows.ERROR_NO_DATA) {
			return now, nil
		}
		if !errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			return now, err
		}
	}
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		var own []netip.Prefix
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if ip, ok := netip.AddrFromSlice(u.Address.IP()); ok {
				ip = ip.Unmap()
				own = append(own, netip.PrefixFrom(ip, ip.BitLen()))
			}
		}
		switch {
		case a.IfType == propVirtual && windows.BytePtrToString(a.AdapterName) == guid:
			slices.SortFunc(own, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
			now.tun, now.index, now.addresses = a.Luid, a.IfIndex, own
		case slices.Contains(own, icsHost):
			now.shared = append(now.shared, a.Luid)
		case strings.HasPrefix(windows.UTF16PtrToString(a.Description), "Microsoft Hyper-V Network Adapter"):
			now.virtual = append(now.virtual, a.Luid)
		case [3]byte(a.PhysicalAddress[:]) == virtualSwitch && slices.ContainsFunc(own, func(p netip.Prefix) bool { return p.Addr().Is4() && !p.Addr().IsLinkLocalUnicast() }):
			now.gateways = append(now.gateways, [6]byte(a.PhysicalAddress[:]))
		}
	}
	slices.Sort(now.shared)
	slices.Sort(now.virtual)
	slices.SortFunc(now.gateways, func(a, b [6]byte) int { return bytes.Compare(a[:], b[:]) })
	return now, nil
}

// routed says whether what has no route of its own leaves by an interface.
func routed(index uint32) bool {
	// 192.0.2.1 is nobody's, so it goes where the default route does.
	var best uint32
	err := windows.GetBestInterfaceEx(&windows.SockaddrInet4{Addr: [4]byte{192, 0, 2, 1}}, &best)
	return err == nil && best == index
}

// watch sends on each of changed when an interface, an address or a route
// comes, changes or goes, for as long as this process runs.
func watch(changed ...chan<- struct{}) error {
	told := windows.NewCallback(func(context, row uintptr, kind uint32) uintptr {
		for _, c := range changed {
			notify(c)
		}
		return 0
	})
	var h windows.Handle
	return errors.Join(
		windows.NotifyIpInterfaceChange(windows.AF_UNSPEC, told, nil, false, &h),
		windows.NotifyUnicastIpAddressChange(windows.AF_UNSPEC, told, nil, false, &h),
		windows.NotifyRouteChange2(windows.AF_INET, told, nil, false, &h))
}
