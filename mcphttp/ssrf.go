package mcphttp

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Autumn-27/artex/internal/managementnet"
	"golang.org/x/net/idna"
)

var (
	errMCPNonPublic = errors.New("mcp: destination is internal or non-public")
	errMCPUnknown   = errors.New("mcp: destination could not be determined")
	errMCPOpen      = errors.New("mcp: connection to the public destination failed")
	errMCPRedirect  = errors.New("mcp: refusing a redirect to another origin")
	errMCPRedirects = errors.New("mcp: stopped after 10 redirects")
)

type endpointDialer struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	open   func(context.Context, string, string) (net.Conn, error)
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
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return nil, errMCPUnknown
		}
		if managementnet.IsInternalName(ascii) {
			return nil, errMCPNonPublic
		}
		// A fully qualified lookup must not consult local DNS search suffixes.
		ips, err = d.lookup(ctx, "ip", strings.TrimSuffix(ascii, ".")+".")
		if err != nil || len(ips) == 0 {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errMCPUnknown
		}
	}
	for _, ip := range ips {
		if managementnet.IsNonPublic(ip) {
			return nil, errMCPNonPublic
		}
	}
	for _, ip := range ips {
		conn, err := d.open(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errMCPOpen
}

func mcpTransport(insecure bool) *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t = &http.Transport{}
	} else {
		t = t.Clone()
	}
	// A proxy or a custom TLS dialer must not select a different destination.
	t.Proxy = nil
	t.DialTLS, t.DialTLSContext = nil, nil
	t.DialContext = mcpEndpoint.dial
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
	case errors.Is(err, errMCPNonPublic):
		return errMCPNonPublic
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
