package mcphttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
)

func noReservedServices(context.Context, string, []netip.Addr) error { return nil }

func TestLocalMCPTargetBlockedByDefault(t *testing.T) {
	t.Setenv("ARTEX_MCP_ALLOW_LOCAL", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the MCP endpoint was dialled despite the guard")
	}))
	defer srv.Close()

	ctx := context.Background()
	_, err := New(ctx, noReservedServices, "blocked", srv.URL, nil, false, 1)
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("streamable HTTP: want dial refusal, got %v", err)
	}
	_, err = NewSSE(ctx, noReservedServices, "blocked", srv.URL+"/sse", nil, false)
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("legacy SSE: want dial refusal, got %v", err)
	}
}

func TestLocalMCPTargetBlockedDespiteLegacyOptOut(t *testing.T) {
	t.Setenv("ARTEX_MCP_ALLOW_LOCAL", "1")
	var accepted atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			accepted.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	ctx := t.Context()
	const secret = "sensitive-query-value"
	raw := srv.URL + "/mcp?key=" + secret
	_, streamErr := New(ctx, noReservedServices, "blocked", raw, nil, false, 1)
	_, sseErr := NewSSE(ctx, noReservedServices, "blocked", raw, nil, false)
	for _, err := range []error{streamErr, sseErr} {
		if err == nil || !strings.Contains(err.Error(), "non-public") || strings.Contains(err.Error(), secret) {
			t.Errorf("want non-public refusal without query value, got %v", err)
		}
	}
	if got := accepted.Load(); got != 0 {
		t.Errorf("private target accepted %d connections, want 0", got)
	}
}

func TestMCPRejectsInternalNameBeforeDNS(t *testing.T) {
	original := mcpEndpoint
	t.Cleanup(func() { mcpEndpoint = original })
	mcpEndpoint.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("internal name reached the resolver")
		return nil, errors.New("unexpected lookup")
	}
	mcpEndpoint.open = func(context.Context, string, string) (net.Conn, error) {
		t.Error("internal name reached the dialer")
		return nil, errors.New("unexpected dial")
	}

	for _, host := range []string{"database", "panel.local.", "api.cluster.internal", "metadata.google.internal", "127.1", "0x7f000001"} {
		raw := "http://" + host + "/mcp"
		if _, err := New(t.Context(), noReservedServices, "blocked", raw, nil, false, 1); !errors.Is(err, errMCPNonPublic) {
			t.Errorf("%s: expected refusal, got %v", host, err)
		}
	}
}

func TestMCPRejectsUnresolvedDestination(t *testing.T) {
	original := mcpEndpoint
	t.Cleanup(func() { mcpEndpoint = original })
	mcpEndpoint.open = func(context.Context, string, string) (net.Conn, error) {
		t.Error("unresolved destination reached the dialer")
		return nil, errors.New("unexpected dial")
	}
	for name, lookupErr := range map[string]error{"empty answer": nil, "failed lookup": errors.New("internal-resolver-secret")} {
		t.Run(name, func(t *testing.T) {
			mcpEndpoint.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
				return nil, lookupErr
			}
			const raw = "http://remote.example.test/mcp?token=private-query-secret"
			_, err := New(t.Context(), noReservedServices, "remote", raw, nil, false, 1)
			if !errors.Is(err, errMCPUnknown) ||
				strings.Contains(err.Error(), "internal-resolver-secret") ||
				strings.Contains(err.Error(), "private-query-secret") {
				t.Fatalf("want safe unresolved-destination refusal, got %v", err)
			}
		})
	}
}

