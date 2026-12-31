package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

func TestCodexOnlyRetiresAlternateConnectionHandlers(t *testing.T) {
	s := &Server{}
	for name, handler := range map[string]func(w http.ResponseWriter, r *http.Request){
		"legacy": s.setLLM, "test": s.testLLM, "save": s.pgSaveProfile, "models": s.pgListModels, "activate": s.pgActivateProfile, "reload": s.pgReloadActiveProfile,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/", strings.NewReader(`{"provider":"openai","api_key":"never-echo","base_url":"http://127.0.0.1"}`))
			handler(w, r)
			if w.Code != 410 || strings.Contains(w.Body.String(), "never-echo") {
				t.Fatalf("got %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestCodexOnlySavedProfilesNeverResolve(t *testing.T) {
	for _, format := range []string{"anthropic", "openai", "openai-responses", "ollama", "bedrock-gateway"} {
		cfg, ok := configFromProfile(&db.LLMProfile{Format: format, APIKey: "legacy-secret", BaseURL: "https://legacy.invalid", Model: "legacy"})
		if ok || cfg.AccountProvider != nil {
			t.Fatalf("legacy config accepted: %s", format)
		}
		if _, err := agent.ConfigFrom(format, "legacy", "https://legacy.invalid", "secret", "").NewProvider(); err == nil {
			t.Fatal("legacy factory accepted")
		}
	}
}

func TestCodexOnlyStartupIgnoresLegacyEnvAndSavedProfile(t *testing.T) {
	var calls atomic.Int32
	legacy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer legacy.Close()
	t.Setenv("OPENAI_API_KEY", "legacy-must-not-be-used")
	t.Setenv("ANTHROPIC_API_KEY", "legacy-must-not-be-used")
	t.Setenv("ARTEX_LLM_PROVIDER", "openai")
	t.Setenv("ARTEX_LLM_BASE_URL", legacy.URL+"/v1")
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	id, err := m.pg.SaveProfile(&db.LLMProfile{Name: fmt.Sprintf("retired-startup-%d", time.Now().UnixNano()), Format: "openai", Model: "retired", BaseURL: legacy.URL + "/v1", APIKey: "legacy-must-not-be-used", IsDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	defer m.pg.Exec("DELETE FROM llm_profiles WHERE id=$1", id)
	ctx, cancel := context.WithCancel(t.Context())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir(), WithLocalWorkspace(netip.MustParseAddr("172.29.0.1")))
	defer stopTestServer(t, s, cancel)
	if _, on := s.currentLLMConfig(); on {
		t.Fatal("legacy profile activated at startup")
	}
	if s.resolveChatAgent(&db.Conversation{AgentKey: "mainagent", LLMProfileID: &id}) != nil {
		t.Fatal("legacy chat binding activated")
	}
	w := httptest.NewRecorder()
	s.pgListProfiles(w, httptest.NewRequest("GET", "/api/llm/profiles", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), "legacy-must-not-be-used") || !strings.Contains(w.Body.String(), `"profiles":[]`) {
		t.Fatal("retired profiles exposed")
	}
	if calls.Load() != 0 {
		t.Fatal("alternate inference route contacted")
	}
}
