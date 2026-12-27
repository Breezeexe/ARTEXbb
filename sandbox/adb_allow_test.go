package sandbox

import (
	"context"
	"net/netip"
	"testing"
)

func TestParseADBAllowEndpoints(t *testing.T) {
	valid, dropped := ParseADBAllowEndpoints("tcp:127.0.0.1:5555, 192.168.1.50:5555\n[::1]:5555 10.0.0.5:5037 10.0.0.5:5037")
	want := []string{"127.0.0.1:5555", "192.168.1.50:5555", "[::1]:5555", "10.0.0.5:5037"}
	if len(dropped) != 0 {
		t.Fatalf("dropped = %v, want none", dropped)
	}
	if len(valid) != len(want) {
		t.Fatalf("valid = %v, want %v", valid, want)
	}
	for i, ep := range valid {
		if ep.String() != want[i] {
			t.Fatalf("valid[%d] = %s, want %s", i, ep, want[i])
		}
	}
	_, dropped = ParseADBAllowEndpoints("192.168.1.50, 192.168.1.0/24, emulator.local:5555, 169.254.169.254:80, 100.100.100.200:80, 100.64.0.1:5555, 0.0.0.0:5555, 224.0.0.1:5555, 192.168.1.50:0, 192.168.1.50:70000")
	if len(dropped) != 10 {
		t.Fatalf("dropped = %v, want 10 entries", dropped)
	}
}

func TestADBEndpointRequiresPublicScopeAndSerial(t *testing.T) {
	ep := netip.MustParseAddrPort("93.184.216.34:5037")
	for _, scope := range [][]string{nil, {ep.Addr().String()}} {
		pol, err := NewEgressPolicy("t1", nil, scope, nil)
		if err != nil {
			t.Fatal(err)
		}
		pol.ADBEndpoints = []netip.AddrPort{ep}

		if _, err := pol.Check(t.Context(), ep.Addr().String(), 5037, "socks5"); err == nil {
			t.Fatal("configured endpoint without a serial must be refused")
		}
		pol.ADBSerial = "emulator-5554"
		for _, proto := range []string{"socks5", "capture-socks5"} {
			addr, err := pol.Check(t.Context(), ep.Addr().String(), 5037, proto)
			if (err == nil) != (len(scope) > 0) || err == nil && addr != ep.Addr() {
				t.Fatalf("%s with scope %v: addr=%v err=%v", proto, scope, addr, err)
			}
		}

		// Asset blocks and infrastructure protections both outrank the filter.
		if err := pol.SetDeny([]DenyRule{{Kind: "exact_ip", Pattern: ep.Addr().String()}}); err != nil {
			t.Fatal(err)
		}
		if _, err := pol.Check(t.Context(), ep.Addr().String(), 5037, "socks5"); err == nil {
			t.Fatal("blocked IP must stay denied even over SOCKS5")
		}
	}
}

func TestADBEndpointPreservedAcrossReloadAndBlocksManagementNet(t *testing.T) {
	ctx := context.Background()
	pol, err := NewEgressPolicy("t1", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := netip.MustParseAddrPort("93.184.216.34:5037")
	pol.ADBEndpoints = []netip.AddrPort{ep}
	pol.ADBSerial = "emulator-5554"
	pol.Reload = func(context.Context) (*EgressPolicy, error) {
		return NewEgressPolicy("t1", nil, []string{ep.Addr().String()}, nil)
	}
	if addr, err := pol.Check(ctx, "93.184.216.34", 5037, "socks5"); err != nil || addr.String() != "93.184.216.34" {
		t.Fatalf("reload dropped ADBEndpoints: addr=%v err=%v", addr, err)
	}

	// Defense-in-depth: even if a caller populates ADBEndpoints directly with a
	// management-network IP, checkTarget must still refuse it.
	pol2, err := NewEgressPolicy("t2", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pol2.ADBEndpoints = []netip.AddrPort{netip.MustParseAddrPort("100.64.0.1:5037")}
	pol2.ADBSerial = "emulator-5554"
	if _, err := pol2.Check(ctx, "100.64.0.1", 5037, "socks5"); err == nil {
		t.Fatal("management-network ADB endpoint must stay denied")
	}
}

func TestADBDeviceConfigured(t *testing.T) {
	cases := []struct {
		name      string
		endpoints string
		serial    string
		want      bool
	}{
		{"empty", "", "", false},
		{"endpoint_only", "172.22.0.3:5037", "", false},
		{"serial_only", "", "emulator-5554", false},
		{"invalid_endpoint", "emulator.local:5037", "emulator-5554", false},
		{"invalid_serial", "172.22.0.3:5037", "bad serial with spaces", false},
		{"both_valid", "172.22.0.3:5037", "emulator-5554", true},
		{"tcp_prefix_and_valid_serial", "tcp:127.0.0.1:5037", "127.0.0.1:5555", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ARTEX_ADB_ENDPOINTS", tc.endpoints)
			t.Setenv("ARTEX_ADB_SERIAL", tc.serial)
			if got := ADBDeviceConfigured(); got != tc.want {
				t.Fatalf("ADBDeviceConfigured() = %v, want %v", got, tc.want)
			}
		})
	}
}
