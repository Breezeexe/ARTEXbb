package mcphttp

import (
	"errors"
	"net"
	"testing"

	"github.com/Autumn-27/artex/internal/managementnet"
)

// TestEveryCanonicalMetadataEndpointIsBlocked keeps this transport in parity
// with notify: both refuse the shared list, so an endpoint added to it is
// refused here without another edit.
func TestEveryCanonicalMetadataEndpointIsBlocked(t *testing.T) {
	for _, addr := range managementnet.MetadataEndpoints() {
		if _, err := New(t.Context(), noReservedServices, "blocked", "http://"+net.JoinHostPort(addr.String(), "80")+"/mcp", nil, false, 1); !errors.Is(err, errMCPNonPublic) {
			t.Errorf("%s is not blocked", addr)
		}
	}
}
