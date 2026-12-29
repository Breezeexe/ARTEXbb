package intercept_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Autumn-27/artex/enrich"
	"github.com/Autumn-27/artex/intercept"
)

// F13: the HTTP probe of the enrich engine connects through the pinned dialer.
// A probe without a target scope is refused and dials nothing; a probe under a
// gated scope dials the address the pin holds, never the name, and not the
// recording proxy. A configured proxy URL is covered synchronously by
// enrich.TestUnverifiedProxyCannotChooseDestination. Without a database: no
// address reached here is served, so no probe writes to the asset store.
func TestEnrichProbeDialsThroughPinnedDialer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proxy func() string
	}{
		{"direct", nil},
		{"recording proxy disabled", func() string { return "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := intercept.NewDialGate(t)
			g.Resolve("app.example.com", "93.184.216.7")
			g.Pin("app.example.com", 8080, "93.184.216.7")
			e := enrich.New(nil, tc.proxy, 1)
			t.Cleanup(e.Close)

			// One worker: the probe without a scope runs to its end first.
			e.ProbeSite(context.Background(), 1, "http://app.example.com:8080/")
			e.ProbeSite(g.Ctx(), 2, "http://app.example.com:8080/")

			deadline := time.Now().Add(5 * time.Second)
			for len(g.Calls()) == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			time.Sleep(100 * time.Millisecond)
			if got := g.Calls(); !slices.Equal(got, []string{"93.184.216.7:8080"}) {
				t.Fatalf("dialled %v, want the pinned address only, through the pinned dialer", got)
			}
		})
	}
}

// insert_assets queues the probe under the worker run's context, and the
// engine runs it later. The run's context is cancelled as soon as the run
// ends (AbortWorkFinished), often before a queued probe starts: the probe must
// still run, under the scope that context carries.
func TestEnrichProbeRunsAfterQueuingCallEnds(t *testing.T) {
	g := intercept.NewDialGate(t)
	g.Resolve("app.example.com", "93.184.216.7")
	g.Pin("app.example.com", 8080, "93.184.216.7")
	e := enrich.New(nil, nil, 1)
	t.Cleanup(e.Close)

	ctx, cancel := context.WithCancel(g.Ctx())
	e.ProbeSite(ctx, 1, "http://app.example.com:8080/")
	cancel() // the worker run finished before the queued probe started

	deadline := time.Now().Add(5 * time.Second)
	for len(g.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := g.Calls(); !slices.Equal(got, []string{"93.184.216.7:8080"}) {
		t.Fatalf("dialled %v, want the pinned address: the probe was dropped when the queuing run ended", got)
	}
}
