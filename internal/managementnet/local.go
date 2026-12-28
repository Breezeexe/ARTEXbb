package managementnet

import (
	"net"
	"net/netip"
)

// Interface addresses can change between authorization and dial. Never reuse
// a previous reading, even if it succeeded only a moment ago.
type localAddrs struct {
	list func() ([]net.Addr, error)
}

var interfaces = &localAddrs{list: net.InterfaceAddrs}

// IsLocalInterface reports an address assigned to an interface of this host,
// also in its IPv4-mapped, NAT64 and 6to4 forms. A service bound to 0.0.0.0
// answers on every one of them, the public ones included, and no list of
// private ranges names those. In a container the host's own addresses are not
// visible: only the interfaces of its network namespace are.
func IsLocalInterface(addr netip.Addr) bool { return interfaces.contains(addr) }

func (l *localAddrs) contains(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap().WithZone("")
	if v4, ok := TranslatedIPv4(addr); ok {
		addr = v4
	}
	local, _ := l.overlaps(netip.PrefixFrom(addr, addr.BitLen()))
	return local
}

// A failed inventory is a denial, not evidence that the host owns no IPs.
func (l *localAddrs) overlaps(p netip.Prefix) (bool, error) {
	list, err := l.list()
	if err != nil {
		return true, err
	}
	for _, a := range list {
		addr, err := netip.ParsePrefix(a.String())
		if err != nil {
			return true, err
		}
		if p.Contains(addr.Addr().Unmap().WithZone("")) {
			return true, nil
		}
	}
	return false, nil
}
