//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

// get_ip_address used to run `ip addr show [dev] | grep 'inet '`. The same
// data comes from one rtnetlink RTM_GETADDR dump, which is what iproute2
// itself reads; the lines below reproduce iproute2's print_addrinfo.

const (
	// ifaFlagsAttr is IFA_FLAGS: the 32-bit flags superseding ifa_flags.
	ifaFlagsAttr = 8
	// ifaPermanent is IFA_F_PERMANENT; iproute2 prints "dynamic" without it.
	ifaPermanent = 0x80
)

// ipv4FlagNames lists the IPv4-applicable address flags in iproute2's
// ifa_flag_data order, with IFA_F_PERMANENT handled as "dynamic" when unset.
var ipv4FlagNames = []struct {
	mask uint32
	name string
}{
	{0x01, "secondary"},
	{ifaPermanent, "dynamic"},
	{0x200, "noprefixroute"},
	{0x400, "autojoin"},
}

// ipv4Address is one RTM_NEWADDR record of the dump.
type ipv4Address struct {
	IfIndex   uint32
	PrefixLen uint8
	Scope     uint8
	Flags     uint32
	Local     net.IP
	Address   net.IP
	Broadcast net.IP
	Anycast   net.IP
	Label     string
}

// listIPv4Addresses dumps the IPv4 addresses, ordered by interface index
// as `ip addr show` groups them; ifIndex 0 selects every interface.
//
// Example: addrs, err := listIPv4Addresses(0).
func listIPv4Addresses(ifIndex uint32) ([]ipv4Address, error) {
	rib, err := syscall.NetlinkRIB(syscall.RTM_GETADDR, syscall.AF_INET)
	if err != nil {
		return nil, fmt.Errorf("RTM_GETADDR dump: %w", err)
	}
	msgs, err := syscall.ParseNetlinkMessage(rib)
	if err != nil {
		return nil, fmt.Errorf("parsing RTM_GETADDR dump: %w", err)
	}

	var addrs []ipv4Address
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWADDR || len(m.Data) < syscall.SizeofIfAddrmsg {
			continue
		}
		ifa := (*syscall.IfAddrmsg)(unsafe.Pointer(&m.Data[0]))
		if ifa.Family != syscall.AF_INET || (ifIndex != 0 && ifa.Index != ifIndex) {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(&m)
		if err != nil {
			return nil, fmt.Errorf("parsing RTM_NEWADDR attributes: %w", err)
		}
		a := ipv4Address{IfIndex: ifa.Index, PrefixLen: ifa.Prefixlen, Scope: ifa.Scope, Flags: uint32(ifa.Flags)}
		for _, attr := range attrs {
			switch attr.Attr.Type {
			case syscall.IFA_LOCAL:
				a.Local = net.IP(attr.Value)
			case syscall.IFA_ADDRESS:
				a.Address = net.IP(attr.Value)
			case syscall.IFA_BROADCAST:
				a.Broadcast = net.IP(attr.Value)
			case syscall.IFA_ANYCAST:
				a.Anycast = net.IP(attr.Value)
			case syscall.IFA_LABEL:
				a.Label = strings.TrimRight(string(attr.Value), "\x00")
			case ifaFlagsAttr:
				if len(attr.Value) >= 4 {
					a.Flags = binary.NativeEndian.Uint32(attr.Value)
				}
			}
		}
		addrs = append(addrs, a)
	}
	sort.SliceStable(addrs, func(i, j int) bool { return addrs[i].IfIndex < addrs[j].IfIndex })
	return addrs, nil
}

// String formats the address as iproute2 prints its "inet" line.
//
// Example: "    inet 192.168.0.144/24 brd 192.168.0.255 scope global wlan0".
func (a ipv4Address) String() string {
	var b strings.Builder
	b.WriteString("    inet ")
	local := a.Local
	if local == nil {
		local = a.Address
	}
	b.WriteString(local.String())
	if a.Local != nil && a.Address != nil && !a.Local.Equal(a.Address) {
		fmt.Fprintf(&b, " peer %s", a.Address)
	}
	fmt.Fprintf(&b, "/%d ", a.PrefixLen)
	if a.Broadcast != nil {
		fmt.Fprintf(&b, "brd %s ", a.Broadcast)
	}
	if a.Anycast != nil {
		fmt.Fprintf(&b, "any %s ", a.Anycast)
	}
	fmt.Fprintf(&b, "scope %s ", routeScopeName(a.Scope))
	for _, f := range ipv4FlagNames {
		set := a.Flags&f.mask != 0
		if f.mask == ifaPermanent {
			set = !set
		}
		if set {
			b.WriteString(f.name + " ")
		}
	}
	b.WriteString(a.Label)
	return b.String()
}

// routeScopeName names an rtm scope as iproute2's rtnl_rtscope_n2a does.
func routeScopeName(scope uint8) string {
	switch scope {
	case syscall.RT_SCOPE_UNIVERSE:
		return "global"
	case syscall.RT_SCOPE_SITE:
		return "site"
	case syscall.RT_SCOPE_LINK:
		return "link"
	case syscall.RT_SCOPE_HOST:
		return "host"
	case syscall.RT_SCOPE_NOWHERE:
		return "nowhere"
	default:
		return fmt.Sprintf("%d", scope)
	}
}
