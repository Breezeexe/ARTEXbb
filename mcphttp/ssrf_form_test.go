package mcphttp

import (
	"errors"
	"testing"
)

// The MCP guard knows the NAT64 well-known prefix; 6to4 carries the same IPv4
// destination in bytes 2-5 and was read as an ordinary IPv6 address, so a
// configured MCP endpoint could name 2002:7f00:1:: and reach 127.0.0.1.
func TestMCPGuardRefusesTranslatedAddressForms(t *testing.T) {
	for _, raw := range []string{
		"::ffff:127.0.0.1",
		"64:ff9b::7f00:1",   // NAT64 of 127.0.0.1
		"2002:7f00:1::",     // 6to4 of 127.0.0.1
		"64:ff9b::a9fe:1",   // NAT64 of 169.254.0.1
		"2002:a9fe:1::",     // 6to4 of 169.254.0.1
		"64:ff9b::e000:1",   // NAT64 of 224.0.0.1
		"2002:e000:1::",     // 6to4 of 224.0.0.1
		"64:ff9b:1::7f00:1", // RFC 8215 local-use NAT64
	} {
		if _, err := New(t.Context(), noReservedServices, "blocked", "http://["+raw+"]/mcp", nil, false, 1); !errors.Is(err, errMCPNonPublic) {
			t.Fatalf("%s: translated loopback/link-local address allowed", raw)
		}
	}
}
