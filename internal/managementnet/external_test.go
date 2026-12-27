package managementnet_test

import (
	"net/netip"
	"testing"

	"github.com/Autumn-27/artex/internal/managementnet"
)

func TestExternalDestinations(t *testing.T) {
	for _, raw := range []string{
		"0.0.0.1", "127.0.0.2", "::ffff:10.0.0.1", "100.72.1.1", "172.20.1.1", "192.168.3.1",
		"169.254.169.254", "168.63.129.16", "192.0.0.192", "198.18.0.1", "203.0.113.1",
		"224.0.0.1", "255.255.255.255", "::", "::1", "fe80::1%lo", "fd00::1", "ff02::1",
		"64:ff9b::a00:1", "64:ff9b:1::1", "2002:7f00:1::", "2001:db8::1", "2001::1",
	} {
		if !managementnet.IsNonPublic(netip.MustParseAddr(raw)) {
			t.Errorf("external destination accepted: %s", raw)
		}
	}
	if !managementnet.IsNonPublic(netip.Addr{}) {
		t.Error("missing address accepted")
	}
	for _, raw := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if managementnet.IsNonPublic(netip.MustParseAddr(raw)) {
			t.Errorf("public address refused: %s", raw)
		}
	}
}

func TestExternalPrefixes(t *testing.T) {
	for _, raw := range []string{"0.0.0.0/0", "8.0.0.0/6", "168.63.129.0/24", "2000::/3", "::ffff:10.0.0.0/120"} {
		if !managementnet.IsNonPublicPrefix(netip.MustParsePrefix(raw)) {
			t.Errorf("prefix includes a protected destination: %s", raw)
		}
	}
	if managementnet.IsNonPublicPrefix(netip.MustParsePrefix("1.1.1.0/24")) {
		t.Error("public prefix refused")
	}
}

func TestInternalNames(t *testing.T) {
	for _, host := range []string{"", "db", "localhost.", "metrics.LoCaL.", "db.svc.cluster.local", "db.svc",
		"metadata.google.internal", "gateway.docker.internal", "router.home.arpa", "db.localdomain", "a.lan",
		"a.corp", "app。ＬＯＣＡＬ", "bad..name", "a.123", "127.1", "0x7f.0x1", "example.com/path"} {
		if !managementnet.IsInternalName(host) {
			t.Errorf("accepted internal or ambiguous name %q", host)
		}
	}
	for _, host := range []string{"service.example.org.", "local.example.org", "notinternal.example", "пример.рф"} {
		if managementnet.IsInternalName(host) {
			t.Errorf("rejected external name %q", host)
		}
	}
}
