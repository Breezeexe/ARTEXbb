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
	"strings"
	"sync/atomic"
	"testing"
)

func TestLocalMCPTargetBlockedByDefault(t *testing.T) {
	t.Setenv("ARTEX_MCP_ALLOW_LOCAL", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the MCP endpoint was dialled despite the guard")
	}))
	defer srv.Close()

	ctx := context.Background()
	_, err := New(ctx, "blocked", srv.URL, nil, false, 1)
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("streamable HTTP: want dial refusal, got %v", err)
	}
	_, err = NewSSE(ctx, "blocked", srv.URL+"/sse", nil, false)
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
	_, streamErr := New(ctx, "blocked", raw, nil, false, 1)
	_, sseErr := NewSSE(ctx, "blocked", raw, nil, false)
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
		if _, err := New(t.Context(), "blocked", raw, nil, false, 1); !errors.Is(err, errMCPNonPublic) {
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
			_, err := New(t.Context(), "remote", raw, nil, false, 1)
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
		if family != "ip" || host != "remote.example.test." {
			t.Errorf("lookup of %q (%s), want absolute name and both families", host, family)
		}
		answers := []netip.Addr{netip.MustParseAddr("8.8.8.8")}
		if changed.Load() {
			answers = append(answers, netip.MustParseAddr("127.0.0.1"))
		}
		return answers, nil
	}

	const secret = "sensitive-query-value"
	raw := strings.Replace(srv.URL, "8.8.8.8", "remote.example.test", 1) + "/mcp?key=" + secret
	c, err := New(t.Context(), "remote", raw, nil, false, 1)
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
