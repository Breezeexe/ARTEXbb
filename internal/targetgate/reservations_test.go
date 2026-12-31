package targetgate

import (
	"net/netip"
	"testing"
)

func TestBrowserGatewaySetMatchesTranslatedForms(t *testing.T) {
	set := Reservations{
		hosts: map[string]bool{"gateway.example.test": true},
		ips: map[netip.Addr]bool{
			netip.MustParseAddr("203.0.113.7"):  true,
			netip.MustParseAddr("fd00:abcd::1"): true,
		},
	}
	// The NAT64 literal of a configured gateway names the same host the dial
	// would reach, so both matchers have to see it.
	for _, host := range []string{"64:ff9b::cb00:7107", "[64:ff9b::cb00:7107]"} {
		if !set.MatchesHost(host) {
			t.Errorf("matchesHost(%q) = false, want the translated gateway address to match", host)
		}
	}
	if !set.MatchesAddr(netip.MustParseAddr("64:ff9b::cb00:7107")) {
		t.Error("matchesAddr(64:ff9b::cb00:7107) = false, want the translated gateway address to match")
	}
	// An IPv6 gateway keeps matching on its own address, and the translation
	// does not widen the set to neighbours.
	if !set.MatchesHost("[fd00:abcd::1]") {
		t.Error("an explicitly configured IPv6 gateway stopped matching")
	}
	if !set.MatchesAddr(netip.MustParseAddr("fd00:abcd::1")) {
		t.Error("matchesAddr(fd00:abcd::1) = false, want the configured IPv6 gateway to match")
	}
	if set.MatchesHost("64:ff9b::cb00:7108") {
		t.Error("a different address behind the same prefix matched the gateway")
	}
	if set.MatchesAddr(netip.MustParseAddr("64:ff9b::cb00:7108")) {
		t.Error("matchesAddr accepted a different address behind the same prefix")
	}
	if !set.MatchesHost("gateway.example.test") {
		t.Error("a configured gateway host stopped matching")
	}
	// A gateway configured in a translating form is also the IPv4 host it
	// carries, so a request that names the plain address matches too.
	translated := Reservations{hosts: map[string]bool{}, ips: map[netip.Addr]bool{}}
	translated.addAddr(netip.MustParseAddr("64:ff9b::a00:5"))
	if !translated.MatchesHost("10.0.0.5") {
		t.Error("matchesHost(10.0.0.5) = false, want the translated gateway to match")
	}
	if !translated.MatchesAddr(netip.MustParseAddr("10.0.0.5")) {
		t.Error("matchesAddr(10.0.0.5) = false, want the translated gateway to match")
	}
	if !translated.MatchesHost("64:ff9b::a00:5") || !translated.MatchesAddr(netip.MustParseAddr("64:ff9b::a00:5")) {
		t.Error("the configured form itself stopped matching")
	}
	if translated.MatchesHost("10.0.0.6") {
		t.Error("a neighbouring address matched the gateway")
	}
	// A 6to4 address carries its tunnel endpoint, not the destination it reaches,
	// so it must not deny a service that happens to sit at that endpoint.
	sixToFour := Reservations{hosts: map[string]bool{}, ips: map[netip.Addr]bool{}}
	sixToFour.addAddr(netip.MustParseAddr("2002:cb00:7101::"))
	if sixToFour.MatchesHost("203.0.113.1") || sixToFour.MatchesAddr(netip.MustParseAddr("203.0.113.1")) {
		t.Error("a 6to4 gateway was treated as an alias of its tunnel endpoint")
	}
	if !sixToFour.MatchesHost("2002:cb00:7101::") {
		t.Error("the configured 6to4 address stopped matching itself")
	}
}
