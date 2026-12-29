package sandbox

import (
	"context"
	"net"
	"net/netip"
	"testing"
)

// A NAT64 gateway connects 64:ff9b::a.b.c.d (RFC 6052) to a.b.c.d. No scope
// opens the NAT64 form of a default-denied or Never IPv4 address. The
// IPv4-mapped and IPv4-only rows check that those decisions do not change.
func TestEgressPolicyNAT64AndMappedForms(t *testing.T) {
	refused := []string{
		"64:ff9b::7f00:1",    // 127.0.0.1
		"64:ff9b::127.0.0.1", // same, dotted
		"64:FF9B::7F00:1",    // same, upper case
		"0064:ff9b:0000:0000:0000:0000:7f00:0001",
		"64:ff9b::",          // 0.0.0.0
		"64:ff9b::a00:1",     // 10.0.0.1
		"64:ff9b::ac10:1",    // 172.16.0.1
		"64:ff9b::c0a8:101",  // 192.168.1.1
		"64:ff9b::6440:1",    // 100.64.0.1, CGNAT
		"64:ff9b::a9fe:a9fe", // 169.254.169.254
		"64:ff9b::a83f:8110", // 168.63.129.16
		"64:ff9b::6464:64c8", // 100.100.100.200
		"64:ff9b::e000:1",    // 224.0.0.1
		"64:ff9b::ffff:ffff", // 255.255.255.255, last address of the prefix
		"64:ff9b::a9fe:a9fe%eth0",
		"::ffff:127.0.0.1",
		"::ffff:a9fe:a9fe",
		"::ffff:10.0.0.1",
		"64:ff9b::5db8:d80a",                 // public 93.184.216.10 translated
		"64:ff9b::1:0:0",                     // first address after 64:ff9b::/96
		"64:ff9a:ffff:ffff:ffff:ffff:7f00:1", // last address before it
		"2001:db8::1",
	}
	cases := []struct {
		name    string
		cidrs   []string
		never   []string
		allowed []string
		refused []string
	}{
		{name: "::/0", cidrs: []string{"::/0"}, allowed: []string{"2600:9000::1"}, refused: refused},
		{name: "64:ff9b::/96", cidrs: []string{"64:ff9b::/96"}, refused: refused},
		// An IPv4 scope opens the range, not its NAT64 form (as on Kubernetes).
		{name: "IPv4 scope", cidrs: []string{"::/0", "10.0.0.0/8"},
			refused: append(append([]string(nil), refused...), "10.0.0.1")},
		// A scope naming a NAT64 range does not open a denied address in it.
		{name: "NAT64 scope", cidrs: []string{"64:ff9b::a00:0/104", "64:ff9b::a9fe:a9fe/128", "64:ff9b::cb00:7100/120"},
			refused: []string{"64:ff9b::a00:1", "64:ff9b::a9fe:a9fe", "10.0.0.1", "64:ff9b::cb00:710a"}},
		// Never continues to override a public scope grant.
		{name: "never", cidrs: []string{"::/0", "93.184.216.0/24"}, never: []string{"93.184.216.7/32"},
			allowed: []string{"93.184.216.8"},
			refused: []string{"64:ff9b::5db8:d807", "93.184.216.7"}},
		// IPv4 decisions do not change: a literal needs an IPv4 scope.
		{name: "IPv4 only", cidrs: []string{"10.0.0.0/8", "93.184.216.0/24"},
			allowed: []string{"93.184.216.10", "::ffff:93.184.216.10"},
			refused: []string{"10.0.0.1", "127.0.0.1", "169.254.169.254", "192.168.1.1", "100.64.0.1", "64:ff9b::a00:1", "64:ff9b::5db8:d80a"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := NewEgressPolicy("nat64", nil, c.cidrs, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range c.never {
				p.Never = append(p.Never, netip.MustParsePrefix(n))
			}
			for _, h := range c.allowed {
				if _, err := p.ResolveAndCheck(context.Background(), h); err != nil {
					t.Errorf("ResolveAndCheck(%s) = %v, want allowed", h, err)
				}
				if err := p.CheckURL(context.Background(), "http://"+bracket(h)+"/"); err != nil {
					t.Errorf("CheckURL(%s) = %v, want allowed", h, err)
				}
			}
			for _, h := range c.refused {
				if _, err := p.ResolveAndCheck(context.Background(), bracket(h)); err == nil {
					t.Errorf("ResolveAndCheck(%s) allowed, want denied", h)
				}
				if err := p.CheckURL(context.Background(), "http://"+bracket(h)+":8080/"); err == nil {
					t.Errorf("CheckURL(%s) allowed, want denied", h)
				}
			}
		})
	}
}

// A scope domain answering NAT64 addresses is refused, even if a native
// public address is also returned or the translated address embeds public IPv4.
func TestEgressPolicyNAT64Answers(t *testing.T) {
	p := dnsPolicy(t, []string{"::/0"}, map[string][]string{
		"private.allowed.example": {"64:ff9b::a00:7"},
		"imds.allowed.example":    {"64:ff9b::a9fe:a9fe"},
		"public.allowed.example":  {"64:ff9b::5db8:d80a"},
		"mixed.allowed.example":   {"64:ff9b::a9fe:a9fe", "64:ff9b::5db8:d80a"},
		"v4mixed.allowed.example": {"93.184.216.10", "64:ff9b::a00:7"},
	})
	for _, h := range []string{"private", "imds", "public", "mixed", "v4mixed"} {
		host := h + ".allowed.example"
		if _, err := p.ResolveAndCheck(t.Context(), host); err == nil {
			t.Errorf("ResolveAndCheck(%s) allowed, want denied", host)
		}
		if err := p.CheckURL(t.Context(), "https://"+host+"/"); err == nil {
			t.Errorf("CheckURL(%s) allowed, want denied", host)
		}
	}
}

// The CONNECT, plain HTTP and SOCKS5 handlers dial through DialPinned: a
// refused NAT64 address is never dialled, a public one is dialled as checked.
func TestEgressPolicyNAT64DialPinned(t *testing.T) {
	p := dnsPolicy(t, []string{"::/0", "93.184.216.10"}, map[string][]string{"private.allowed.example": {"64:ff9b::a00:7"}})
	p.TargetCheck = checkFixtureTargets(t, map[string]string{"93.184.216.10:443": "93.184.216.10"})
	var dialled []string
	p.Dialer = func(_ context.Context, _, addr string) (net.Conn, error) {
		dialled = append(dialled, addr)
		c, s := net.Pipe()
		s.Close()
		return c, nil
	}
	for _, h := range []string{"64:ff9b::a9fe:a9fe", "[64:ff9b::7f00:1]", "64:ff9b::169.254.169.254", "private.allowed.example"} {
		if _, _, err := p.DialPinned(context.Background(), h, 443, "test"); err == nil {
			t.Errorf("DialPinned(%s) allowed, want denied", h)
		}
	}
	if len(dialled) != 0 {
		t.Fatalf("dialled %v, want nothing", dialled)
	}
	c, _, err := p.DialPinned(context.Background(), "93.184.216.10", 443, "test")
	if err != nil {
		t.Fatalf("DialPinned(public) = %v, want allowed", err)
	}
	c.Close()
	if len(dialled) != 1 || dialled[0] != "93.184.216.10:443" {
		t.Fatalf("dialled %v, want 93.184.216.10:443", dialled)
	}
}

func bracket(h string) string {
	if a, err := netip.ParseAddr(h); err == nil && a.Is6() {
		return "[" + h + "]"
	}
	return h
}
