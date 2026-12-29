package agent

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/sandbox"
)

// Through the recording proxy the sandbox dialer only opens the proxy, and
// the proxy used to resolve and dial the target itself, with the panel's
// resolver and no destination check: the name the task policy approved and
// the address the panel reached were resolved apart. The task egress policy
// must open that connection too.
//
// A test-only upstream opener maps the public identity to a local listener.
// The service canary stays on loopback and must not accept a connection.
func TestSandboxRecordingProxyUpstreamDialObeysThePolicy(t *testing.T) {
	var hits atomic.Int32
	canary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, "LOOPBACK_SECRET")
	}))
	defer canary.Close()
	_, port, _ := net.SplitHostPort(canary.Listener.Addr().String())

	approved, _, _ := listener(t, "approved address")
	sockets := newTestDialer()
	sockets.route(webFetchPublicIP+":"+port, approved)
	sockets.route(canary.Listener.Addr().String(), canary.Listener.Addr().String())
	tr := registerRecordingProxyWithOpen(t, sockets.dial)
	hop := SandboxProxyHop(tr.ProxyAddr())
	if hop == "" {
		t.Fatalf("no hop for the registered recording proxy %s", tr.ProxyAddr())
	}
	pu, _ := url.Parse(tr.ProxyAddr())
	// fetch sends one request for http://rebind.test:<canary port>/secret through
	// the recording proxy, as WebFetch does for a task whose policy is pol.
	fetch := func(pol *sandbox.EgressPolicy) (int, string) {
		client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
			Proxy:             http.ProxyURL(pu),
			DisableKeepAlives: true,
			DialContext:       sandboxScopeDialContextDynamic("WebFetch", func(context.Context) *sandbox.EgressPolicy { return pol }, hop, nil),
		}}
		ctx := approvedFixtureScope(t, t.Context(), sockets, "rebind.test")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://rebind.test:"+port+"/secret", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// The name is supplied only by the policy resolver. The recorder opens
	// the public address that policy accepted, never the request hostname.
	t.Run("the policy's resolution is the one dialled", func(t *testing.T) {
		pol, err := sandbox.NewEgressPolicy("recording-pin", []string{"rebind.test"}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		pol.Resolver = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(webFetchPublicIP)}, nil
		}
		hits.Store(0)
		status, body := fetch(pol)
		if n := hits.Load(); n != 0 || strings.Contains(body, "LOOPBACK_SECRET") {
			t.Fatalf("the recording proxy resolved the name itself and reached the canary %d time(s): status %d, body %q", n, status, body)
		}
		if status != http.StatusOK || body != "approved address" || !slices.Equal(sockets.calls(), []string{webFetchPublicIP + ":" + port}) {
			t.Fatalf("status %d, body %q, want the answer of the address the policy resolved", status, body)
		}
	})

	// Later calls of a run reuse the pinned proxy connection: each upstream
	// connection is checked by the policy of that moment, not by the one that
	// opened the proxy connection.
	t.Run("a reused proxy connection follows the current policy", func(t *testing.T) {
		policyFor := func(domains ...string) *sandbox.EgressPolicy {
			pol, err := sandbox.NewEgressPolicy("recording-pin", domains, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			pol.Resolver = func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr(webFetchPublicIP)}, nil
			}
			return pol
		}
		var current atomic.Pointer[sandbox.EgressPolicy]
		current.Store(policyFor("first.test", "second.test"))
		client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
			Proxy:       http.ProxyURL(pu),
			DialContext: sandboxScopeDialContextDynamic("WebFetch", func(context.Context) *sandbox.EgressPolicy { return current.Load() }, hop, nil),
		}}
		defer client.CloseIdleConnections()
		ctx := approvedFixtureScope(t, t.Context(), sockets, "first.test", "second.test")
		get := func(host string) (status int, body string, reused bool) {
			t.Helper()
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused }}
			req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, "http://"+host+":"+port+"/", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s: %v", host, err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(raw), reused
		}
		if status, body, _ := get("first.test"); status != http.StatusOK || body != "approved address" {
			t.Fatalf("first.test: status %d, body %q", status, body)
		}
		// The operator narrows the scope while the run goes on.
		current.Store(policyFor("first.test"))
		status, body, reused := get("second.test")
		if !reused {
			t.Fatal("the second request opened a new proxy connection: nothing was checked on the pinned one")
		}
		if status == http.StatusOK {
			t.Fatalf("a host the current policy refuses was served over the pinned connection: %q", body)
		}
	})

	// The policy resolves the name to an address it refuses (loopback, as
	// after a rebinding): nothing is dialled.
	t.Run("an address the policy refuses is not dialled", func(t *testing.T) {
		pol, err := sandbox.NewEgressPolicy("recording-pin", []string{"rebind.test"}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		var resolved atomic.Int32
		pol.Resolver = func(context.Context, string) ([]netip.Addr, error) {
			resolved.Add(1)
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		hits.Store(0)
		before := len(sockets.calls())
		status, body := fetch(pol)
		if n := hits.Load(); n != 0 || len(sockets.calls()) != before || strings.Contains(body, "LOOPBACK_SECRET") {
			t.Fatalf("the recording proxy reached loopback %d time(s) for a sandbox tool: status %d, body %q", n, status, body)
		}
		if status == http.StatusOK {
			t.Fatalf("the request was served: status %d, body %q", status, body)
		}
		if resolved.Load() == 0 {
			t.Fatal("the task egress policy was not asked for the recording proxy's upstream connection")
		}
	})
}

func TestWebFetchRecordingProxyAttributesTaskID(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello "+r.URL.Path)
	}))
	defer target.Close()

	sockets := newTestDialer()
	publicURL := routedHTTPURL(t, target, webFetchPublicIP, sockets)
	tr := registerRecordingProxyWithOpen(t, sockets.dial)
	waitExchange := func(t *testing.T, wantURL, wantTask string) string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var id, gotTask string
			if err := tr.DB().QueryRow(`SELECT id, task_id FROM exchanges WHERE url=?`, wantURL).Scan(&id, &gotTask); err == nil {
				if gotTask != wantTask {
					t.Fatalf("exchange %s for %s has task_id=%q, want %q", id, wantURL, gotTask, wantTask)
				}
				return id
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for exchange %s", wantURL)
		return ""
	}

	t.Run("sandbox_required_pin_upstream", func(t *testing.T) {
		SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
		t.Cleanup(func() { SetSandboxExecutor(nil) })

		ctx := approvedFixtureScope(t, t.Context(), sockets, webFetchPublicIP)
		ctx = WithRunInfo(ctx, RunInfo{TaskID: 42})
		ctx = WithSandboxRunInfo(ctx, SandboxRunInfo{
			TaskID:     "42",
			ScopeCIDRs: []string{webFetchPublicIP + "/32"},
		})
		wf := NewWebFetchTool(ctx, tr.ProxyAddr(), tr.CACertPath())
		urlStr := publicURL + "/sandbox-wf"
		res, err := wf.Call(ctx, []byte(`{"url":"`+urlStr+`"}`), nil)
		if err != nil || res.IsError {
			t.Fatalf("WebFetch sandbox call failed: err=%v isErr=%v out=%q", err, res.IsError, res.Flatten())
		}
		id := waitExchange(t, urlStr, "42")
		if ok, err := tr.ExchangeExistsForTask(context.Background(), 42, id); err != nil || !ok {
			t.Fatalf("ExchangeExistsForTask(42, %s) = (%v, %v), want true", id, ok, err)
		}
		if ok, err := tr.ExchangeExistsForTask(context.Background(), 99, id); err != nil || ok {
			t.Fatalf("ExchangeExistsForTask(99, %s) = (%v, %v), want false", id, ok, err)
		}
	})

	t.Run("local_nonsandbox_task_proxy_url", func(t *testing.T) {
		SetSandboxExecutor(nil)
		ctx := approvedFixtureScope(t, t.Context(), sockets, webFetchPublicIP)
		ctx = WithRunInfo(ctx, RunInfo{TaskID: 55})
		wf := NewWebFetchTool(ctx, tr.ProxyAddr(), tr.CACertPath())
		urlStr := publicURL + "/local-wf"
		res, err := wf.Call(ctx, []byte(`{"url":"`+urlStr+`"}`), nil)
		if err != nil || res.IsError {
			t.Fatalf("WebFetch local call failed: err=%v isErr=%v out=%q", err, res.IsError, res.Flatten())
		}
		id := waitExchange(t, urlStr, "55")
		if ok, err := tr.ExchangeExistsForTask(context.Background(), 55, id); err != nil || !ok {
			t.Fatalf("ExchangeExistsForTask(55, %s) = (%v, %v), want true", id, ok, err)
		}
		if ok, err := tr.ExchangeExistsForTask(context.Background(), 99, id); err != nil || ok {
			t.Fatalf("ExchangeExistsForTask(99, %s) = (%v, %v), want false", id, ok, err)
		}
	})
}
