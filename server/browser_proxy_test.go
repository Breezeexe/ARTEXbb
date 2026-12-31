package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/evidence"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/traffic"
)

func TestBrowserMCPRowWithProxyScopedCopy(t *testing.T) {
	row := &db.MCPServer{
		Name: "browser", Transport: "stdio", Command: "playwright-mcp",
		Args: encodeJSON([]string{"--headless", "--browser", "chromium", "--proxy-server", "http://127.0.0.1:8788"}),
		Env:  encodeJSON(map[string]string{"NODE_EXTRA_CA_CERTS": "/ca.pem"}),
	}
	authURL := "http://artex-task:101.token@127.0.0.1:43210"
	scoped := browserMCPRowWithProxy(row, authURL)
	if scoped == row {
		t.Fatal("browserMCPRowWithProxy must copy the row")
	}
	args := decodeStrSlice(scoped.Args)
	if len(args) < 2 || args[len(args)-2] != "--proxy-server" || args[len(args)-1] != authURL {
		t.Fatalf("scoped args = %v", args)
	}
	for _, a := range args {
		if strings.HasPrefix(a, "--proxy-server=") {
			t.Fatalf("stale --proxy-server= arg kept: %v", args)
		}
	}
	env := decodeStrMap(scoped.Env)
	if env["NODE_EXTRA_CA_CERTS"] != "/ca.pem" {
		t.Fatalf("CA env lost: %v", env)
	}
	if strings.Contains(string(row.Args), "token") || strings.Contains(string(row.Env), "token") {
		t.Fatalf("stored row changed/leaked credentials: %s %s", row.Args, row.Env)
	}
}

func TestBrowserMCPRowWithCaptureCAPin(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ARTEX Test Capture CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	row := &db.MCPServer{
		Name: "browser", Transport: "stdio", Command: "playwright-mcp",
		Args: encodeJSON([]string{"--headless", "--browser", "chromium"}),
		Env:  encodeJSON(map[string]string{"NODE_EXTRA_CA_CERTS": caPath}),
	}
	pinned, cleanup, err := browserMCPRowWithCaptureCAPin(row)
	if err != nil {
		t.Fatal(err)
	}
	if pinned == row || cleanup == nil {
		t.Fatal("expected a per-run copy with cleanup")
	}
	env := decodeStrMap(pinned.Env)
	cfgPath := env["PLAYWRIGHT_MCP_CONFIG"]
	if cfgPath == "" || env["NODE_EXTRA_CA_CERTS"] != caPath {
		t.Fatalf("pinned env = %v", env)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	spki, err := certSPKIHash(caPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "--ignore-certificate-errors-spki-list="+spki) {
		t.Fatalf("capture config lacks CA SPKI pin: %s", raw)
	}
	if strings.Contains(string(raw), `"--ignore-certificate-errors"`) {
		t.Fatalf("capture config disables TLS verification globally: %s", raw)
	}
	if strings.Contains(string(row.Env), "PLAYWRIGHT_MCP_CONFIG") {
		t.Fatal("stored row was mutated")
	}
	cleanup()
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("capture config not removed: %v", err)
	}

	admin := &db.MCPServer{
		Name: "browser", Transport: "stdio", Command: "playwright-mcp",
		Args: encodeJSON([]string{"--config", "/admin/playwright.json"}),
		Env:  encodeJSON(map[string]string{"NODE_EXTRA_CA_CERTS": caPath}),
	}
	got, clean, err := browserMCPRowWithCaptureCAPin(admin)
	if err != nil || got != admin || clean != nil {
		t.Fatalf("admin config was replaced: gotSame=%v hasCleanup=%v err=%v", got == admin, clean != nil, err)
	}
}

