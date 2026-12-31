// Package agent wires real LLM-driven planner and work agents (on top of the
// agent-core SDK) to the dual PostgreSQL graph. See the ARTEX architecture design doc
// §4.3 (planner) and §4.4 (work agent).
//
// Product AI access is provided only by an authenticated Codex account.
package agent

import (
	"context"
	"errors"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
	"net/http"
	"strings"
	"time"
)

// Config describes the LLM backend resolved from the environment.
type Config struct {
	// Zero Options preserves legacy behavior. Explicit options enable affinity.
	llmpolicy.Options
	Format llm.Format
	// AccountProvider is the authenticated Codex app-server adapter. It is the
	// only executable provider accepted by NewProvider.
	AccountProvider llm.Provider
	BaseURL         string
	APIKey          string
	Model           string
	// Proxy routes all LLM requests through the given proxy URL (http/https/socks5,
	// optionally with user:pass@ credentials). Empty means direct — it does NOT
	// fall back to the standard *_PROXY environment variables.
	Proxy string
	// RatePerSecond / RatePerMinute cap the shared request rate across ALL agents
	// using the provider (0 = that window unlimited).
	RatePerSecond float64
	RatePerMinute float64
	// ContextWindowK is the model's context window in K tokens (user-configured).
	// CompactionWindow applies a 32K floor for compaction math; ContextWindowTokens
	// does not, so routing and side-question budgets see the real window. 0 = default.
	ContextWindowK int
	// ThinkingType independently controls the thinking "on/off" field (thinking.type):
	//   "" = don't send (default, compatible with models that don't support the field);
	//   "disabled" = explicitly off; "enabled" = on. Fully decoupled from
	//   ReasoningEffort — some endpoints have no thinking field and activate thinking
	//   via the effort parameter alone, so the two can be set independently.
	ThinkingType string
	// ReasoningEffort independently controls the thinking "effort" field:
	//   "" = don't send (default); "low"/"medium"/"high"/"xhigh"/"max" = the effort level.
	//   Mapped to top-level reasoning_effort for OpenAI, and to output_config.effort
	//   for Anthropic.
	ReasoningEffort string
	// Stream controls whether this profile uses the streaming (SSE) API. true (default)
	// = streaming; false = true non-streaming (send stream:false, get the full JSON in
	// one shot, via Provider.Complete). Non-streaming bypasses some gateways' broken
	// SSE implementations (empty frames, dropped thinking frames), at the cost of
	// losing live progress / live token counts during the run. Mapped to
	// agentcore.Options.NonStreaming = !Stream.
	Stream bool
	// RequestTimeout overrides both LLM stall timers. Zero inherits the
	// separate server defaults. A negative value disables both timers.
	RequestTimeout time.Duration
	// MaxTokens is the per-reply output cap (tokens). 0 = don't send the field and let
	// the server default decide (historical behavior). Unlike ContextWindowK, which is
	// the model's total capacity used only locally to size compaction thresholds and
	// never sent in a request, this value is sent with every request. Mapped to
	// agentcore.Options.MaxTokens.
	MaxTokens int
	// MaxTokensField selects which request field carries MaxTokens, only effective for
	// format=openai:
	//   "" = max_tokens (default); "max_completion_tokens" = the newer field.
	// OpenAI reasoning models (o-series/GPT-5) accept only the latter and reject
	// max_tokens outright with unsupported_parameter, while most compatible gateways
	// accept only the former — so no auto-detection; the user picks per endpoint.
	MaxTokensField string
	// ExtraBody adds top-level fields to OpenAI Responses requests. Empty means
	// the provider sends its normal request unchanged.
	ExtraBody string
	// SessionHeaderKey names the header used in custom mode; its value is the
	// current logical session ID (or a recovered routing binding). Auto mode
	// resolves endpoint defaults, and off sends no session header. A nonempty
	// legacy key with zero Options keeps the original header transport.
	SessionHeaderKey string
	// UserAgent, when non-empty, overrides the User-Agent header on every outbound
	// LLM request built from this config. Empty = don't set it, leaving the Go/Norma
	// default UA untouched (the historical behavior). Validated by ValidateUserAgent.
	UserAgent string
	// CustomHeaders are static Bedrock gateway headers, one Name: Value per line.
	CustomHeaders string
	// Retry holds the retry parameters resolved for this config (profile override →
	// global policy → built-in default, resolved server-side). See RetryConfig for
	// the per-layer semantics; zero values = fully inherit the built-in defaults.
	Retry RetryConfig
	// HTTPTransport, when non-nil, is the base transport of the HTTP client built
	// from this config, in place of a clone of http.DefaultTransport. Proxy is
	// then not applied: the transport carries its own. The server's connection
	// test sets it to dial through its model URL guard.
	HTTPTransport http.RoundTripper
	// RedirectPolicy, when non-nil, vets each redirect that HTTP client follows.
	// An interface rather than a func field keeps Config comparable.
	RedirectPolicy interface {
		CheckRedirect(req *http.Request, via []*http.Request) error
	}
}

