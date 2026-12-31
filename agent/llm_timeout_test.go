package agent

import (
	"context"
	"io"
	"runtime"
	"sync"
	"testing"
	"time"
)

func waitForGoroutinesToSettle(t *testing.T, maxAllowed int) {
	t.Helper()
	deadline := time.Now().Add(1 * time.Second)
	for {
		runtime.GC()
		if cur := runtime.NumGoroutine(); cur <= maxAllowed {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine count did not settle: got %d, want <= %d", runtime.NumGoroutine(), maxAllowed)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLLMTimeoutEnvParsing(t *testing.T) {
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "")
	t.Setenv("ARTEX_LLM_REQUEST_TIMEOUT", "")
	if got := LLMResponseHeaderTimeout(); got != DefaultLLMResponseHeaderTimeout {
		t.Fatalf("default header timeout = %v, want %v", got, DefaultLLMResponseHeaderTimeout)
	}
	if got := LLMStreamIdleTimeout(); got != DefaultLLMStreamIdleTimeout {
		t.Fatalf("default stream idle timeout = %v, want %v", got, DefaultLLMStreamIdleTimeout)
	}
	if got := LLMRequestTimeout(); got != 0 {
		t.Fatalf("default request timeout = %v, want 0 (unset)", got)
	}

	t.Setenv("ARTEX_LLM_REQUEST_TIMEOUT", "2m")
	if got := LLMRequestTimeout(); got != 2*time.Minute {
		t.Fatalf("request timeout = %v, want 2m", got)
	}
	// One bound for both timers, ahead of the separate settings.
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "45s")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "90s")
	if h, i := (Config{}).ResponseTimeouts(); h != 2*time.Minute || i != 2*time.Minute {
		t.Fatalf("response timeouts = %v/%v, want 2m/2m from ARTEX_LLM_REQUEST_TIMEOUT", h, i)
	}
	// A profile's own timeout still wins.
	if h, i := (Config{RequestTimeout: 10 * time.Second}).ResponseTimeouts(); h != 10*time.Second || i != 10*time.Second {
		t.Fatalf("profile timeouts = %v/%v, want 10s/10s", h, i)
	}
	// An invalid single bound falls back to the separate settings.
	t.Setenv("ARTEX_LLM_REQUEST_TIMEOUT", "not-a-duration")
	if got := LLMRequestTimeout(); got != 0 {
		t.Fatalf("invalid request timeout = %v, want 0", got)
	}
	if h, i := (Config{}).ResponseTimeouts(); h != 45*time.Second || i != 90*time.Second {
		t.Fatalf("fallback timeouts = %v/%v, want 45s/90s", h, i)
	}

	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "45s")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "90s")
	if got := LLMResponseHeaderTimeout(); got != 45*time.Second {
		t.Fatalf("override header timeout = %v, want 45s", got)
	}
	if got := LLMStreamIdleTimeout(); got != 90*time.Second {
		t.Fatalf("override stream idle timeout = %v, want 90s", got)
	}

	for _, bad := range []string{"0", "-5s", "not-a-duration"} {
		t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", bad)
		t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", bad)
		if got := LLMResponseHeaderTimeout(); got != DefaultLLMResponseHeaderTimeout {
			t.Fatalf("invalid header timeout %q = %v, want default %v", bad, got, DefaultLLMResponseHeaderTimeout)
		}
		if got := LLMStreamIdleTimeout(); got != DefaultLLMStreamIdleTimeout {
			t.Fatalf("invalid stream idle timeout %q = %v, want default %v", bad, got, DefaultLLMStreamIdleTimeout)
		}
	}

	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "72h")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "72h")
	if got := LLMResponseHeaderTimeout(); got != maxLLMTimeout {
		t.Fatalf("clamped header timeout = %v, want %v", got, maxLLMTimeout)
	}
	if got := LLMStreamIdleTimeout(); got != maxLLMTimeout {
		t.Fatalf("clamped stream idle timeout = %v, want %v", got, maxLLMTimeout)
	}
}

// A provider endpoint that accepts the connection and never answers must fail
// within the configured bound, not hang the caller (#1565).

type eofOnCancelReadCloser struct {
	ctx       context.Context
	prefix    []byte
	prefixOut bool
	onBlock   func()
	eofBytes  []byte
	once      sync.Once
}

func (r *eofOnCancelReadCloser) Read(p []byte) (int, error) {
	if !r.prefixOut && len(r.prefix) > 0 {
		r.prefixOut = true
		n := copy(p, r.prefix)
		return n, nil
	}
	if r.onBlock != nil {
		r.once.Do(r.onBlock)
	}
	<-r.ctx.Done()
	if len(r.eofBytes) > 0 {
		n := copy(p, r.eofBytes)
		return n, io.EOF
	}
	return 0, io.EOF
}

func (r *eofOnCancelReadCloser) Close() error { return nil }

type scriptedReadResult struct {
	data []byte
	err  error
}

type scriptedReadCloser struct {
	reads []scriptedReadResult
	idx   int
}

func (s *scriptedReadCloser) Read(p []byte) (int, error) {
	if s.idx >= len(s.reads) {
		return 0, io.EOF
	}
	res := s.reads[s.idx]
	s.idx++
	n := copy(p, res.data)
	return n, res.err
}

func (s *scriptedReadCloser) Close() error { return nil }