func TestSharedBrowserEnsureTaskSerializesWithStop(t *testing.T) {
	entered := make(chan string, 2)
	release := make(chan struct{})
	b := newSharedBrowser(context.Background(), sharedBrowserConfig{
		ProfileDir: t.TempDir(),
		TaskProxy: func(taskID string) (*traffic.BrowserProxy, error) {
			entered <- taskID
			if taskID == "1" {
				<-release
			}
			return nil, errors.New("factory stop")
		},
	})
	err1 := make(chan error, 1)
	go func() {
		err1 <- b.EnsureTask(context.Background(), "task-1", "http://127.0.0.1:8788", "", "h1", "1")
	}()
	if got := <-entered; got != "1" {
		t.Fatalf("first factory call = %q", got)
	}
	err2 := make(chan error, 1)
	go func() {
		err2 <- b.EnsureTask(context.Background(), "task-2", "http://127.0.0.1:8788", "", "h2", "2")
	}()
	select {
	case got := <-entered:
		t.Fatalf("second EnsureTask entered the factory while the first still owned the proxy: %q", got)
	case <-time.After(50 * time.Millisecond):
	}
	stopDone := make(chan struct{})
	go func() { b.Stop(); close(stopDone) }()
	select {
	case <-stopDone:
		t.Fatal("Stop completed while EnsureTask still owned the task proxy")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-err1; err == nil {
		t.Fatal("first EnsureTask succeeded despite factory error")
	}
	if got := <-entered; got != "2" {
		t.Fatalf("second factory call = %q", got)
	}
	if err := <-err2; err == nil {
		t.Fatal("second EnsureTask succeeded despite factory error")
	}
	select {
	case <-stopDone:
	case <-time.After(time.Second):
		t.Fatal("Stop did not finish after EnsureTask released the proxy")
	}
}

type stubNetConn struct{ net.Conn }

var browserLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
	return nil, errors.New("unexpected browser fixture DNS")
}

// Resolve browser targets through the same resolver seam as HTTP and SOCKS.
type browserFixtureResolver struct{}

func (browserFixtureResolver) Name() string { return "browser fixture" }
func (browserFixtureResolver) LookupIPs(ctx context.Context, host string) ([]netip.Addr, error) {
	return browserLookupNetIP(ctx, host+".")
}

func browserFixtureManager(t *testing.T, approved ...db.TargetExemption) *Manager {
	t.Helper()
	gate := intercept.New(nil)
	gate.SetDerivedExemptions(func() []string { return nil })
	if len(approved) > 0 {
		gate = fixtureGate(t, approved...)
	}
	gate.SetResolver(browserFixtureResolver{})
	m := &Manager{interceptor: gate, tasks: map[string]*Task{"42": {ID: "42", interceptor: gate}}}
	gate.SetReservedHosts(m.targetGateGatewayHosts)
	return m
}

func TestBrowserTaskPinDialRefusesNewReservationOnRetry(t *testing.T) {
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	t.Setenv("ARTEX_LLM_BASE_URL", "")
	t.Setenv("LLM_BASE_URL", "")
	m := browserFixtureManager(t, db.TargetExemption{Host: "browser.example.test", Port: 8443})
	browserLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("93.184.216.35")}, nil
	}
	var calls int
	open := func(context.Context, string, string) (net.Conn, error) {
		calls++
		m.interceptor.SetDerivedExemptions(func() []string { return []string{"https://93.184.216.35:8443"} })
		return nil, errors.New("first address down")
	}
	_, err := m.browserTaskPinDial("42")(t.Context(), "tcp", "browser.example.test:8443", open)
	if err == nil || !strings.Contains(err.Error(), "external actions require a public destination") || calls != 1 {
		t.Fatalf("new service reservation: err=%v, dial attempts=%d; want refusal before retry", err, calls)
	}
}

func TestBrowserTaskPinDialRechecksGatewayBeforeRetry(t *testing.T) {
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	t.Setenv("ARTEX_LLM_BASE_URL", "")
	t.Setenv("LLM_BASE_URL", "")
	m := browserFixtureManager(t, db.TargetExemption{Host: "browser.example.test", Port: 8443})
	var attempts, lookups int
	browserLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("93.184.216.35")}, nil
	}
	open := func(context.Context, string, string) (net.Conn, error) {
		attempts++
		t.Setenv("ARTEX_LLM_BASE_URL", "https://93.184.216.35/v1")
		return nil, errors.New("fixture connection failed")
	}
	_, err := m.browserTaskPinDial("42")(t.Context(), "tcp", "browser.example.test:8443", open)
	if err == nil || attempts != 1 || lookups != 1 {
		t.Fatalf("gateway changed: err=%v DNS=%d dials=%d", err, lookups, attempts)
	}
}

