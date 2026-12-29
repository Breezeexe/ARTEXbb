package agent

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func TestConnectionDiagnosticsOmitRawProviderData(t *testing.T) {
	const (
		key       = "fixture-test-connection-key"
		proxyAuth = "fixture-test-connection-proxy"
		endpoint  = "fixture-test-connection-endpoint"
		cookie    = "fixture-test-connection-cookie"
		echo      = "fixture-test-connection-other"
		payload   = key + " " + proxyAuth + " Cookie: session=" + cookie + " " + echo
	)
	for _, tt := range []struct {
		name        string
		status      int
		body        string
		wantReply   string
		wantError   string
		logEvidence string
	}{
		{
			name: "success", status: http.StatusOK,
			body:      fmt.Sprintf(`{"id":"x","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, payload),
			wantReply: "Model returned text", logEvidence: `"status":200`,
		},
		{
			name: "http rejection", status: http.StatusUnauthorized,
			body:      fmt.Sprintf(`{"error":{"message":%q}}`, payload),
			wantError: "HTTP 401", logEvidence: `"status":401`,
		},
		{
			name: "transport failure", wantError: "connection failed",
			logEvidence: "no HTTP response",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			cfg := ConfigFrom("openai", "m", "https://example.invalid/"+endpoint, key, "http://user:"+proxyAuth+"@proxy.invalid")
			cfg.Stream = false
			cfg.Retry.ConnectAttempts = -1
			cfg.HTTPTransport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "Bearer "+key {
					t.Error("authentication is missing on the provider request")
				}
				packet, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Contains(packet, []byte(`"ping"`)) {
					t.Error("provider did not receive the test prompt")
				}
				for _, marker := range []string{key, proxyAuth, endpoint} {
					if bytes.Contains(packet, []byte(marker)) {
						t.Error("a credential or endpoint reached the test prompt")
					}
				}
				if tt.status == 0 {
					return nil, errors.New(payload)
				}
				return &http.Response{
					StatusCode: tt.status,
					Status:     fmt.Sprintf("%d %s", tt.status, http.StatusText(tt.status)),
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(tt.body)),
				}, nil
			})

			_, reply, err := TestConnection(t.Context(), cfg)
			logged := output.String()
			visible := reply + fmt.Sprint(err) + logged
			for _, marker := range []string{key, proxyAuth, endpoint, cookie, echo} {
				if strings.Contains(visible, marker) {
					t.Error("a fixture credential or endpoint appears in the diagnostic output")
				}
			}
			if reply != tt.wantReply || (tt.wantError == "" && err != nil) ||
				(tt.wantError != "" && (err == nil || !strings.Contains(err.Error(), tt.wantError))) {
				t.Error("test connection did not expose the expected sanitized result")
			}
			if !strings.Contains(logged, `"time":`) || !strings.Contains(logged, "[llm-test]") ||
				!strings.Contains(logged, tt.logEvidence) ||
				(tt.status > 0 && !strings.Contains(logged, `"attempt":1`)) {
				t.Error("diagnostic log lost time, action or attempt result")
			}
		})
	}
}

func TestConnectionInvalidConfigurationDoesNotEchoInput(t *testing.T) {
	const marker = "fixture-test-connection-format"
	_, reply, err := TestConnection(t.Context(), Config{Format: llm.Format(marker)})
	if err == nil || reply != "" || strings.Contains(err.Error(), marker) {
		t.Fatal("invalid configuration must fail without echoing input")
	}
}
