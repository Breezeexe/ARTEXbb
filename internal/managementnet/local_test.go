package managementnet

import (
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestExternalDestinationsFollowInterfaceChanges(t *testing.T) {
	original := interfaces
	t.Cleanup(func() { interfaces = original })
	addrs := []net.Addr{&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}}
	var listErr error
	interfaces = &localAddrs{list: func() ([]net.Addr, error) { return addrs, listErr }}
	ip := netip.MustParseAddr("93.184.216.5")
	prefix := netip.MustParsePrefix("93.184.216.0/24")
	check := func(wantDenied bool) {
		t.Helper()
		if got := IsNonPublic(ip); got != wantDenied {
			t.Errorf("address denied = %t, want %t", got, wantDenied)
		}
		if got := IsNonPublicPrefix(prefix); got != wantDenied {
			t.Errorf("prefix denied = %t, want %t", got, wantDenied)
		}
	}
	check(false)
	addrs = append(addrs, &net.IPNet{IP: net.IP(ip.AsSlice()), Mask: net.CIDRMask(24, 32)})
	check(true)
	addrs = addrs[:1]
	check(false)
	listErr = errors.New("netlink unavailable")
	check(true)
	if denied, err := IsNonPublicChecked(ip); !denied || !errors.Is(err, listErr) {
		t.Errorf("inventory failure = %v, %v; want denial and the error", denied, err)
	}
	listErr = nil
	check(false)
	addrs = append(addrs, &net.IPAddr{}) // malformed inventory entry
	check(true)
}

func TestLocalInterfaceAddresses(t *testing.T) {
	addrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("203.0.113.7"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("2001:db8::7"), Mask: net.CIDRMask(64, 128)},
	}
	var err error
	reads := 0
	l := &localAddrs{list: func() ([]net.Addr, error) {
		reads++
		return addrs, err
	}}
	check := func(want bool, raws ...string) {
		t.Helper()
		for _, raw := range raws {
			if got := l.contains(netip.MustParseAddr(raw)); got != want {
				t.Errorf("contains(%s) = %v, want %v", raw, got, want)
			}
		}
	}
	// The other addresses of the same network are other machines.
	check(false, "203.0.113.6", "203.0.113.8", "203.0.113.0", "2001:db8::8", "192.0.2.7", "64:ff9b::cb00:7106")
	check(true, "203.0.113.7", "::ffff:203.0.113.7", "64:ff9b::cb00:7107", "2002:cb00:7107::1", "2001:db8::7", "2001:db8::7%eth0")
	if l.contains(netip.Addr{}) {
		t.Error("an invalid address is local")
	}
	// The next check sees an address that moved, without a grace period.
	addrs = []net.Addr{&net.IPNet{IP: net.ParseIP("198.51.100.4"), Mask: net.CIDRMask(32, 32)}}
	check(false, "203.0.113.7")
	check(true, "198.51.100.4")

	// A failed refresh denies even previously unknown addresses and is retried.
	err, addrs = errors.New("netlink"), nil
	reads = 0
	check(true, "198.51.100.4", "93.184.216.5")
	if reads != 2 {
		t.Errorf("%d readings after a failure, want one per call", reads)
	}
	err = nil
	check(false, "198.51.100.4")
}

func TestLocalInterfaceInitialReadFailureFailsClosed(t *testing.T) {
	err := errors.New("netlink unavailable")
	var addrs []net.Addr
	reads := 0
	l := &localAddrs{list: func() ([]net.Addr, error) {
		reads++
		return addrs, err
	}}
	// Before any reading succeeds, every valid candidate is treated as local
	// so host-owned public addresses are not opened while lookup fails.
	for _, raw := range []string{"203.0.113.7", "2001:db8::7", "64:ff9b::cb00:7107"} {
		if !l.contains(netip.MustParseAddr(raw)) {
			t.Errorf("initial failure: contains(%s) = false, want true (fail closed)", raw)
		}
	}
	if l.contains(netip.Addr{}) {
		t.Error("initial failure: an invalid address must not be treated as local")
	}
	if reads != 3 {
		t.Errorf("initial failure: %d readings, want 3 (one retry per valid check)", reads)
	}

	// Once a reading succeeds, normal membership applies.
	err = nil
	addrs = []net.Addr{&net.IPNet{IP: net.ParseIP("203.0.113.7"), Mask: net.CIDRMask(24, 32)}}
	if !l.contains(netip.MustParseAddr("203.0.113.7")) {
		t.Error("after recovery: host address not seen as local")
	}
	if l.contains(netip.MustParseAddr("203.0.113.8")) {
		t.Error("after recovery: non-host address still treated as local")
	}

	// An empty successful inventory is different from a failed read.
	empty := &localAddrs{list: func() ([]net.Addr, error) {
		return nil, nil
	}}
	if empty.contains(netip.MustParseAddr("203.0.113.7")) {
		t.Error("empty successful read: non-local address treated as local")
	}
}

func TestIsLocalInterfaceReadsThisHost(t *testing.T) {
	if !IsLocalInterface(netip.MustParseAddr("127.0.0.1")) {
		t.Error("the loopback address is not seen")
	}
	if IsLocalInterface(netip.MustParseAddr("192.0.2.1")) {
		t.Error("a documentation address is seen as local")
	}
}