func TestBrowserTaskPinDialResolvesPinnedAddress(t *testing.T) {
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	t.Setenv("ARTEX_LLM_BASE_URL", "")
	t.Setenv("LLM_BASE_URL", "")
	m := browserFixtureManager(t, db.TargetExemption{Host: "target.example.test", Port: 8443})
	dial := m.browserTaskPinDial("42")
	const first, second = "93.184.216.34", "93.184.216.35"
	var dialed []string
	open := func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		if addr == first+":8443" {
			return nil, errors.New("first address down")
		}
		return stubNetConn{}, nil
	}
	answers := []netip.Addr{netip.MustParseAddr(first), netip.MustParseAddr(second)}
	browserLookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host != "target.example.test." {
			t.Errorf("DNS lookup used %q, want absolute hostname", host)
		}
		return answers, nil
	}
	conn, err := dial(context.Background(), "tcp", "target.example.test:8443", open)
	if err != nil || conn == nil {
		t.Fatalf("fallback dial = (%v, %v)", conn, err)
	}
	if len(dialed) != 2 || dialed[0] != first+":8443" || dialed[1] != second+":8443" {
		t.Fatalf("browser dialed %v, want both validated IPs in order", dialed)
	}
	dialed = nil
	answers[1] = netip.MustParseAddr("10.0.0.5")
	_, err = dial(context.Background(), "tcp", "target.example.test:8443", open)
	if code, _ := intercept.IsTargetBlocked(err); code != intercept.TargetNonPublic {
		t.Errorf("changed DNS answer with private IP err = %v, want refusal", err)
	}
	if len(dialed) != 0 {
		t.Fatalf("refused target reached open: %v", dialed)
	}
}

func TestBrowserTaskPinDialHardDeniesGatewayAliases(t *testing.T) {
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	t.Setenv("ARTEX_LLM_BASE_URL", "https://gateway.example.test/v1")
	t.Setenv("LLM_BASE_URL", "")
	m := browserFixtureManager(t, db.TargetExemption{Host: "alias.example.test", Port: 443})
	dial := m.browserTaskPinDial("42")
	browserLookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "gateway.example.test.", "alias.example.test.":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("203.0.113.7")}, nil
		}
	}
	var opened bool
	open := func(context.Context, string, string) (net.Conn, error) {
		opened = true
		return stubNetConn{}, nil
	}
	for _, target := range []string{"alias.example.test:443", "[::ffff:93.184.216.34]:443", "93.184.216.34:443", "gateway.example.test:443"} {
		if _, err := dial(context.Background(), "tcp", target, open); err == nil {
			t.Fatalf("gateway alias target %s was allowed", target)
		}
	}
	if opened {
		t.Fatal("a gateway address reached the upstream dial")
	}
}

