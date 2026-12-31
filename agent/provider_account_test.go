package agent

import (
	"context"
	"iter"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

type accountProviderFixture struct{}

func (*accountProviderFixture) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {}
}
func (*accountProviderFixture) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{}, "", llm.Usage{}, nil
}

func TestFromEnvIgnoresLegacyProvidersAndCredentials(t *testing.T) {
	for _, key := range []string{"ARTEX_LLM_PROVIDER", "ARTEX_LLM_MODEL", "ARTEX_LLM_BASE_URL", "ARTEX_LLM_PROXY", "ARTEX_LLM_API_KEY", "ARTEX_LLM_CUSTOM_HEADERS", "ANTHROPIC_API_KEY", "OPENAI_API_KEY"} {
		t.Setenv(key, "legacy-value")
	}
	if cfg, ok := FromEnv(); ok || cfg.Format != "" {
		t.Fatalf("FromEnv() = (%+v, %v), want empty config and false", cfg, ok)
	}
}

func TestNewProviderOnlyAcceptsCleanCodexAccountProvider(t *testing.T) {
	account := &accountProviderFixture{}
	cfg := Config{Format: FormatCodex, AccountProvider: account}
	got, err := cfg.NewProvider()
	if err != nil || got != account {
		t.Fatalf("clean Codex config = (%T, %v), want same account provider", got, err)
	}

	for _, legacy := range []Config{
		{Format: llm.FormatOpenAI, APIKey: "legacy"},
		{Format: llm.FormatOpenAIResponses, BaseURL: "https://legacy.invalid"},
		{Format: llm.FormatAnthropic, APIKey: "legacy"},
		{Format: FormatOllama, BaseURL: "http://legacy.invalid"},
		{Format: FormatBedrockGateway, BaseURL: "https://legacy.invalid", APIKey: "legacy"},
		{Format: FormatCodex},
		{Format: FormatCodex, AccountProvider: account, APIKey: "legacy"},
		{Format: FormatCodex, AccountProvider: account, BaseURL: "https://legacy.invalid"},
		{Format: FormatCodex, AccountProvider: account, Proxy: "http://legacy.invalid"},
		{Format: FormatCodex, AccountProvider: account, CustomHeaders: "X-Legacy: value"},
		{Format: FormatCodex, AccountProvider: account, ExtraBody: `{"legacy":true}`},
	} {
		if got, err := legacy.NewProvider(); err == nil || got != nil {
			t.Errorf("NewProvider(%+v) = (%T, %v), want refusal", legacy, got, err)
		}
	}
}

func TestConfigProviderNamesCodexAccount(t *testing.T) {
	if got := (Config{Format: FormatCodex}).Provider(); got != string(FormatCodex) {
		t.Fatalf("Provider() = %q, want %q", got, FormatCodex)
	}
}
