package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/testexec"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/artex/traffic"
)

type scriptedRunnerFixture struct {
	runner *testexec.Runner
	routes map[string]string
}

// These tests exercise lifecycle/capture across the runner interface, not
// Docker containment. The backend accepts only scripts authored by the test;
// external HTTP identities have exact local routes and no network fallback.
func installScriptedRunner(t *testing.T, m *Manager, e *Engine) *scriptedRunnerFixture {
	t.Helper()
	if m.Traffic() == nil {
		recorder, err := traffic.Open(t.TempDir(), "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		m.mu.Lock()
		m.traffic = recorder
		m.mu.Unlock()
		m.startStagnation()
	}
	f := &scriptedRunnerFixture{routes: map[string]string{}}
	r := &testexec.Runner{Root: func(task string) string { return filepath.Join(m.dir, "tasks", task) }}
	f.runner = r
	r.Configure = func(ctx context.Context, task string, req sandbox.ExecRequest) ([]string, func()) {
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, in *http.Request) {
			to, ok := f.routes[in.URL.Host]
			if !ok {
				http.Error(w, "unknown fixture route", 403)
				return
			}
			u := *in.URL
			u.Host = to
			out := in.Clone(ctx)
			out.URL = &u
			out.RequestURI = ""
			out.Header = in.Header.Clone()
			out.Header.Del("Proxy-Authorization")
			tr := &http.Transport{Proxy: nil}
			defer tr.CloseIdleConnections()
			resp, err := tr.RoundTrip(out)
			if err != nil {
				http.Error(w, "fixture transport failed", 502)
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			if err != nil {
				http.Error(w, "fixture read failed", 502)
				return
			}
			id, err := m.traffic.RecordWireExchange(traffic.WireExchange{TaskID: task, Method: in.Method, URL: in.URL.String(), Status: resp.StatusCode, ResponseHead: []byte(fmt.Sprintf("HTTP/1.1 %d\r\n\r\n", resp.StatusCode)), ResponseBody: body})
			if err != nil {
				t.Errorf("capture: %v", err)
			}
			if req.Capture != nil {
				m.traffic.BashLoopGuard().ObserveResponse(traffic.BashLoopSample{TaskID: task, CallToken: req.Capture.CallToken, ExchangeID: id, Method: in.Method, Host: in.URL.Host, Template: db.TemplatePath(in.URL.Path), Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Header: resp.Header, Body: body})
			}
			for k, vs := range resp.Header {
				for _, v := range vs {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(body)
		}))
		return []string{"HTTP_PROXY=" + proxy.URL, "http_proxy=" + proxy.URL, "HTTPS_PROXY=" + proxy.URL, "https_proxy=" + proxy.URL, "NO_PROXY=", "no_proxy="}, proxy.Close
	}
	previous := agent.CurrentSandboxExecutor()
	agent.SetSandboxExecutor(&agent.SandboxExecutor{Mode: sandbox.ModeRequired, Runner: r, CaptureCACert: m.traffic.CACertPath, CaptureToken: m.traffic.CaptureToken})
	t.Cleanup(func() { agent.SetSandboxExecutor(previous) })
	e.SetSandbox(r, sandbox.ModeRequired, m.dir)
	return f
}

var localFixtureURL = regexp.MustCompile(`http://127\.0\.0\.[0-9]+:[0-9]+`)

func (f *scriptedRunnerFixture) commands(commands []string) []string {
	result := make([]string, len(commands))
	for i, command := range commands {
		result[i] = localFixtureURL.ReplaceAllStringFunc(command, func(raw string) string {
			u, _ := url.Parse(raw)
			key := "93.184.216.34:" + u.Port()
			f.routes[key] = u.Host
			return "http://" + key
		})
	}
	f.runner.Allow(result...)
	return result
}

func (f *scriptedRunnerFixture) server(srv *httptest.Server) {
	srv.URL = strings.TrimSuffix(f.commands([]string{srv.URL})[0], "/")
}