func TestBrowserTaskPinDialFailsClosedOnGatewayResolveFailure(t *testing.T) {
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	t.Setenv("ARTEX_LLM_BASE_URL", "https://gateway.example.test/v1")
	t.Setenv("LLM_BASE_URL", "")
	m := browserFixtureManager(t, db.TargetExemption{Host: "target.example.test", Port: 443})
	dial := m.browserTaskPinDial("42")
	browserLookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "gateway.example.test." {
			return nil, errors.New("dns down")
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	var opened bool
	open := func(context.Context, string, string) (net.Conn, error) {
		opened = true
		return stubNetConn{}, nil
	}
	if _, err := dial(context.Background(), "tcp", "target.example.test:443", open); err == nil || !strings.Contains(err.Error(), "cannot determine LLM gateway addresses") {
		t.Fatalf("gateway resolve failure err = %v, want fail-closed denial", err)
	}
	if opened {
		t.Fatal("browser dialed with unresolved gateway addresses")
	}
}

func TestSharedBrowserArgsKeepPasswordStoreAndDisableBackgroundNoise(t *testing.T) {
	args := sharedBrowserArgs("/tmp/profile", "http://127.0.0.1:9999", "spki", "linux", false)
	want := map[string]bool{
		"--password-store=basic": false, "--disable-background-networking": false,
		"--disable-component-update": false, "--proxy-server=http://127.0.0.1:9999": false,
	}
	for _, a := range args {
		if _, ok := want[a]; ok {
			want[a] = true
		}
	}
	for flag, ok := range want {
		if !ok {
			t.Fatalf("sharedBrowserArgs missing %q: %v", flag, args)
		}
	}
}

func TestBrowserHardDeniedHost(t *testing.T) {
	for _, host := range []string{"localhost", "app.localhost", "127.0.0.1", "127.8.8.8", "::1", "[::1]", "169.254.169.254", "fe80::1", "0.0.0.0",
		"100.100.100.200", "168.63.129.16", "fd00:ec2::254", "[fd20:ce::254]", "64:ff9b::6464:64c8", "64:ff9b::a9fe:a9fe",
		// The translating forms carry the IPv4 destination inside an IPv6
		// address, where no IPv6 predicate can see it: 6to4 of 127.0.0.1, of
		// 169.254.169.254 and of 224.0.0.1, plus the local-use NAT64 prefix,
		// whose layout is operator-chosen and so is refused whole.
		"2002:7f00:1::", "2002:a9fe:a9fe::", "2002:e000:1::", "[2002:7f00:1::]", "64:ff9b:1::7f00:1",
		"64:ff9b::a00:5", "10.0.0.5", "203.0.113.7"} {
		if _, ok := intercept.ExternalHost(host); ok {
			t.Errorf("host %q should be hard denied", host)
		}
	}
	for _, host := range []string{"app.example.test", "93.184.216.34"} {
		if _, ok := intercept.ExternalHost(host); !ok {
			t.Errorf("host %q should not be hard denied by the local/platform rule", host)
		}
	}
	t.Setenv("ARTEX_LLM_BASE_URL", "https://llm.internal.example/v1/chat")
	t.Setenv("LLM_BASE_URL", "")
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	browserLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.36")}, nil
	}
	m := browserFixtureManager(t)
	reserved := func(host string) bool {
		return m.interceptor.CheckServiceDestination(t.Context(), net.JoinHostPort(host, "443"), []netip.Addr{netip.MustParseAddr("93.184.216.34")}) != nil
	}
	if !reserved("llm.internal.example") {
		t.Fatal("configured LLM host was not hard denied")
	}
	if reserved("app.example.test") {
		t.Fatal("unrelated target was hard denied")
	}
	if got := gatewayHostFromEndpoint("http://user:pass@api.example.test:8080/v1"); got != "api.example.test" {
		t.Fatalf("gatewayHostFromEndpoint = %q", got)
	}
	t.Setenv("ARTEX_LLM_BASE_URL", "https://10.0.0.5/v1")
	if !reserved("::ffff:10.0.0.5") {
		t.Fatal("IPv4-mapped configured gateway address was not hard denied")
	}
}

func TestSharedBrowserEnsureTaskFailsClosedOnProxyFactoryError(t *testing.T) {
	b := newSharedBrowser(context.Background(), sharedBrowserConfig{
		ProfileDir: t.TempDir(),
		TaskProxy: func(string) (*traffic.BrowserProxy, error) {
			return nil, errors.New("recording proxy unavailable")
		},
	})
	err := b.EnsureTask(context.Background(), "task-1", "http://127.0.0.1:8788", "", "t1/worker", "1")
	if err == nil || !strings.Contains(err.Error(), "task browser proxy") {
		t.Fatalf("EnsureTask error = %v, want fail-closed task browser proxy error", err)
	}
	if bp, err := (&Server{}).browserProxyForTask("1"); bp != nil || err == nil {
		t.Fatalf("browserProxyForTask without manager = (%v, %v), want refusal", bp, err)
	}
	if bp, err := (&Server{m: &Manager{}}).browserProxyForTask("1"); bp != nil || err == nil {
		t.Fatalf("browserProxyForTask without policy proxy = (%v, %v), want refusal", bp, err)
	}
	if bp, err := (&Server{}).browserProxyForTask(""); bp != nil || err != nil {
		t.Fatalf("browserProxyForTask without task = (%v, %v), want nil", bp, err)
	}
}

func TestBrowserTaskPinDialHardDeniesBeforeDialing(t *testing.T) {
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	t.Setenv("ARTEX_LLM_BASE_URL", "")
	t.Setenv("LLM_BASE_URL", "")
	m := browserFixtureManager(t)
	dial := m.browserTaskPinDial("42")
	var lookups int
	browserLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	var opened bool
	open := func(context.Context, string, string) (net.Conn, error) {
		opened = true
		return nil, errors.New("unexpected dial")
	}
	for _, target := range []string{
		"localhost:80", "127.0.0.1:8080", "[::1]:443", "169.254.169.254:80",
		"10.0.0.5:443", "[fc00::5]:443", "[::ffff:10.0.0.5]:443", "100.64.0.5:80",
		"storage:8080", "db.cluster.local:443", "metadata.google.internal.:80",
	} {
		if _, err := dial(context.Background(), "tcp", target, open); err == nil || !strings.Contains(err.Error(), "local or platform host") {
			t.Errorf("dial(%s) err = %v, want hard-deny", target, err)
		}
	}
	if opened {
		t.Fatal("hard-denied target reached the open callback")
	}
	if lookups != 0 {
		t.Fatalf("hard-denied targets triggered %d DNS lookups, want zero", lookups)
	}
	if _, err := dial(context.Background(), "tcp", "browser.example.test:fixture-secret", open); err == nil || strings.Contains(err.Error(), "fixture-secret") {
		t.Fatalf("malformed destination exposed raw address or was not refused: %v", err)
	}
}