// RetryConfig holds the retry parameters that travel with one LLM config. The
// "attempts" of each layer share one semantics: 0 = use the built-in default count;
// negative = disable this layer's retries; >0 = use this value. The "interval" of
// each layer: 0 = keep the layer's original exponential backoff; >0 = use this
// fixed interval instead.
type RetryConfig struct {
	// ConnectAttempts/ConnectInterval: SDK connection retries (connection reset/
	// timeout/429/5xx, before the stream starts), mapped directly to
	// llm.Config.MaxRetries / RetryInterval. Default 3 attempts, exponential from
	// 0.5s (capped at 8s).
	ConnectAttempts int
	ConnectInterval time.Duration
	// EmptyAttempts/EmptyInterval: SDK empty-response retries (completed but no
	// content block, openai format only), mapped to llm.Config.EmptyResponseRetries /
	// EmptyResponseInterval. Default 2 attempts, same exponential ladder.
	EmptyAttempts int
	EmptyInterval time.Duration
	// StreamAttempts/StreamInterval: same-provider safe-window retries — a layer this
	// project adds on top of the SDK, replaying a broken/overloaded/in-stream 429 only
	// when no output has been delivered to the caller yet. Invisible to the SDK;
	// consumed by server/task_llm.go. Default 2 attempts, exponential from 0.5s
	// (capped at 4s).
	StreamAttempts int
	StreamInterval time.Duration
}

// compaction window resolution bounds (in K tokens). Below the floor the
// threshold math (window − summary reserve − buffer) would go non-positive and
// compaction would fire every turn; above the cap it would never fire.
const (
	defaultWindowK = 200  // unset → assume a 200K window (Claude default)
	minWindowK     = 32   // floor so effectiveWindow stays comfortably positive
	maxWindowK     = 1000 // cap at 1M tokens (user request)
)

// Historical format markers are retained for stored record decoding only.
const DefaultOllamaBaseURL = "" // retired record marker, not an endpoint
const FormatCodex llm.Format = "codex-chatgpt"
const FormatOllama llm.Format = "ollama"
const FormatBedrockGateway llm.Format = "bedrock-gateway"

func (c Config) CompactionWindow() int {
	k := c.ContextWindowK
	if k <= 0 {
		k = defaultWindowK
	}
	if k < minWindowK {
		k = minWindowK
	}
	if k > maxWindowK {
		k = maxWindowK
	}
	return k * 1000
}

// ContextWindowTokens returns the model's actual configured context window in
// tokens (0/unset → 200K, capped at 1M) without the 32K compaction-math floor.
// llmpool pre-filtering and sidequestion budgets use this so an 8K/16K profile
// is not treated as 32K — that leak lets an oversize request hit the small
// model, 400, and never fail over (shouldFailover ignores 400s).
func (c Config) ContextWindowTokens() int {
	k := c.ContextWindowK
	if k <= 0 {
		k = defaultWindowK
	}
	if k > maxWindowK {
		k = maxWindowK
	}
	return k * 1000
}

// compactionConfig builds the agent-core compaction config for a context window
// in tokens. agentcore.NewSession wires the summarizer (same provider) when this
// is set on Options.Compaction.
func compactionConfig(windowTokens int) *compaction.Config {
	if windowTokens <= 0 {
		windowTokens = defaultWindowK * 1000
	}
	return &compaction.Config{ContextWindow: windowTokens}
}

// FromEnv never imports AI accounts, keys or endpoint configuration.
func FromEnv() (Config, bool) { return Config{}, false }

// ConfigFrom decodes historical metadata, not an executable connection.
func ConfigFrom(provider, model, baseURL, apiKey, proxy string) Config {
	return Config{Format: llm.Format(strings.TrimSpace(provider)), Model: strings.TrimSpace(model), BaseURL: strings.TrimSpace(baseURL), APIKey: strings.TrimSpace(apiKey), Proxy: strings.TrimSpace(proxy), Stream: true}
}
func (c Config) Provider() string  { return string(c.Format) }
func (c Config) NeedsAPIKey() bool { return false }
func (c Config) NewProvider() (llm.Provider, error) {
	if c.Format != FormatCodex || c.AccountProvider == nil || c.APIKey != "" || c.BaseURL != "" || c.Proxy != "" || c.CustomHeaders != "" || c.ExtraBody != "" || c.HTTPTransport != nil || c.RedirectPolicy != nil || c.SessionHeaderKey != "" {
		return nil, errors.New("AI requires a Codex ChatGPT account connection")
	}
	if account, ok := c.AccountProvider.(interface{ AccountReady() bool }); ok && !account.AccountReady() {
		return nil, errors.New("Codex account is not ready")
	}
	return c.AccountProvider, nil
}
func IsQuotaExhaustedMessage(message string) bool { return llmpolicy.IsQuotaExhaustedMessage(message) }
func (c Config) ResponseTimeouts() (header, idle time.Duration) {
	if c.RequestTimeout != 0 {
		return c.RequestTimeout, c.RequestTimeout
	}
	if timeout := LLMRequestTimeout(); timeout > 0 {
		return timeout, timeout
	}
	return LLMResponseHeaderTimeout(), LLMStreamIdleTimeout()
}
func TestConnection(ctx context.Context, c Config) (time.Duration, string, error) {
	start := time.Now()
	p, err := c.NewProvider()
	if err != nil {
		return 0, "", err
	}
	m, _, _, err := p.Complete(ctx, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("Reply with the digit 4.")}})
	return time.Since(start), m.Text(), err
}