func TestMCPRejectsNewConnectionWhenDNSAnswerChanges(t *testing.T) {
	var hits atomic.Int32
	srv := newLocalMCPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":%q,"capabilities":{},"serverInfo":{"name":"test","version":"0"}}}`, req.ID, protocolVersion)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected request %q", req.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	var changed atomic.Bool
	var opens atomic.Int32
	open := mcpEndpoint.open
	mcpEndpoint.open = func(ctx context.Context, network, addr string) (net.Conn, error) {
		opens.Add(1)
		return open(ctx, network, addr)
	}
	mcpEndpoint.lookup = func(_ context.Context, family, host string) ([]netip.Addr, error) {
		if (family != "ip4" && family != "ip6") || host != "remote.example.test." {
			t.Errorf("lookup of %q (%s), want absolute name and both families", host, family)
		}
		if family == "ip6" {
			return nil, &net.DNSError{IsNotFound: true}
		}
		answers := []netip.Addr{netip.MustParseAddr("8.8.8.8")}
		if changed.Load() {
			answers = append(answers, netip.MustParseAddr("127.0.0.1"))
		}
		return answers, nil
	}

	const secret = "sensitive-query-value"
	raw := strings.Replace(srv.URL, "8.8.8.8", "remote.example.test", 1) + "/mcp?key=" + secret
	c, err := New(t.Context(), noReservedServices, "remote", raw, nil, false, 1)
	if err != nil {
		t.Fatalf("public control failed: %v", err)
	}
	defer c.Close()
	if got := hits.Load(); got != 2 {
		t.Fatalf("public control accepted %d requests, want initialize and notification", got)
	}
	before := opens.Load()
	changed.Store(true)
	c.http.CloseIdleConnections()
	_, err = c.Tools(t.Context())
	if !errors.Is(err, errMCPNonPublic) || strings.Contains(err.Error(), secret) {
		t.Fatalf("new connection with a mixed answer: %v", err)
	}
	if got := opens.Load(); got != before {
		t.Errorf("new connection reached dialer (%d opens, want unchanged %d)", got, before)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("new connection reached target (%d hits, want 2)", got)
	}
}

func TestMCPRejectsServiceDestinationsBeforeConnect(t *testing.T) {
	original := mcpEndpoint
	t.Cleanup(func() { mcpEndpoint = original })
	var opens, lookups atomic.Int32
	mcpEndpoint.open = func(context.Context, string, string) (net.Conn, error) {
		opens.Add(1)
		return nil, errors.New("unexpected dial")
	}
	answers := []netip.Addr{netip.MustParseAddr("93.184.216.5"), netip.MustParseAddr("93.184.216.25")}
	mcpEndpoint.lookup = func(_ context.Context, family, _ string) ([]netip.Addr, error) {
		lookups.Add(1)
		if family == "ip6" {
			return nil, &net.DNSError{IsNotFound: true}
		}
		return answers, nil
	}
	const raw = "https://remote.example.test/mcp?token=SECRET"
	var checks atomic.Int32
	deny := func(_ context.Context, address string, ips []netip.Addr) error {
		checks.Add(1)
		if address != "remote.example.test:443" || len(ips) != 2 || ips[1] != answers[1] {
			t.Errorf("incomplete destination: %q, %v", address, ips)
		}
		return errors.New("inventory SECRET")
	}
	outsideScope := func(context.Context, string, []netip.Addr) error { return ErrScopeDenied }
	for _, tt := range []struct {
		check ServiceCheck
		want  error
	}{{deny, errMCPService}, {nil, errMCPService}, {outsideScope, ErrScopeDenied}} {
		before := lookups.Load()
		_, httpErr := New(t.Context(), tt.check, "blocked", raw, nil, false, 1)
		_, sseErr := NewSSE(t.Context(), tt.check, "blocked", raw, nil, false)
		if tt.check == nil && lookups.Load() != before {
			t.Errorf("missing service check reached DNS %d times", lookups.Load()-before)
		}
		for _, err := range []error{httpErr, sseErr} {
			if !errors.Is(err, tt.want) || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("want redacted %v, got %v", tt.want, err)
			}
		}
	}
	if checks.Load() != 2 || opens.Load() != 0 {
		t.Errorf("service checks = %d, dial attempts = %d; want 2 and 0", checks.Load(), opens.Load())
	}
}

