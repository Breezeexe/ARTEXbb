package intercept

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// A connection the pinned dialer opens is its own: no proxy chooses its
// address. A pin approved while a proxy carried the call's traffic, a proxy
// set now for other traffic, or both, never make that dial name-only: a name
// that answers an address outside the pin is not dialled, by name or by
// address, and a private answer opens no approval request.
func TestPinnedDialNeverNameOnly(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		proxyAtApproval, proxyNow bool
		toolProxyNow              bool
	}{
		{"approved behind a proxy, proxy still on", true, true, false},
		{"approved behind a proxy, proxy now off", true, false, false},
		{"approved direct, proxy now on", false, true, false},
		{"tool proxy now", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := targetTestDB(t)
			ic, res, rec := pgDialGate(t, d)
			srv, hits, port := pinnedServer(t, "victim")
			// The base dialer would reach the victim by name, as a system
			// dialer that resolves the rebound name again would.
			rec.route("app.example.com:"+port, srv.Listener.Addr().String())
			rec.route("10.0.0.5:"+port, srv.Listener.Addr().String())
			var proxied, toolProxied atomic.Bool
			ic.SetUpstreamProxyCheck(proxied.Load)
			ic.SetToolProxyCheck(func(string) bool { return toolProxied.Load() })
			scope := taskScope(t, d, ic, time.Minute)
			ctx := WithTargetScope(context.Background(), scope)
			res.set("app.example.com", "93.184.216.7")

			// The approval, through the hook check of a WebFetch call.
			proxied.Store(tc.proxyAtApproval)
			input := fetchInput("http://app.example.com:" + port + "/")
			reqs, out := ic.CheckTargets(ctx, scope, "WebFetch", input)
			if out.Code != "" || len(reqs) != 1 || reqs[0].NameOnly != tc.proxyAtApproval {
				t.Fatalf("check: %+v %+v", reqs, out)
			}
			call := request(ctx, ic, scope, nil, reqs...)
			id := oneOpenRow(t, d, scope)
			if err := ic.Decide(id, true, "ARTEX", "93.184.214.1"); err != nil {
				t.Fatal(err)
			}
			if r := result(t, call); r.Code != "" {
				t.Fatalf("approved call: %+v", r)
			}
			if p := pins(t, d, scope); len(p) != 1 || p[0].NameOnlyEffective != tc.proxyAtApproval {
				t.Fatalf("pins = %+v", p)
			}

			// The name rebinds to a private address.
			proxied.Store(tc.proxyNow)
			toolProxied.Store(tc.toolProxyNow)
			res.set("app.example.com", "10.0.0.5")
			_, err := PinnedDialer("WebFetch", true)(ctx, "tcp", "app.example.com:"+port)
			if code, ok := IsTargetBlocked(err); !ok || code != TargetNonPublic {
				t.Fatalf("rebound dial: %v, want %s", err, TargetNonPublic)
			}
			if got := rec.calls(); len(got) != 0 || hits.Load() != 0 || len(openRows(t, d, scope)) != 0 {
				t.Fatalf("unexpected dial or approval: %v, %d hits", got, hits.Load())
			}

			// Back on the pinned address, the dial goes to that address only.
			res.set("app.example.com", "93.184.216.7")
			rec.route("93.184.216.7:"+port, srv.Listener.Addr().String())
			conn, err := PinnedDialer("WebFetch", true)(ctx, "tcp", "app.example.com:"+port)
			if err != nil {
				t.Fatalf("pinned dial: %v", err)
			}
			conn.Close()
			if got := rec.calls(); !slices.Equal(got, []string{"93.184.216.7:" + port}) {
				t.Fatalf("dialled %v, want the pinned address", got)
			}
		})
	}
}
