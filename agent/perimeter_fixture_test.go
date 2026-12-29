package agent

import (
	"context"
	"net"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
)

const evidenceFixtureIP = "93.184.216.34"

// approvedFixtureScope adds persisted operator approvals only for
// the named synthetic fixture targets. Neither DNS nor the test socket opener can
// send traffic anywhere not explicitly configured by the test.
func approvedFixtureScope(t *testing.T, ctx context.Context, dialer *testDialer, hosts ...string) context.Context {
	t.Helper()
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTaskWithOptions("local transport fixture", "exercise an explicitly approved local fixture", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.DeleteTask(task.ID); err != nil {
			t.Errorf("delete fixture task: %v", err)
		}
	})
	for _, host := range hosts {
		kind := "subdomain"
		if _, err := netip.ParseAddr(host); err == nil {
			kind = "ip"
		}
		if _, err := d.Assets().AddOperatorScope(task.ID, kind, host, "local fixture approval"); err != nil {
			t.Fatalf("approve fixture %q: %v", host, err)
		}
	}
	ic := intercept.New(d)
	ic.SetDerivedExemptions(func() []string { return nil })
	ic.SetResolver(newTableResolver())
	ic.SetBaseDialer(dialer.dial)
	return intercept.WithTargetScope(ctx, intercept.TargetScope{
		TaskID: strconv.FormatInt(task.ID, 10), Enabled: func() bool { return false }, Interceptor: ic,
	})
}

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
		ctx = approvedFixtureScope(t, ctx, dialer, evidenceFixtureIP)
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
	ctx, addr := routeEvidenceAddress(t, ctx, srv.Listener.Addr().String())
	u.Host = addr
	srv.URL = u.String()
	return ctx
}

func TestEvidenceFixtureRefusesUnknownRoutesAndNonPublicTargets(t *testing.T) {
	d := newTestDialer()
	ctx := approvedFixtureScope(t, t.Context(), d, evidenceFixtureIP)
	for _, addr := range []string{"127.0.0.1:1", "198.51.100.1:80", "93.184.216.35:80"} {
		conn, err := intercept.PinnedDialer("WebFetch", true)(ctx, "tcp", addr)
		if conn != nil {
			_ = conn.Close()
		}
		if err == nil || conn != nil {
			t.Fatalf("unapproved destination %s was opened", addr)
		}
	}
	if calls := d.calls(); len(calls) != 0 {
		t.Fatalf("unapproved destinations reached the fixture opener: %v", calls)
	}
}