func TestMCPRejectsNewReservationAfterHandshake(t *testing.T) {
	var reserved atomic.Bool
	var hits, opens atomic.Int32
	session := &sessionServer{}
	srv := newLocalMCPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		session.ServeHTTP(w, r)
	}))
	open := mcpEndpoint.open
	mcpEndpoint.open = func(ctx context.Context, network, addr string) (net.Conn, error) {
		opens.Add(1)
		return open(ctx, network, addr)
	}
	check := func(context.Context, string, []netip.Addr) error {
		if reserved.Load() {
			return errors.New("inventory SECRET")
		}
		return nil
	}
	c, err := New(t.Context(), check, "remote", srv.URL, nil, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	before := opens.Load()
	reserved.Store(true)
	_, err = c.Tools(context.Background())
	if !errors.Is(err, errMCPService) || strings.Contains(err.Error(), "SECRET") || opens.Load() != before || hits.Load() != 2 {
		t.Fatalf("new reservation: err=%v, opens=%d (was %d), requests=%d; want refusal before dial or request", err, opens.Load(), before, hits.Load())
	}
}

func TestMCPRejectsNewReservationBeforeFallback(t *testing.T) {
	const secret = "sensitive-reservation-marker"
	const raw = "https://remote.example.test/mcp?token=" + secret
	answers := []netip.Addr{netip.MustParseAddr("93.184.216.5"), netip.MustParseAddr("93.184.216.25")}
	for _, transport := range []string{"http", "sse"} {
		t.Run(transport, func(t *testing.T) {
			original := mcpEndpoint
			t.Cleanup(func() { mcpEndpoint = original })
			mcpEndpoint.lookup = func(_ context.Context, family, _ string) ([]netip.Addr, error) {
				if family == "ip6" {
					return nil, &net.DNSError{IsNotFound: true}
				}
				return answers, nil
			}
			var opens atomic.Int32
			mcpEndpoint.open = func(_ context.Context, _ string, addr string) (net.Conn, error) {
				if attempt := opens.Add(1); attempt == 1 && addr != "93.184.216.5:443" {
					t.Errorf("first dial = %q; want first pinned address", addr)
				}
				return nil, errors.New("fixture connection failed")
			}
			check := func(_ context.Context, address string, ips []netip.Addr) error {
				if address != "remote.example.test:443" || !slices.Equal(ips, answers) {
					t.Errorf("service check must include the original authority and all pinned addresses; got %q %v", address, ips)
				}
				if opens.Load() > 0 {
					return errors.New("new service reservation: " + secret)
				}
				return nil
			}
			var err error
			if transport == "http" {
				_, err = New(t.Context(), check, "remote", raw, nil, false, 1)
			} else {
				_, err = NewSSE(t.Context(), check, "remote", raw, nil, false)
			}
			if !errors.Is(err, errMCPService) || strings.Contains(err.Error(), secret) || opens.Load() != 1 {
				t.Fatalf("new reservation: err=%v, dial attempts=%d; want redacted refusal after only the first dial", err, opens.Load())
			}
		})
	}
}

func TestMCPRejectsPartialDNSBeforeConnect(t *testing.T) {
	original := mcpEndpoint
	t.Cleanup(func() { mcpEndpoint = original })
	var opens atomic.Int32
	mcpEndpoint.open = func(context.Context, string, string) (net.Conn, error) {
		opens.Add(1)
		return nil, errors.New("unexpected dial")
	}
	mcpEndpoint.lookup = func(_ context.Context, family, _ string) ([]netip.Addr, error) {
		if family == "ip6" {
			return nil, errors.New("failed family SECRET")
		}
		// A combined lookup can mask the failed family.
		return []netip.Addr{netip.MustParseAddr("93.184.216.5")}, nil
	}
	_, err := New(t.Context(), noReservedServices, "remote", "https://remote.example.test/mcp", nil, false, 1)
	if !errors.Is(err, errMCPUnknown) || strings.Contains(err.Error(), "SECRET") || opens.Load() != 0 {
		t.Fatalf("partial DNS: err=%v, dial attempts=%d; want refusal and zero dials", err, opens.Load())
	}
}

