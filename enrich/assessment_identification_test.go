package enrich

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/egress"
	"github.com/Autumn-27/artex/intercept"
)

func TestAssessmentEnrichmentUserAgent(t *testing.T) {
	const taggedUA = "ARTEX-Assessment/1.0 (engagement=FS-17)"
	const legacyUA = "LegacyFixture/1.2"
	prev := egress.CurrentProfile()
	t.Cleanup(func() { egress.SetProfile(prev) })
	t.Setenv("ARTEX_TARGET_USER_AGENT", legacyUA)
	legacy, ok := egress.ProfileByName("balanced")
	if !ok {
		t.Fatal("balanced noise profile unavailable")
	}

	type observation struct{ path, ua string }
	received := make(chan observation, 16)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- observation{r.URL.Path, r.UserAgent()}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/follow", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	outside := httptest.NewServer(handler)
	t.Cleanup(outside.Close)
	origin, originEndpoint := probeFixture(srv)
	other, otherEndpoint := probeFixture(outside)
	scope := probeFixtureScope(t, map[string]string{
		originEndpoint.address(): srv.Listener.Addr().String(),
		otherEndpoint.address():  outside.Listener.Addr().String(),
	}, originEndpoint, otherEndpoint)
	// Target Gate uses persisted fixture approvals; probe results need not be saved.
	e := &Engine{as: deadAssetStore(t), client: buildClient(nil)}
	identity := func(reference string) config.AssessmentIdentity {
		var value config.AssessmentIdentity
		raw := fmt.Sprintf(`{"reference":%q,"origins":[%q]}`, reference, origin)
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	tagged, base := identity("FS-17"), identity("")

	for _, tc := range []struct {
		path     string
		identity config.AssessmentIdentity
		want     string
		legacy   bool
		outside  bool
	}{
		{path: "/tagged", identity: tagged, want: taggedUA},
		{path: "/untagged", want: "Go-http-client/1.1"},
		{path: "/base", identity: base, want: "ARTEX-Assessment/1.0"},
		{path: "/tagged-with-legacy", identity: tagged, legacy: true, want: taggedUA},
		{path: "/untagged-with-legacy", legacy: true, want: legacyUA},
		{path: "/redirect", identity: tagged, want: taggedUA},
		{path: "/outside", identity: tagged, outside: true, want: "Go-http-client/1.1"},
	} {
		t.Run(tc.path[1:], func(t *testing.T) {
			profile := egress.Profile{Name: "off"}
			if tc.legacy {
				profile = legacy
			}
			egress.SetProfile(profile)
			target := origin
			if tc.outside {
				target = other
			}
			requestScope := scope
			requestScope.AssessmentIdentity = tc.identity
			ctx := intercept.WithTargetScope(t.Context(), requestScope)
			e.doHTTP(ctx, target+tc.path)
			select {
			case got := <-received:
				if want := (observation{tc.path, tc.want}); got != want {
					t.Errorf("observed %v, want %v", got, want)
				}
			default:
				t.Fatal("local server received no request")
			}
			if len(received) != 0 {
				t.Fatalf("unexpected additional requests: %d", len(received))
			}
		})
	}
}
