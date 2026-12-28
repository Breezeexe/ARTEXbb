package agent

import (
	"context"
	"net"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/Autumn-27/artex/intercept"
)

const evidenceFixtureIP = "93.184.216.34"

type evidenceFixtureRoutes struct{}

func routeEvidenceAddress(t *testing.T, ctx context.Context, local string) (context.Context, string) {
	t.Helper()
	_, port, err := net.SplitHostPort(local)
	if err != nil {
		t.Fatal(err)
	}
	dialer, ok := ctx.Value(evidenceFixtureRoutes{}).(*testDialer)
	if !ok {
		dialer = newTestDialer()
		ctx = webFetchScopeWithoutApprovals(ctx, dialer)
		ctx = context.WithValue(ctx, evidenceFixtureRoutes{}, dialer)
	}
	public := net.JoinHostPort(evidenceFixtureIP, port)
	dialer.route(public, local)
	return ctx, public
}

// Keep the real external-destination checks. Only the socket opener maps an
// exact public-shaped identity to its local test listener; unknown routes fail.
func routeEvidenceFixture(t *testing.T, ctx context.Context, srv *httptest.Server) context.Context {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	dialer, ok := ctx.Value(evidenceFixtureRoutes{}).(*testDialer)
	if !ok {
		dialer = newTestDialer()
		ctx = webFetchScopeWithoutApprovals(ctx, dialer)
		ctx = context.WithValue(ctx, evidenceFixtureRoutes{}, dialer)
	}
	dialer.route(net.JoinHostPort(evidenceFixtureIP, port), srv.Listener.Addr().String())
	u.Host = net.JoinHostPort(evidenceFixtureIP, port)
	srv.URL = u.String()
	return ctx
}

func TestEvidenceFixtureRefusesUnknownRoutesAndNonPublicTargets(t *testing.T) {
	d := newTestDialer()
	ctx := webFetchScopeWithoutApprovals(t.Context(), d)
	for _, addr := range []string{"127.0.0.1:1", "198.51.100.1:80", "93.184.216.35:80"} {
		conn, err := intercept.PinnedDialer("WebFetch", true)(ctx, "tcp", addr)
		if conn != nil {
			_ = conn.Close()
		}
		if err == nil || conn != nil {
			t.Fatalf("unmapped destination %s was opened", addr)
		}
	}
}
