package intercept

import (
	"context"
	"net/netip"
	"testing"
)

func TestSandboxIdentitiesMatchEveryValidatedAddress(t *testing.T) {
	ip1 := netip.MustParseAddr("93.184.216.7")
	ip2 := netip.MustParseAddr("93.184.216.8")
	base := WithSandboxIdentities(context.Background(), " Example.COM. ", []netip.Addr{ip1, ip2, netip.MustParseAddr("::ffff:93.184.216.7")})
	for _, addr := range []string{"93.184.216.7:443", "93.184.216.8:443", "[::ffff:93.184.216.8]:443"} {
		host, ips, ok := sandboxIdentitiesFor(base, addr)
		if !ok || host != "example.com" || len(ips) != 2 || ips[0] != ip1 || ips[1] != ip2 {
			t.Fatalf("sandboxIdentitiesFor(%q) = (%q, %v, %v)", addr, host, ips, ok)
		}
	}
	if _, _, ok := sandboxIdentitiesFor(base, "93.184.216.9:443"); ok {
		t.Fatal("an address not validated for the host matched the identity")
	}
}