func TestMCPRejectsAddressThatBecomesLocalDuringServiceCheck(t *testing.T) {
	original := mcpEndpoint
	t.Cleanup(func() { mcpEndpoint = original })
	var local atomic.Bool
	var opens atomic.Int32
	mcpEndpoint.nonPublic = func(netip.Addr) bool { return local.Load() }
	mcpEndpoint.open = func(context.Context, string, string) (net.Conn, error) {
		opens.Add(1)
		return nil, errors.New("unexpected dial")
	}
	check := func(context.Context, string, []netip.Addr) error {
		local.Store(true)
		return nil
	}
	_, err := New(t.Context(), check, "remote", "https://93.184.216.5/mcp", nil, false, 1)
	if !errors.Is(err, errMCPNonPublic) || opens.Load() != 0 {
		t.Fatalf("changed local interfaces: err=%v, dial attempts=%d; want refusal and zero dials", err, opens.Load())
	}
}

func TestMCPRejectsEntireAnswerWhenAnotherAddressBecomesLocal(t *testing.T) {
	original := mcpEndpoint
	t.Cleanup(func() { mcpEndpoint = original })
	first := netip.MustParseAddr("93.184.216.5")
	second := netip.MustParseAddr("93.184.216.25")
	var local atomic.Bool
	var opens atomic.Int32
	mcpEndpoint.nonPublic = func(ip netip.Addr) bool { return ip == second && local.Load() }
	mcpEndpoint.lookup = func(_ context.Context, family, _ string) ([]netip.Addr, error) {
		if family == "ip6" {
			return nil, &net.DNSError{IsNotFound: true}
		}
		return []netip.Addr{first, second}, nil
	}
	mcpEndpoint.open = func(context.Context, string, string) (net.Conn, error) {
		opens.Add(1)
		return nil, errors.New("unexpected dial")
	}
	check := func(context.Context, string, []netip.Addr) error {
		local.Store(true)
		return nil
	}
	_, err := New(t.Context(), check, "remote", "https://remote.example.test/mcp", nil, false, 1)
	if !errors.Is(err, errMCPNonPublic) || opens.Load() != 0 {
		t.Fatalf("changed local interfaces: err=%v, dial attempts=%d; want refusal before any socket opens", err, opens.Load())
	}
}

func TestMCPRevocationBeforeDNS(t *testing.T) {
	original := mcpEndpoint
	t.Cleanup(func() { mcpEndpoint = original })
	var lookups atomic.Int32
	mcpEndpoint.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		lookups.Add(1)
		return nil, errors.New("unexpected lookup")
	}
	ctx := intercept.WithTargetScope(t.Context(), intercept.TargetScope{
		PolicyCheck: func(context.Context) error { return errors.New("revoked") },
	})
	const endpoint = "https://queue.example.test/mcp"
	_, httpErr := New(ctx, noReservedServices, "fixture", endpoint, nil, false, 1)
	_, sseErr := NewSSE(ctx, noReservedServices, "fixture", endpoint, nil, false)
	if !errors.Is(httpErr, ErrScopeDenied) || !errors.Is(sseErr, ErrScopeDenied) || lookups.Load() != 0 {
		t.Fatalf("lookups=%d HTTP=%v SSE=%v", lookups.Load(), httpErr, sseErr)
	}
}

