package managementnet

import (
	"net/netip"
	"strings"

	"golang.org/x/net/idna"
)

// External actions have a stricter boundary than the application's own
// service clients. A task grant, pin or proxy must never relax it.
var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"),
	netip.MustParsePrefix("2001::/23"), // protocol assignments, including Teredo
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), // 6to4
	netip.MustParsePrefix("3fff::/20"),
}

var globalV6 = netip.MustParsePrefix("2000::/3")

// IsNonPublic refuses an indeterminate, special-use or host-owned address.
// Only native global unicast IPv6 is eligible; transition and translation
// ranges can reach endpoints other than the address written by the caller.
func IsNonPublic(addr netip.Addr) bool {
	denied, _ := IsNonPublicChecked(addr)
	return denied
}

// IsNonPublicChecked also reports an inventory error so settings readers can
// distinguish a transient failure from an ineligible stored address.
// A non-nil error always implies denial.
func IsNonPublicChecked(addr netip.Addr) (bool, error) {
	if !addr.IsValid() || addr.Zone() != "" {
		return true, nil
	}
	addr = addr.Unmap()
	if addr.Is6() && !globalV6.Contains(addr) {
		return true, nil
	}
	for _, p := range nonPublic {
		if p.Contains(addr) {
			return true, nil
		}
	}
	if IsMetadata(addr) {
		return true, nil
	}
	return interfaces.overlaps(netip.PrefixFrom(addr, addr.BitLen()))
}

// IsNonPublicPrefix checks the entire declared range, not just its base IP.
func IsNonPublicPrefix(p netip.Prefix) bool {
	if !p.IsValid() {
		return true
	}
	p = p.Masked()
	if p.Addr().Is4In6() && p.Bits() >= 96 {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	if p.Addr().Is6() && (p.Bits() < globalV6.Bits() || !globalV6.Contains(p.Addr())) {
		return true
	}
	for _, denied := range nonPublic {
		if p.Overlaps(denied) {
			return true
		}
	}
	for _, addr := range metadataAddrs {
		if p.Contains(addr) {
			return true
		}
	}
	local, _ := interfaces.overlaps(p)
	return local
}

// IsNonPublicHost is the DNS-free check for a declared host. A name
// passing it still needs all its addresses checked before each connection.
func IsNonPublicHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return IsNonPublic(addr)
	}
	return IsInternalName(host)
}

// IsInternalName runs before DNS. Single-label names depend on the local
// resolver search path. Reject numeric final labels too: clients disagree
// about treating shortened, octal and hex IP spellings as names.
func IsInternalName(host string) bool {
	h, err := idna.Lookup.ToASCII(host)
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if err != nil || len(h) > 253 || !strings.Contains(h, ".") {
		return true
	}
	for part := range strings.SplitSeq(h, ".") {
		if len(part) == 0 || len(part) > 63 {
			return true
		}
	}
	last := h[strings.LastIndexByte(h, '.')+1:]
	switch last {
	case "localhost", "local", "localdomain", "internal", "intranet", "lan", "home", "corp", "arpa", "svc", "docker", "onion", "invalid":
		return true
	}
	if strings.HasPrefix(last, "0x") {
		return strings.Trim(last[2:], "0123456789abcdef") == ""
	}
	return strings.Trim(last, "0123456789") == ""
}
