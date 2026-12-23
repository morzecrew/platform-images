package main

// The network the filters name: the TUN's adapter, which comes and goes with
// Xray, and the adapters this PC shares its connection on.

import (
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
	addresses []netip.Prefix // the TUN's, each whole
	guests    []uint64       // the LUIDs of the adapters it shares its connection on
}

func (a network) equal(b network) bool {
	return a.tun == b.tun && slices.Equal(a.addresses, b.addresses) && slices.Equal(a.guests, b.guests)
}

// icsHost is this PC's own address on a mobile hotspot, or on another
// network it shares its connection with.
var icsHost = netip.MustParsePrefix("192.168.137.1/32")

// current reads the network. The TUN is known by the GUID Xray gives its
// adapter, the MD5 of its name, as any adapter can be renamed, the PC's own
// network's too.
//
// A guest's is one Hyper-V makes for a virtual switch this PC is on: WSL2's,
// the Default Switch, a NAT or an internal one. It has a Hyper-V MAC address,
// where an external switch's, this PC's own way out, has the network
// card's. So has the card of a PC that is itself a virtual machine, which
// has another driver, Microsoft Hyper-V Network Adapter.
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
		mac := a.PhysicalAddress[:min(a.PhysicalAddressLength, 3)]
		switch {
		case a.IfType == propVirtual && windows.BytePtrToString(a.AdapterName) == guid:
			slices.SortFunc(own, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
			now.tun, now.addresses = a.Luid, own
		case slices.Equal(mac, []byte{0x00, 0x15, 0x5d}) && !strings.HasPrefix(windows.UTF16PtrToString(a.Description), "Microsoft Hyper-V"),
			slices.Contains(own, icsHost):
			now.guests = append(now.guests, a.Luid)
		}
	}
	slices.Sort(now.guests)
	return now, nil
}

// watch sends on changed when an interface or an address comes, changes or
// goes, for as long as this process runs.
func watch(changed chan<- struct{}) error {
	notify := windows.NewCallback(func(context, row uintptr, kind uint32) uintptr {
		select {
		case changed <- struct{}{}:
		default: // one is waiting already
		}
		return 0
	})
	var h windows.Handle
	return errors.Join(
		windows.NotifyIpInterfaceChange(windows.AF_UNSPEC, notify, nil, false, &h),
		windows.NotifyUnicastIpAddressChange(windows.AF_UNSPEC, notify, nil, false, &h))
}
