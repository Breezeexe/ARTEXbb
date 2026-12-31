package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

// net/http caches environment proxy settings once per process.
func TestWebSearchProbeEnvironment(t *testing.T) {
	const child = "ARTEX_SEARCH_ENV_CHILD"
	if os.Getenv(child) == "1" {
		for _, backend := range []string{"ddgs", "brave-free", "tavily", "keenable"} {
			s := &Server{m: &Manager{webSearchBackend: backend, braveKey: "fixture", tavilyKey: "fixture", keenableKey: "fixture"}}
			resp := postJSON(t, s.testWebSearch, "/api/settings/web-search/test", map[string]any{"web_search_proxy": ""})
			msg, _ := resp["error"].(string)
			if resp["ok"] != false || !strings.Contains(msg, "environment proxy") {
				t.Errorf("%s: expected implicit proxy refusal, got %v", backend, resp)
			}
		}
		return
	}
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWebSearchProbeEnvironment$")
	// The child must not wait on the parent suite's database advisory lock.
	cmd.Env = append(os.Environ(), child+"=1", "HTTPS_PROXY="+proxy.URL, "https_proxy="+proxy.URL, "NO_PROXY=", "no_proxy=",
		"ARTEX_PG_DSN=postgres://artex@127.0.0.1:1/none?sslmode=disable&connect_timeout=2")
	if out, err := cmd.CombinedOutput(); err != nil || hits.Load() != 0 {
		t.Fatalf("environment proxy hits %d, child error %v: %s", hits.Load(), err, out)
	}
}

func TestWebSearchProbeRoutes(t *testing.T) {
	t.Setenv(LLMPrivateEndpointsEnv, "")
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("HTTP/1.1 403 fixture-detail\r\nContent-Length: 0\r\n\r\n"))
	}))
	defer proxy.Close()
	for _, tc := range []struct {
		name, backend, storedProxy, formProxy, key string
		allowLocal                                 bool
		wantHits                                   int32
	}{
		{"private proxy", "ddgs", "", proxy.URL, "", false, 0},
		{"private saved proxy", "ddgs", proxy.URL, "__masked__", "", false, 0},
		{"saved Brave key", "brave-free", "", proxy.URL, "", true, 0},
		{"saved Tavily key", "tavily", "", proxy.URL, "", true, 0},
		{"saved optional key", "keenable", "", proxy.URL, "", true, 0},
		{"same masked route", "brave-free", proxy.URL, "__masked__", "", true, 1},
		{"explicit key", "brave-free", "", proxy.URL, "new-fixture", true, 1},
		{"keyless backend", "ddgs", "", proxy.URL, "", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hits.Store(0)
			s := &Server{m: &Manager{webSearchBackend: tc.backend, webSearchProxy: tc.storedProxy, braveKey: "fixture", tavilyKey: "fixture", keenableKey: "fixture"}, allowLoopbackModels: tc.allowLocal}
			resp := postJSON(t, s.testWebSearch, "/api/settings/web-search/test", map[string]any{"web_search_backend": tc.backend, "web_search_proxy": tc.formProxy, "brave_search_api_key": tc.key})
			msg, _ := resp["error"].(string)
			if resp["ok"] != false || msg == "" || strings.Contains(msg, "fixture") || strings.Contains(msg, "127.0.0.1") || hits.Load() != tc.wantHits {
				t.Fatalf("unexpected probe result %v, proxy hits %d, want %d", resp, hits.Load(), tc.wantHits)
			}
		})
	}
}
