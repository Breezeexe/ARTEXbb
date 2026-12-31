package mcphttp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/internal/targetgate"
)

var (
	// ErrScopeDenied is safe to show instead of a raw policy or HTTP error.
	ErrScopeDenied  = errors.New("mcp: destination not approved by the current task policy")
	errMCPGate      = fmt.Errorf("%w: current Target Gate decision unavailable", ErrScopeDenied)
	errMCPNonPublic = errors.New("mcp: destination is internal or non-public")
	errMCPService   = errors.New("mcp: destination reserved for service use or service inventory unavailable")
	errMCPUnknown   = errors.New("mcp: destination could not be determined")
	errMCPOpen      = errors.New("mcp: connection to the public destination failed")
	errMCPRedirect  = errors.New("mcp: refusing a redirect to another origin")
	errMCPRedirects = errors.New("mcp: stopped after 10 redirects")
)

// ServiceCheck verifies the authority and every pinned address against the
// current service inventory before the transport opens a socket. Standalone
// service clients require this callback; scoped clients check the inventory
// through Target Gate and may supply an additional check.
type ServiceCheck func(context.Context, string, []netip.Addr) error

type endpointDialer struct {
	// nonPublic simulates a change in interface ownership in tests. Production
	// always uses the shared policy's address classification.
	nonPublic func(netip.Addr) bool
	check     ServiceCheck
	lookup    func(context.Context, string, string) ([]netip.Addr, error)
	open      func(context.Context, string, string) (net.Conn, error)
}

var mcpEndpoint = endpointDialer{
	lookup: (&net.Resolver{PreferGo: true, StrictErrors: true}).LookupNetIP,
	open:   (&net.Dialer{KeepAlive: 30 * time.Second}).DialContext,
}

// dial checks each new connection. A single internal address disqualifies the
// answer; dialing an IP instead of the name binds the socket to that answer
// without changing the HTTP authority or TLS certificate name.
func (d endpointDialer) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errMCPUnknown
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return nil, errMCPUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	scope, scoped := intercept.TargetScopeFromContext(ctx)
	if !scoped && d.check == nil {
		return nil, errMCPService
	}
	if scoped && scope.Interceptor == nil {
		return nil, errMCPGate
	}

	policy := targetgate.Policy{}
	if scoped {
		policy.BeforeLookup = intercept.LookupAllowed
	}
	if d.nonPublic != nil {
		policy.DenyIP = func(ip netip.Addr, _ int) error {
			if d.nonPublic(ip) {
				return targetgate.ErrNonPublic
			}
			return nil
		}
	}
	ips, err := policy.Resolve(ctx, host, portNumber, targetgate.DNS(d.lookup))
	if err != nil {
		return nil, mcpGateRefusal(err)
	}
	check := func(ctx context.Context, address string, ips []netip.Addr) error {
		if d.check != nil {
			if err := d.check(ctx, address, ips); err != nil {
				if errors.Is(err, ErrScopeDenied) {
					return ErrScopeDenied
				}
				return errMCPService
			}
		}
		if scoped {
			return scope.CheckPinnedDestination(ctx, "MCP", address, ips)
		}
		return nil
	}
	for _, ip := range ips {
		// A failed attempt can outlive the previous decision. Check the
		// authority and the entire answer before each literal socket.
		if err := policy.CheckSocket(ctx, host, portNumber, ips, check); err != nil {
			return nil, mcpGateRefusal(err)
		}
		addr := netip.AddrPortFrom(ip.Unmap(), uint16(portNumber))
		conn, err := d.open(ctx, network, addr.String())
		if err == nil {
			return conn, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errMCPOpen
}

func mcpGateRefusal(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, targetgate.ErrNonPublic):
		return errMCPNonPublic
	case errors.Is(err, targetgate.ErrResolve):
		return errMCPUnknown
	case errors.Is(err, targetgate.ErrUnavailable):
		return errMCPGate
	case errors.Is(err, errMCPService):
		return errMCPService
	}
	switch code, _ := intercept.IsTargetBlocked(err); code {
	case intercept.TargetNonPublic:
		return errMCPService
	case intercept.TargetGateUnavailable:
		return errMCPGate
	default:
		return ErrScopeDenied
	}
}

func mcpTransport(ctx context.Context, check ServiceCheck, insecure bool) *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t = &http.Transport{}
	} else {
		t = t.Clone()
	}
	// A proxy or a custom TLS dialer must not select a different destination.
	t.Proxy = nil
	t.DialTLS, t.DialTLSContext = nil, nil
	// A pooled connection would carry later requests past a new reservation
	// or a DNS change without running the dial checks again.
	t.DisableKeepAlives = true
	dialer := mcpEndpoint
	dialer.check = check
	// SSE owns a separate stream context. Capture the policy reader from
	// the original scope, not an authorization result or the session context.
	scope, scoped := intercept.TargetScopeFromContext(ctx)
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if scoped {
			ctx = intercept.WithTargetScope(ctx, scope)
		}
		return dialer.dial(ctx, network, addr)
	}
	if insecure {
		tc := &tls.Config{}
		if t.TLSClientConfig != nil {
			tc = t.TLSClientConfig.Clone()
		}
		tc.InsecureSkipVerify = true //nolint:gosec // explicit opt-out for self-signed MCP servers
		t.TLSClientConfig = tc
	}
	return t
}

// mcpRequestError keeps actionable, constant reasons without net/http's URLs
// (including query strings) or potentially secret-bearing transport errors.
func mcpRequestError(err error) error {
	switch {
	case errors.Is(err, errMCPGate):
		return errMCPGate
	case errors.Is(err, ErrScopeDenied):
		return ErrScopeDenied
	case errors.Is(err, errMCPNonPublic):
		return errMCPNonPublic
	case errors.Is(err, errMCPService):
		return errMCPService
	case errors.Is(err, errMCPUnknown):
		return errMCPUnknown
	case errors.Is(err, errMCPOpen):
		return errMCPOpen
	case errors.Is(err, errMCPRedirect):
		return errMCPRedirect
	case errors.Is(err, errMCPRedirects):
		return errMCPRedirects
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return errors.New("mcp: HTTP request failed")
	}
}
