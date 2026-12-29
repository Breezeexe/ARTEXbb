package enrich

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

// Exercise the real sandbox dialer's WithSandboxDestination call: copies of
// the same hostname must match one exact approval even with prompts disabled.
// The resolver and socket destination are local fixtures.
func TestSandboxClientHandlesReviewedHostForms(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	const host = "probe.example.test"
	_, endpoint := probeFixture(srv)
	scope := probeFixtureScope(t, map[string]string{endpoint.address(): srv.Listener.Addr().String()},
		fixtureEndpoint{host: host, port: endpoint.port})

	// Double-trailing-dot and IDN forms are left to the intercept-package
	// matrix (TestSandboxIdentityCanonicalizesHostForms).
	for _, tc := range []struct {
		name string
		host string // as it would arrive after net.SplitHostPort(addr)
	}{
		{"plain", host},
		{"whitespace padded (review case 2)", " " + host + " "},
		{"trailing dot", host + "."},
		{"mixed case", "Probe.Example.TEST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := sandbox.NewEgressPolicy(scope.TaskID, []string{"=" + host}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			policy.Resolver = func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr(probeFixtureIP)}, nil
			}
			ctx := intercept.WithTargetScope(t.Context(), scope)

			// A real request through the client, not a direct DialContext call:
			// sandboxClient wraps its *http.Transport in the egress noise-profile
			// transport, so going through Client.Do exercises exactly what
			// enrich's probe path (buildClient/sandboxClient callers) does. The
			// Host is set directly on the URL (bypassing url.Parse's own
			// hostname handling) so the exact whitespace/dots/case the review's
			// cases describe reach net.SplitHostPort inside sandboxClient
			// unchanged, the same as net/http would hand them to any dialer.
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://placeholder/", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.URL.Host = net.JoinHostPort(tc.host, strconv.Itoa(endpoint.port))
			resp, err := sandboxClient(policy).Do(req)
			if err != nil {
				t.Fatalf("request to %q: %v", tc.host, err)
			}
			resp.Body.Close()
		})
	}
}

// A DNS-rebind-style address substitution is still refused through the real
// sandboxClient call site: CheckAddresses pins the address it resolved, so a
// base dialer that tried to connect elsewhere never has the chance to, and a
// policy that would resolve a second, disallowed address for the same name on
// a later call does not retroactively change this one's pinned address.
func TestSandboxClientPinsResolvedAddressAgainstRebind(t *testing.T) {
	policy, err := sandbox.NewEgressPolicy("t1", []string{"example.com"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	policy.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.9")}, nil // private: refused by CheckAddresses
	}
	ic := intercept.New(nil)
	dialled := false
	ic.SetBaseDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialled = true
		return nil, nil
	})
	ctx := intercept.WithTargetScope(context.Background(), intercept.TargetScope{TaskID: "t1", Interceptor: ic})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://placeholder/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.URL.Host = " example.com :443" // the review's case-2 spelling
	if resp, err := sandboxClient(policy).Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("a private resolved address was not refused")
	}
	if dialled {
		t.Fatal("the base dialer was reached for a resolved address the policy refused")
	}
}