func TestBrowserTaskPinDialAppliesTargetGate(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	on := true
	task, err := m.CreateTaskWithOptions("browser target gate", "goal", db.TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) })
	task.targetGate.Store(true)
	dial := m.browserTaskPinDial(task.ID)
	open := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("unexpected dial")
	}
	_, err = dial(context.Background(), "tcp", "93.184.216.34:80", open)
	if err == nil || !strings.Contains(err.Error(), intercept.TargetApprovalPending) {
		t.Fatalf("gated browser target err = %v, want %s", err, intercept.TargetApprovalPending)
	}
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	browserLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
		t.Error("unapproved browser name reached DNS")
		return nil, errors.New("unexpected lookup")
	}
	m.interceptor.SetResolver(browserFixtureResolver{})
	const address = "candidate.example.test:443"
	_, err = dial(t.Context(), "tcp", address, open)
	if code, _ := intercept.IsTargetBlocked(err); code != intercept.TargetApprovalPending {
		t.Fatalf("unapproved name: got %v, want pending approval before DNS", err)
	}
	var pending int
	err = m.pg.QueryRow(`SELECT count(*) FROM intercept_pending WHERE task_id=$1 AND status='pending' AND target_key=$2`, task.ID, address).Scan(&pending)
	if err != nil || pending != 1 {
		t.Fatalf("pending approvals for browser name: %d, %v", pending, err)
	}

	// A gateway alias is not a candidate for operator approval, including
	// on a port other than the one the gateway normally uses.
	t.Setenv("ARTEX_LLM_BASE_URL", "https://gateway.example.test")
	browserLookupNetIP = func(_ context.Context, name string) ([]netip.Addr, error) {
		if name != "gateway.example.test." {
			t.Errorf("unexpected lookup %q", name)
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.35")}, nil
	}
	const reserved = "93.184.216.35:8443"
	_, err = dial(t.Context(), "tcp", reserved, func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("reserved address reached the socket")
		return nil, nil
	})
	code, _ := intercept.IsTargetBlocked(err)
	err = m.pg.QueryRow(`SELECT count(*) FROM intercept_pending WHERE task_id=$1 AND status='pending' AND target_key=$2`, task.ID, reserved).Scan(&pending)
	if err != nil || pending != 0 || code != intercept.TargetNonPublic {
		t.Fatalf("reserved gateway: code=%s pending=%d err=%v", code, pending, err)
	}
}

func waitTrafficProxy(t *testing.T, tr *traffic.Traffic) {
	t.Helper()
	u, err := url.Parse(tr.ProxyAddr())
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, derr := net.DialTimeout("tcp", u.Host, 100*time.Millisecond)
		if derr == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("recording proxy did not start on %s", u.Host)
}

func startBrowserTestRecorder(t *testing.T) *traffic.Traffic {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxyAddr := ln.Addr().String()
	_ = ln.Close()
	tr, err := traffic.Open(filepath.Join(t.TempDir(), "traffic"), proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- tr.Start() }()
	t.Cleanup(func() {
		_ = tr.Close()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("recording proxy did not stop")
		}
	})
	waitTrafficProxy(t, tr)
	return tr
}