func TestMCPScopedClientRequiresTargetApproval(t *testing.T) {
	original := mcpEndpoint
	t.Cleanup(func() { mcpEndpoint = original })
	var lookups, opens atomic.Int32
	mcpEndpoint.lookup = func(_ context.Context, family, _ string) ([]netip.Addr, error) {
		lookups.Add(1)
		if family == "ip6" {
			return nil, &net.DNSError{IsNotFound: true}
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.5")}, nil
	}
	mcpEndpoint.open = func(context.Context, string, string) (net.Conn, error) {
		opens.Add(1)
		return nil, errors.New("unexpected dial")
	}
	gate := intercept.New(nil)
	gate.SetDerivedExemptions(func() []string { return nil })

	for _, interactive := range []bool{false, true} {
		ctx := intercept.WithTargetScope(t.Context(), intercept.TargetScope{
			TaskID: "7", Interceptor: gate, Enabled: func() bool { return interactive },
		})
		for _, endpoint := range []string{
			"https://unapproved.example.test/mcp?token=fixture-secret",
			"https://93.184.216.5/mcp?token=fixture-secret",
		} {
			_, httpErr := New(ctx, noReservedServices, "fixture", endpoint, nil, false, 1)
			_, sseErr := NewSSE(ctx, noReservedServices, "fixture", endpoint, nil, false)
			for _, err := range []error{httpErr, sseErr} {
				if !errors.Is(err, ErrScopeDenied) || !strings.Contains(err.Error(), "Target Gate decision unavailable") || strings.Contains(err.Error(), "fixture-secret") {
					t.Errorf("interactive=%t: want a redacted missing-gate denial, got %v", interactive, err)
				}
			}
		}
	}
	if lookups.Load() != 0 || opens.Load() != 0 {
		t.Errorf("unapproved destinations reached DNS %d times and dialer %d times", lookups.Load(), opens.Load())
	}
}

func TestMCPScopedApprovedTargetUsesCurrentGate(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("ARTEX_PG_DSN required for scoped MCP integration")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Close() })
	task, err := pg.CreateTaskWithOptions("MCP egress fixture", "test current authorization", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.DeleteTask(task.ID) })
	const host = "approved.example.test"
	if _, err := pg.Assets().AddOperatorScope(task.ID, "subdomain", host, "local test"); err != nil {
		t.Fatal(err)
	}
	grants, err := pg.Assets().ListTaskScope(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || grants[0].Domain != host || !grants[0].ApprovedByOperator {
		t.Fatalf("want exactly one approved scope row for %s, got %+v", host, grants)
	}
	var hits, lookups atomic.Int32
	session := &sessionServer{}
	srv := newLocalMCPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		session.ServeHTTP(w, r)
	}))
	mcpEndpoint.lookup = func(_ context.Context, family, name string) ([]netip.Addr, error) {
		lookups.Add(1)
		if name != host+"." {
			t.Errorf("unexpected lookup of %q", name)
		}
		if family == "ip6" {
			return nil, &net.DNSError{IsNotFound: true}
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	gate := intercept.New(pg)
	gate.SetDerivedExemptions(func() []string { return nil })
	taskID := fmt.Sprint(task.ID)
	ctx := intercept.WithTargetScope(t.Context(), intercept.TargetScope{
		TaskID: taskID, Interceptor: gate, PolicyCheck: gate.TaskPolicyCheck(taskID),
	})
	raw := strings.Replace(srv.URL, "8.8.8.8", host, 1)
	c, err := New(ctx, nil, "fixture", raw, nil, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if hits.Load() != 2 || lookups.Load() != 4 {
		t.Fatalf("approved handshake: requests=%d lookups=%d, want 2 requests with A+AAAA per connection", hits.Load(), lookups.Load())
	}

	gate.SetDerivedExemptions(func() []string { return []string{srv.URL} })
	_, err = c.Tools(t.Context())
	if !errors.Is(err, errMCPService) || hits.Load() != 2 || lookups.Load() != 6 {
		t.Fatalf("reserved answer: error=%v requests=%d lookups=%d, want refusal after DNS but before traffic", err, hits.Load(), lookups.Load())
	}
	gate.SetDerivedExemptions(func() []string { return nil })

	if ok, err := pg.Assets().DeleteTaskScope(task.ID, grants[0].ID); err != nil || !ok {
		t.Fatalf("revoke grant: %t, %v", ok, err)
	}
	_, err = c.Tools(t.Context()) // Transport must retain the construction scope.
	if !errors.Is(err, ErrScopeDenied) || hits.Load() != 2 || lookups.Load() != 6 {
		t.Fatalf("revoked grant: error=%v requests=%d lookups=%d, want denial before DNS or traffic", err, hits.Load(), lookups.Load())
	}
}
