package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