// Exercise the real client-to-proxy path with an isolated listener. Only the
// test opener maps the public-shaped answer to the fixture; the policy sees
// the same hostname and addresses a production request would present.
func TestBrowserProxyRefusesChangedDestinationBeforeConnect(t *testing.T) {
	t.Setenv("ARTEX_LLM_BASE_URL", "")
	t.Setenv("LLM_BASE_URL", "")
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	var rebound atomic.Bool
	browserLookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host != "browser.example.test." {
			return nil, errors.New("unexpected fixture hostname")
		}
		if rebound.Load() {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	var accepted atomic.Int32
	dst := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	dst.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			accepted.Add(1)
		}
	}
	dst.Start()
	t.Cleanup(dst.Close)
	_, port, err := net.SplitHostPort(dst.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	tr := startBrowserTestRecorder(t)
	pn, _ := strconv.Atoi(port)
	m := browserFixtureManager(t, db.TargetExemption{Host: "browser.example.test", Port: pn})
	pin := m.browserTaskPinDial("42")
	bp, err := traffic.StartBrowserProxy(traffic.BrowserProxyConfig{
		Traffic: tr, TaskID: "42",
		Dial: func(ctx context.Context, network, target string, _ traffic.DialFunc) (net.Conn, error) {
			return pin(ctx, network, target, func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, dst.Listener.Addr().String())
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bp.Close() })
	proxyURL, err := url.Parse(bp.AuthURL())
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true,
	}}
	rawURL := "http://browser.example.test:" + port + "/test-browser-policy"
	get := func(raw string) (int, string) {
		t.Helper()
		resp, err := client.Get(raw)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}
	if got, body := get(rawURL); got != http.StatusOK || body != "ok" || accepted.Load() != 1 {
		t.Fatalf("allowed fixture: status=%d body=%q accepted=%d", got, body, accepted.Load())
	}
	rebound.Store(true)
	for _, raw := range []string{rawURL, dst.URL + "/test-browser-policy"} {
		if got, body := get(raw); got != http.StatusBadGateway {
			t.Errorf("denied fixture: status=%d body=%q, want refused upstream connection", got, body)
		}
	}
	if got := accepted.Load(); got != 1 {
		t.Fatalf("denied destinations changed listener's accepted connections: got %d, want 1", got)
	}
}

func TestScopedFindingRecorderSeesBrowserProxyTraffic(t *testing.T) {
	tr := startBrowserTestRecorder(t)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "browser-ok")
	}))
	defer target.Close()

	bp, err := traffic.StartBrowserProxy(traffic.BrowserProxyConfig{
		Traffic: tr, TaskID: "42",
		Dial: func(ctx context.Context, network, target string, open traffic.DialFunc) (net.Conn, error) {
			return open(ctx, network, target)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer bp.Close()
	proxyURL, err := url.Parse(bp.AuthURL())
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	resp, err := client.Get(target.URL + "/spa/api/items")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("browser proxy target status = %d", resp.StatusCode)
	}
	var id string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		err = tr.DB().QueryRow(`SELECT id FROM exchanges WHERE task_id='42' AND url LIKE ? ORDER BY ts DESC LIMIT 1`, "%/spa/api/items").Scan(&id)
		if err == nil && id != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || id == "" {
		t.Fatalf("browser exchange not recorded for task 42: id=%q err=%v", id, err)
	}
	rec := scopedFindingRecorder{Store: evidence.New(nil, tr, filepath.Join(t.TempDir(), "evidence"))}
	scope, found, err := rec.TrafficScopeForTask(context.Background(), 42, id)
	if err != nil || !found {
		t.Fatalf("TrafficScopeForTask(42) = (%+v, %v, %v), want found", scope, found, err)
	}
	if scope.Method != "GET" || scope.Status != 200 || scope.Host != "127.0.0.1" || !strings.Contains(scope.RouteTemplate, "/spa/api/items") {
		t.Fatalf("unexpected browser VerifiedScope: %+v", scope)
	}
	if _, foundOther, err := rec.TrafficScopeForTask(context.Background(), 43, id); err != nil || foundOther {
		t.Fatalf("foreign task lookup = (found=%v err=%v), want not found", foundOther, err)
	}
}

func TestBrowserRequiresApprovalBeforeLookup(t *testing.T) {
	t.Setenv("ARTEX_LLM_BASE_URL", "")
	t.Setenv("LLM_BASE_URL", "")
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	m := browserFixtureManager(t, db.TargetExemption{Host: "allowed.example.test", Port: 443})
	var lookups, attempts int
	browserLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	open := func(context.Context, string, string) (net.Conn, error) {
		attempts++
		return nil, errors.New("unexpected connection")
	}
	_, err := m.browserTaskPinDial("42")(t.Context(), "tcp", "other.example.test:443", open)
	if err == nil || attempts != 0 || lookups != 0 {
		t.Fatalf("unapproved browser destination: DNS=%d dials=%d err=%v", lookups, attempts, err)
	}
}
