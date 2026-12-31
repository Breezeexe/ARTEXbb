package server

import (
	"net"
	"net/netip"
	"testing"
)

// Ranges that are not public Internet addresses but are neither RFC 1918 nor
// loopback: carrier-grade NAT, the benchmarking range, the IETF protocol
// assignments, the reserved class E block, "this network" 0.0.0.0/8, and NAT64
// and 6to4 addresses that embed a non-public IPv4 address.
var reservedModelAddrs = map[string][]string{
	"cgnat":         {"100.64.0.1", "100.127.255.254", "::ffff:100.64.0.1"},
	"benchmark":     {"198.18.0.1", "198.19.255.254"},
	"ietf_protocol": {"192.0.0.1", "192.0.0.170"},
	"reserved":      {"240.0.0.1", "250.1.2.3", "255.255.255.255"},
	"this_network":  {"0.0.0.1", "0.255.255.255", "::ffff:0.0.0.1"},
	"nat64":         {"64:ff9b::a9fe:a9fe", "64:ff9b::7f00:1"},
	"six_to_four":   {"2002:a9fe:a9fe::1", "2002:7f00:1::1"},
}

// The dial-time guard refuses the same ranges, so a name that changes its
// answer between the check and the connection gains nothing.
func TestLLMModelsDialGuardRefusesReservedRanges(t *testing.T) {
	t.Setenv(LLMPrivateEndpointsEnv, "")
	g := newModelURLGuard(&Server{})
	for _, a := range []string{"100.64.0.1", "198.18.0.1", "192.0.0.1", "240.0.0.1", "0.0.0.1", "64:ff9b::a9fe:a9fe", "2002:a9fe:a9fe::1"} {
		if err := g.blockDial("tcp", net.JoinHostPort(a, "443"), nil); err == nil {
			t.Errorf("dial to %s is allowed, want it refused", a)
		}
	}
	if err := g.blockDial("tcp", "93.184.216.34:443", nil); err != nil {
		t.Errorf("dial to a public address refused: %v", err)
	}
}

// An endpoint the operator listed in ARTEX_LLM_PRIVATE_ENDPOINTS may sit in
// carrier-grade NAT space (an overlay network) or in the benchmarking range
// (a fake-IP resolver), as it may in RFC 1918 space. The other reserved ranges
// and the metadata address inside 100.64.0.0/10 are never allowed.
func TestLLMModelsPrivateEndpointListCoversSharedRanges(t *testing.T) {
	s := &Server{}
	for a, wantBlocked := range map[string]bool{
		"100.64.0.1":         false,
		"198.18.0.1":         false,
		"10.0.0.1":           false,
		"100.100.100.200":    true, // Alibaba Cloud metadata
		"192.0.0.1":          true,
		"240.0.0.1":          true,
		"64:ff9b::a9fe:a9fe": true,
		"2002:a9fe:a9fe::1":  true,
		"169.254.169.254":    true,
	} {
		if got := s.isBlockedModelAddr(netip.MustParseAddr(a), true); got != wantBlocked {
			t.Errorf("allow-listed %s: blocked=%v, want %v", a, got, wantBlocked)
		}
	}
}

// A non-200 answer is reported by its status alone. Echoing the body turned
// the endpoint into a reader of whatever the contacted host returns.
