package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

// offlineResolver answers sandbox policy lookups from answers, without the
// network; any other name fails to resolve.
func offlineResolver(answers map[string]string) func(context.Context, string) ([]netip.Addr, error) {
	return func(_ context.Context, host string) ([]netip.Addr, error) {
		if ip, ok := answers[strings.ToLower(strings.TrimSuffix(host, "."))]; ok {
			return []netip.Addr{netip.MustParseAddr(ip)}, nil
		}
		return nil, fmt.Errorf("offline resolver: no answer for %q", host)
	}
}

// redirectProxy is a plain-HTTP forward proxy that records the absolute URL of
// every request it receives. It answers first with a 302 to location and any
// other URL with 200 and PROXIED_BODY; it never connects anywhere itself.
func redirectProxy(t *testing.T, first, location string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String())
		mu.Unlock()
		if r.URL.String() == first {
			http.Redirect(w, r, location, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("PROXIED_BODY"))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

// sandboxRedirectCtx is the context of a run in scope allowed.example.
// Only the registered recording proxy is an approved proxy hop.
func sandboxRedirectCtx() context.Context {
	return scopedRecordingProxyCtx("wf-redirect")
}

func scopedRecordingProxyCtx(taskID string) context.Context {
	answers := map[string]string{
		"allowed.example":     webFetchPublicIP,
		"www.allowed.example": webFetchAlternateIP,
		"evil.example":        "8.8.4.4",
		"rebind.example":      "127.0.0.1",
	}
	ctx := WithSandboxRunInfo(context.Background(), SandboxRunInfo{
		TaskID:       taskID,
		ScopeDomains: []string{"allowed.example"},
	})
	return sandbox.WithResolver(ctx, offlineResolver(answers))
}

func approvedRecordingProxyCtx(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	ctx = approvedFixtureScope(t, ctx, newTestDialer(), "allowed.example", "www.allowed.example")
	scope, _ := intercept.TargetScopeFromContext(ctx)
	resolver := newTableResolver()
	resolver.set("allowed.example", webFetchPublicIP)
	resolver.set("www.allowed.example", webFetchAlternateIP)
	scope.Interceptor.SetResolver(resolver)
	return ctx
}

// In ARTEX_SANDBOX=required mode, WebFetch through a proxy checks every
// redirect hop against the task's egress policy: the sandbox dialer only sees
// the proxy, so a hop to IMDS, a private address or an out-of-scope domain
// must be refused before the proxy is asked for it.
func TestSandboxWebFetchProxyRedirectChecksEgressPolicy(t *testing.T) {
	pinNoiseOff(t)
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(nil) })

	const first = "http://allowed.example/start"
	for name, location := range map[string]string{
		"imds":             "http://169.254.169.254/latest/meta-data/iam/security-credentials/",
		"out-of-scope":     "http://evil.example/collect",
		"private-address":  "http://10.1.2.3/admin",
		"loopback-address": "http://127.0.0.2:8080/",
	} {
		t.Run(name, func(t *testing.T) {
			proxy, seen := redirectProxy(t, first, location)
			registerRecordingProxy(t, proxy.URL)
			text, isErr := callWebFetch(t, sandboxRedirectCtx(), proxy.URL, first)
			got := seen()
			for _, u := range got {
				if u == location {
					t.Fatalf("the proxy was asked for the denied redirect target %s (proxy log %q)", location, got)
				}
			}
			if len(got) != 1 || got[0] != first {
				t.Fatalf("proxy log = %q, want only %s", got, first)
			}
			if !isErr || !strings.Contains(text, "sandbox WebFetch blocked redirect") {
				t.Fatalf("want a sandbox redirect refusal, got isError=%v text=%q", isErr, text)
			}
		})
	}

	t.Run("in-scope hop is followed", func(t *testing.T) {
		const location = "http://www.allowed.example/next"
		proxy, seen := redirectProxy(t, first, location)
		registerRecordingProxy(t, proxy.URL)
		text, isErr := callWebFetch(t, approvedRecordingProxyCtx(t, sandboxRedirectCtx()), proxy.URL, first)
		if got := seen(); len(got) != 2 || got[0] != first || got[1] != location {
			t.Fatalf("proxy log = %q, want %s then %s", got, first, location)
		}
		if isErr || !strings.Contains(text, "PROXIED_BODY") {
			t.Fatalf("want the in-scope hop fetched, got isError=%v text=%q", isErr, text)
		}
	})
}

// The recorder is a service hop outside mandatory sandbox mode too, but its
// redirect destinations are independently checked as user operations.
func TestWebFetchRecordingProxyDeniesInternalRedirectWithSandboxOff(t *testing.T) {
	pinNoiseOff(t)
	SetSandboxExecutor(nil)

	const first = "http://" + webFetchPublicIP + "/start"
	const location = "http://169.254.169.254/latest/meta-data/"
	proxy, seen := redirectProxy(t, first, location)
	pins := registerRecordingProxy(t, proxy.URL)
	ctx := approvedFixtureScope(t, t.Context(), newTestDialer(), webFetchPublicIP)
	text, isErr := callWebFetch(t, ctx, proxy.URL, first)
	if got := seen(); len(got) != 1 || got[0] != first || pins() == 0 {
		t.Fatalf("proxy log=%q pins=%d, want only %s through recorder", got, pins(), first)
	}
	if !isErr || !strings.Contains(text, intercept.TargetNonPublic) {
		t.Fatalf("want the internal hop refused, got isError=%v text=%q", isErr, text)
	}
}
