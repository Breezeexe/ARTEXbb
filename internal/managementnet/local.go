package managementnet

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

// localTTL is how long one reading of the interface addresses is used.
const localTTL = 30 * time.Second

// localAddrs holds the addresses of the interfaces this process can see.
type localAddrs struct {
	list func() ([]net.Addr, error)
	now  func() time.Time

	mu     sync.Mutex
	set    map[netip.Addr]struct{}
	read   time.Time // last reading that succeeded
	loaded bool      // at least one reading succeeded
}

var interfaces = &localAddrs{list: net.InterfaceAddrs, now: time.Now}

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
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.refresh() {
		return true
	}
	_, ok := l.set[addr]
	return ok
}

func (l *localAddrs) overlaps(p netip.Prefix) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.refresh() {
		return true
	}
	for addr := range l.set {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// refresh runs with l.mu held. Never use a stale list after a failed read.
func (l *localAddrs) refresh() bool {
	if now := l.now(); !l.loaded || now.Sub(l.read) >= localTTL {
		list, err := l.list()
		if err != nil {
			return false
		}
		l.read, l.loaded = now, true
		l.set = make(map[netip.Addr]struct{}, len(list))
		for _, a := range list {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				l.set[p.Addr().Unmap().WithZone("")] = struct{}{}
			}
		}
	}
	return true
}
