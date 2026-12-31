package targetgate

import (
	"context"
	"net/netip"
	"strings"

	"github.com/Autumn-27/artex/internal/managementnet"
	"golang.org/x/net/idna"
)

// ReservedHost uses the same IDNA spelling as a target lookup, even for
// internal services. A malformed inventory entry is not an empty inventory.
func ReservedHost(raw string) (string, error) {
	h := strings.TrimSpace(raw)
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if ip.Zone() != "" {
			return "", ErrUnavailable
		}
		return ip.Unmap().String(), nil
	}
	ascii, err := idna.Lookup.ToASCII(h)
	ascii = strings.TrimSuffix(strings.ToLower(ascii), ".")
	if err != nil || ascii == "" || len(ascii) > 253 {
		return "", ErrUnavailable
	}
	for label := range strings.SplitSeq(ascii, ".") {
		if label == "" || len(label) > 63 {
			return "", ErrUnavailable
		}
	}
	return ascii, nil
}

// Reservations holds protected service hosts and their addresses, never grants.
type Reservations struct {
	hosts map[string]bool
	ips   map[netip.Addr]bool
}

func (g Reservations) MatchesHost(host string) bool {
	h, err := ReservedHost(host)
	if err != nil {
		return false
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return g.containsAddr(ip)
	}
	return g.hosts[h]
}

func (g Reservations) MatchesAddr(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	return ip.IsValid() && g.containsAddr(ip)
}

// addAddr records one gateway address together with the IPv4 address a
// translating form of it carries, so a request matches whichever form it names:
// a gateway configured as 64:ff9b::a00:5 is also the host 10.0.0.5. The exact
// address is kept as well, so an IPv6 gateway still matches on its own.
func (g Reservations) addAddr(ip netip.Addr) {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() {
		return
	}
	g.ips[ip] = true
	if v4, ok := gatewayAlias(ip); ok {
		g.ips[v4] = true
	}
}

// gatewayAlias returns the IPv4 address a NAT64 literal names, which is the
// address the dial actually reaches. A 6to4 address is not that: it carries the
// tunnel endpoint, and traffic to 2002:cb00:7101:: is not traffic to 203.0.113.1,
// so aliasing it would refuse an unrelated service that happens to sit at the
// endpoint. The local-use NAT64 prefix keeps its IPv4 at an operator-chosen
// offset, so the bytes that would be read are not an address either.
func gatewayAlias(ip netip.Addr) (netip.Addr, bool) {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || !ip.Is6() {
		return netip.Addr{}, false
	}
	b := ip.As16()
	if b[0] == 0x20 && b[1] == 0x02 { // 2002::/16, 6to4
		return netip.Addr{}, false
	}
	if managementnet.IsLocalUseNAT64(ip) {
		return netip.Addr{}, false
	}
	return managementnet.TranslatedIPv4(ip)
}

// containsAddr reports whether ip, or the IPv4 address it translates to, is a
// configured gateway. A NAT64 literal names the gateway's address without
// spelling it, and the dial would reach the same host, so the translated form
// has to match too. The exact lookup stays first, so a gateway configured as an
// IPv6 address still matches on its own.
func (g Reservations) containsAddr(ip netip.Addr) bool {
	if g.ips[ip] {
		return true
	}
	if v4, ok := gatewayAlias(ip); ok {
		return g.ips[v4]
	}
	return false
}

// ReserveHosts resolves the configured service inventory, not user input.
// Unknown addresses fail the entire check rather than dropping a reservation.
func ReserveHosts(ctx context.Context, hosts []string, lookup Lookup) (Reservations, error) {
	set := Reservations{hosts: map[string]bool{}, ips: map[netip.Addr]bool{}}
	for _, raw := range hosts {
		h, err := ReservedHost(raw)
		if err != nil {
			return Reservations{}, ErrUnavailable
		}
		set.hosts[h] = true
		if ip, err := netip.ParseAddr(h); err == nil {
			set.addAddr(ip)
			continue
		}
		if lookup == nil {
			return Reservations{}, ErrUnavailable
		}
		ips, err := lookup(ctx, h)
		if err != nil || len(ips) == 0 || ctx.Err() != nil {
			return Reservations{}, ErrUnavailable
		}
		for _, resolved := range ips {
			if !resolved.IsValid() || resolved.Zone() != "" {
				return Reservations{}, ErrUnavailable
			}
			set.addAddr(resolved)
		}
	}
	return set, nil
}

// CheckReserved checks exact names and aliases against the current service
// inventory. Callers supply either all-port reservations or only the hosts
// reserved for the destination port. Never resolve a supplied target here.
func CheckReserved(ctx context.Context, host string, answers []netip.Addr, services []string, lookup Lookup) error {
	if len(services) == 0 {
		return nil
	}
	h, _ := ReservedHost(host)
	for _, raw := range services {
		name, err := ReservedHost(raw)
		if err != nil {
			return ErrUnavailable
		}
		if h != "" && name == h {
			return ErrNonPublic
		}
	}
	set, err := ReserveHosts(ctx, services, lookup)
	if err != nil {
		return err
	}
	if set.MatchesHost(host) {
		return ErrNonPublic
	}
	for _, addr := range answers {
		if !addr.IsValid() || addr.Zone() != "" || set.MatchesAddr(addr) {
			return ErrNonPublic
		}
	}
	return nil
}
