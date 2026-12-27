package sandbox

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

// The isolated test runner assigns this public-shaped address to loopback.
func TestNameThatResolvesToThisHost(t *testing.T) {
	const own = "93.184.216.37"
	const other = "93.184.216.38"
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		t.Skipf("cannot verify test network isolation: %v", err)
	}
	found := false
	for _, iface := range interfaces {
		if prefix, err := netip.ParsePrefix(iface.String()); err == nil && prefix.Addr().String() == own {
			found = true
		}
	}
	if !found {
		t.Skip("public-shaped address was not configured in the isolated test network")
	}
	p := dnsPolicy(t, []string{own, other}, map[string][]string{
		"other.allowed.example": {other},
		"self.allowed.example":  {own},
		"both.allowed.example":  {other, own},
	})
	if ip, err := p.ResolveAndCheck(t.Context(), "other.allowed.example"); err != nil || ip.String() != other {
		t.Fatalf("public control: got %s, %v; want %s", ip, err, other)
	}
	for _, host := range []string{own, "self.allowed.example", "both.allowed.example"} {
		if _, err := p.ResolveAndCheck(t.Context(), host); !errors.Is(err, ErrEgressDenied) {
			t.Errorf("ResolveAndCheck(%s) = %v, want perimeter denial", host, err)
		}
		if err := p.CheckURL(t.Context(), "https://"+host+"/"); !errors.Is(err, ErrEgressDenied) {
			t.Errorf("CheckURL(%s) = %v, want perimeter denial", host, err)
		}
	}
}

// A panel policy has no never list; cloud metadata stays closed all the same.
func TestMetadataOverridesScope(t *testing.T) {
	p := dnsPolicy(t, []string{"0.0.0.0/0", "::/0"}, nil)
	for _, host := range []string{"192.0.1.193", "2600:9000::1"} {
		if _, err := p.ResolveAndCheck(context.Background(), host); err != nil {
			t.Errorf("%s next to an endpoint refused: %v", host, err)
		}
	}
	for _, host := range []string{"169.254.169.254", "192.0.0.192", "::ffff:192.0.0.192", "64:ff9b::c000:c0",
		"fd00:ec2::254", "fd00:c1::a9fe:a9fe", "fd00:42::42", "fd00:a9fe:a9fe::1", "fd00:100::100:200"} {
		if _, err := p.ResolveAndCheck(context.Background(), host); err == nil {
			t.Errorf("%s reached", host)
		}
	}
}

// The proxy's own test and the list the cluster's network policy uses agree.
func TestDefaultDeniedMatchesClusterList(t *testing.T) {
	for _, raw := range DefaultProxyDeniedCIDRs {
		if first := netip.MustParsePrefix(raw).Addr(); !isDefaultDeniedAddr(first) {
			t.Errorf("%s is in the cluster list, not in the proxy's", raw)
		}
	}
	for _, raw := range []string{"192.0.0.191", "192.0.0.193", "1.1.1.1"} {
		if isDefaultDeniedAddr(netip.MustParseAddr(raw)) {
			t.Errorf("%s is denied", raw)
		}
	}
}
