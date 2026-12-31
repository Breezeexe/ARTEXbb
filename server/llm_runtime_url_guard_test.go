package server

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

// fakeModelServer answers every request with one non-streaming chat completion
// and counts the requests it received.
func fakeModelServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","model":"probe-model","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	t.Cleanup(fake.Close)
	return fake, &hits
}

// publicLookup resolves every name to one public address (modelLookupIP seam).
func publicLookup(context.Context, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
}

func runtimeGuardServer(t *testing.T) (*Manager, *Server) {
	t.Helper()
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	if m.pg == nil {
		db.SkipNoPG(t)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return m, New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
}

func completeOnce(p llm.Provider) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _, _, err := p.Complete(ctx, llm.CompletionRequest{
		System:   []string{"probe"},
		Messages: []llm.Message{llm.UserText("ping")},
	})
	return err
}

func saveProfileRequest(s *Server, profile map[string]any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(profile)
	rec := httptest.NewRecorder()
	s.pgSaveProfile(rec, httptest.NewRequest(http.MethodPost, "/api/llm/profiles", bytes.NewReader(body)))
	return rec
}

// A profile whose base_url the connection test refuses (here a loopback
// address not listed in ARTEX_LLM_PRIVATE_ENDPOINTS) is refused when saved, and
// one stored by an earlier release is never contacted at run time: neither the
// per-profile provider nor the global one sends it a request or the stored key.

// Local model servers the guard allows keep working, at save and at run time:
// an exact host:port listed in ARTEX_LLM_PRIVATE_ENDPOINTS, for an OpenAI
// compatible server (vLLM) and an Ollama profile, and the built-in Ollama
// default when the base URL is left empty.
