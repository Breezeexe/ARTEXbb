package sandbox

import "testing"

// HostInScope answers a declaration check without DNS (network_access uses
// it to tell the model a target is already allowed). A literal address a
// block rule covers is not in scope, whatever scope CIDR contains it.
func TestHostInScopeRefusesDeniedLiteralAddresses(t *testing.T) {
	p, err := NewEgressPolicy("deny-literal", []string{"example.com"}, []string{"93.184.216.0/24", "2600:9000:1::/48"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetDeny([]DenyRule{
		{Kind: "exact_ip", Pattern: "93.184.216.9"},
		{Kind: "cidr", Pattern: "93.184.216.128/25"},
		{Kind: "exact_ip", Pattern: "2600:9000:1::9"},
		{Kind: "cidr", Pattern: "2001:db8:1:ff00::/56"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{
		"93.184.216.9",          // exact_ip
		"93.184.216.128",        // first address of the blocked CIDR
		"93.184.216.200",        // inside the blocked CIDR
		"::ffff:93.184.216.9",   // IPv4-mapped form of a blocked address
		"::ffff:93.184.216.200", // IPv4-mapped form inside the blocked CIDR
		"2600:9000:1::9",        // exact_ip, IPv6
		"2001:db8:1:ff01::1",    // inside the blocked IPv6 CIDR
	} {
		if p.HostInScope(host) {
			t.Errorf("HostInScope(%q) = true for an address a block rule covers", host)
		}
	}
	for _, host := range []string{"93.184.216.10", "93.184.216.127", "2600:9000:1::10", "www.example.com"} {
		if !p.HostInScope(host) {
			t.Errorf("HostInScope(%q) = false, want true: no block rule covers it", host)
		}
	}
	// Without block rules the answer is the scope's alone.
	plain, err := NewEgressPolicy("deny-literal", nil, []string{"93.184.216.0/24"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !plain.HostInScope("93.184.216.9") || plain.HostInScope("93.184.217.1") {
		t.Fatal("HostInScope changed for a policy without block rules")
	}
}
