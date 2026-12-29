package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

func TestSandboxGateUnavailableReason(t *testing.T) {
	dialer := newTestDialer()
	ctx := webFetchScopeWithoutApprovals(t.Context(), dialer)
	ctx = WithSandboxRunInfo(ctx, SandboxRunInfo{TaskID: "7", ScopeCIDRs: []string{webFetchPublicIP + "/32"}})
	p := SandboxEgressPolicy(ctx)
	p.Dialer = dialer.dial
	_, _, err := p.DialPinned(ctx, webFetchPublicIP, 443, "https")
	if !errors.Is(err, sandbox.ErrEgressDenied) || !errors.Is(err, sandbox.ErrGateUnavailable) || len(dialer.calls()) != 0 {
		t.Fatalf("missing approval store: error=%v, dial attempts=%v", err, dialer.calls())
	}
}

func TestSandboxIdentityDeniesReservedAnswerBeforePin(t *testing.T) {
	const host = "sandbox-alias.example.test"
	dialer := newTestDialer()
	ctx := webFetchScopeWithoutApprovals(t.Context(), dialer)
	scope, _ := intercept.TargetScopeFromContext(ctx)
	scope.Interceptor.SetDerivedExemptions(func() []string {
		return []string{"https://" + webFetchAlternateIP + ":8443"}
	})
	ctx = WithSandboxRunInfo(ctx, SandboxRunInfo{
		TaskID:       scope.TaskID,
		ScopeDomains: []string{host},
		ResolveScope: func() ([]string, []string) { return []string{host}, nil },
	})
	policy := SandboxEgressPolicy(ctx)
	policy.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(webFetchPublicIP), netip.MustParseAddr(webFetchAlternateIP)}, nil
	}
	dial := SandboxScopeDialContext("test", policy, dialer.dial)
	_, err := dial(ctx, "tcp", host+":8443")
	if !errors.Is(err, sandbox.ErrEgressDenied) || len(dialer.calls()) != 0 {
		t.Fatalf("reserved answer: error=%v, dial attempts=%v", err, dialer.calls())
	}
	// The same answer set on an unreserved port reaches only the fake dialer.
	_, _ = dial(ctx, "tcp", host+":8444")
	if calls := dialer.calls(); len(calls) != 1 || calls[0] != webFetchPublicIP+":8444" {
		t.Fatalf("control: dial attempts=%v", calls)
	}
}

func TestSandboxIdentityWorkerReceivesOnlyServiceSockets(t *testing.T) {
	runner := &denyCaptureRunner{}
	prev := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	t.Cleanup(func() { SetSandboxExecutor(prev) })
	ctx := webFetchScopeWithoutApprovals(t.Context(), newTestDialer())
	scope, _ := intercept.TargetScopeFromContext(ctx)
	ctx = WithSandboxRunInfo(ctx, SandboxRunInfo{TaskID: scope.TaskID, ScopeDomains: []string{"example.test"}})
	run := func() error {
		_, err := ExecInSandbox(ctx, []string{"true"}, "", 1000, nil)
		return err
	}
	scope.Interceptor.SetDerivedExemptions(func() []string {
		return []string{"https://user:SECRET@service.example.test:8443/path?token=SECRET"}
	})
	if err := run(); err != nil {
		t.Fatal(err)
	}
	req := runner.req
	if strings.Contains(fmt.Sprint(req.DenyRules), "SECRET") {
		t.Fatal("service credentials reached the worker policy")
	}
	if err := sandbox.ValidateExecRequest(&req); err != nil {
		t.Fatal(err)
	}
	policy, err := sandbox.NewEgressPolicy(scope.TaskID, req.ScopeDomains, req.ScopeCIDRs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := policy.SetDeny(req.DenyRules); err != nil {
		t.Fatal(err)
	}
	serviceIP := webFetchAlternateIP
	policy.Resolver = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "service.example.test" {
			if serviceIP == "" {
				return nil, errors.New("SECRET")
			}
			return []netip.Addr{netip.MustParseAddr(serviceIP)}, nil
		}
		return []netip.Addr{netip.MustParseAddr(webFetchPublicIP)}, nil
	}
	check := func(port int) error {
		_, err := policy.Check(ctx, "alias.example.test", port, "https")
		return err
	}
	if err := check(8443); err != nil {
		t.Fatal(err)
	}
	for _, serviceIP = range []string{webFetchPublicIP, ""} {
		if err := check(8443); !errors.Is(err, sandbox.ErrEgressDenied) || strings.Contains(err.Error(), "SECRET") {
			t.Error("worker did not refuse a service alias or unavailable service DNS")
		}
		if err := check(8444); err != nil {
			t.Errorf("unrelated port: %v", err)
		}
	}
	runner.req = sandbox.ExecRequest{}
	scope.Interceptor.SetServiceEndpoints(nil)
	if err := run(); err == nil || runner.req.Argv != nil {
		t.Fatal("network-enabled request dispatched without service inventory")
	}
}

// The tests below cover the review points raised on the hostname-pin fix
// above: an unapproved host, a stale sandbox identity rebinding onto a
// different address, a literal IP in scope, PinnedDialerDirect (used by a
// custom tool's own proxy hop), a name-only-approved pin, and an asset block
// rule matched by IP. Each proves one property the fix must hold, beyond the
// single happy path TestSandboxedWebFetchHonorsHostnamePin already covers.

// Use the same pretend public identity in the authoritative pin lookup and
// sandbox lookup. Only the exact pinned socket is mapped to the fixture.
func sandboxedWebFetchHost(t *testing.T, d *db.DB, taskID string, srv *httptest.Server) (context.Context, intercept.TargetScope, string, *testDialer) {
	t.Helper()
	const host = "webfetch-target.test"
	scope, resolver, dialer := dialFixture(t, d, taskID)
	public := routedHTTPURL(t, srv, webFetchPublicIP, dialer)
	resolver.set(host, webFetchPublicIP)
	ctx := intercept.WithTargetScope(t.Context(), scope)
	ctx = WithSandboxRunInfo(ctx, SandboxRunInfo{
		TaskID:       taskID,
		ScopeDomains: []string{host},
	})
	ctx = sandbox.WithResolver(ctx, offlineResolver(map[string]string{host: webFetchPublicIP}))
	return ctx, scope, strings.Replace(public, webFetchPublicIP, host, 1), dialer
}

// TestSandboxedWebFetchUnapprovedHostBlocked proves the sandbox identity fix
// never substitutes for an operator's approval: a hostname the sandbox
// egress policy happily resolves and validates (it is in scope) still needs
// its own pin, exactly as before the fix. Without this, conflating "address
// is in scope" with "an operator approved this host" would be a serious
// regression of the gate itself.
func TestSandboxedWebFetchUnapprovedHostBlocked(t *testing.T) {
	requireSandboxForTest(t)
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("SHOULD_NOT_BE_REACHED")) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)

	on := true
	task, err := d.CreateTaskWithOptions("unapproved host probe", "prove a hostname the gate never approved stays blocked under ARTEX_SANDBOX=required even though the sandbox resolved and validated its address", db.TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	taskID := fmt.Sprint(task.ID)
	ctx, _, target, dialer := sandboxedWebFetchHost(t, d, taskID, srv)
	// Deliberately no pinTarget call: nothing has approved this hostname.

	body, isErr := callWebFetch(t, ctx, "", target+"/ok")
	if !isErr || !strings.Contains(body, intercept.TargetApprovalPending) {
		t.Fatalf("sandboxed WebFetch to an unapproved hostname: isError=%v body=%q, want %s", isErr, body, intercept.TargetApprovalPending)
	}
	if got := dialer.calls(); len(got) > 0 {
		t.Fatalf("unapproved hostname reached the socket opener: %v", got)
	}
}

// TestSandboxIdentityDoesNotLeakToMismatchedAddress proves a sandbox identity
// recorded in ctx for one address never covers a dial to a different one. A
// context can carry a stale identity across more than one dial (a redirect
// hop, a proxy substituting its own target): sandboxIdentityFor must reject
// it the moment the address it is asked about stops being the exact one
// WithSandboxIdentity validated, falling back to that address's own,
// ordinary (here unapproved) handling.
func TestSandboxIdentityDoesNotLeakToMismatchedAddress(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	expID, err := d.CreateExploration("sandbox identity mismatch probe", "a stale sandbox identity must never cover a different, unrelated address")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, expID) })
	taskID := fmt.Sprint(expID)
	scope, _, dialer := dialFixture(t, d, taskID)

	ctx := intercept.WithTargetScope(t.Context(), scope)
	// A validated identity recorded for one address, as the sandbox dialer
	// does after resolving and checking a hostname.
	ctx = intercept.WithSandboxIdentity(ctx, "approved.example", netip.MustParseAddr(webFetchPublicIP))

	dial := intercept.PinnedDialer("test", true)
	// A different address on the same context: this identity was never
	// recorded for it, and nothing else approves it.
	if _, err := dial(ctx, "tcp", webFetchAlternateIP+":80"); err == nil || !strings.Contains(err.Error(), intercept.TargetApprovalPending) {
		t.Fatalf("dial to an address the sandbox identity was not recorded for: err=%v, want %s (the identity must not leak to it)", err, intercept.TargetApprovalPending)
	}
	if got := dialer.calls(); len(got) != 0 {
		t.Errorf("unapproved address reached dialer: %v", got)
	}
}

// TestSandboxedWebFetchHonorsLiteralIPGrant proves a literal IP dialed
// directly (no hostname involved at all) keeps its TargetIP kind under the
// sandbox identity fix, so an operator-approved IP/CIDR grant still covers
// it. Before the literal-IP check was added, WithSandboxIdentity's host
// (from net.SplitHostPort, here itself a literal IP) forced every sandboxed
// target to TargetDomain unconditionally, which would have stopped this
// grant from ever matching again (scopeGrantCover only matches a "domain"
// grant against a TargetDomain host, and a "cidr" grant against a
// TargetIP/TargetCIDR host).
func TestSandboxedWebFetchHonorsLiteralIPGrant(t *testing.T) {
	requireSandboxForTest(t)
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("LITERAL_IP_OK")) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)

	on := true
	task, err := d.CreateTaskWithOptions("literal ip probe", "prove a literal IP target keeps its IP kind under the sandbox identity fix, so an IP/CIDR grant still covers it", db.TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })

	cidr := webFetchPublicIP + "/32"
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, net, source, approved_by_operator) VALUES ($1, 'ip', $2, 'manual', true)`, task.ID, cidr); err != nil {
		t.Fatalf("insert task_scope grant: %v", err)
	}

	taskID := fmt.Sprint(task.ID)
	scope, _, dialer := dialFixture(t, d, taskID)
	target := routedHTTPURL(t, srv, webFetchPublicIP, dialer)
	ctx := intercept.WithTargetScope(t.Context(), scope)
	ctx = WithSandboxRunInfo(ctx, SandboxRunInfo{TaskID: taskID, ScopeCIDRs: []string{cidr}})
	// No resolver override: the dialed host is already a literal IP.
	body, isErr := callWebFetch(t, ctx, "", target+"/ok")
	if isErr || !strings.Contains(body, "LITERAL_IP_OK") {
		t.Fatalf("sandboxed WebFetch to a literal-IP target covered by an IP/CIDR grant: isError=%v body=%q, want the grant to be honored", isErr, body)
	}
}

// TestSandboxIdentityThroughDirectHopDialer proves the sandbox identity
// composes correctly with PinnedDialerDirect, the dialer a custom HTTP
// tool's own proxy hop uses (server/customtool.go), which wraps the context
// with WithDirectHop before handing it to PinnedDialer. Nesting that wrapper
// over a context that already carries a sandbox identity must not disturb
// the identity: the hostname pin below must still be found.
func TestSandboxIdentityThroughDirectHopDialer(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("DIRECT_HOP_OK")) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)

	on := true
	task, err := d.CreateTaskWithOptions("direct hop probe", "PinnedDialerDirect must still honor a sandbox hostname identity", db.TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	taskID := fmt.Sprint(task.ID)
	ctx, scope, target, _ := sandboxedWebFetchHost(t, d, taskID, srv)
	pinTarget(t, d, scope, target+"/ok")
	_, srvPort, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx = intercept.WithSandboxIdentity(ctx, "webfetch-target.test", netip.MustParseAddr(webFetchPublicIP))
	conn, err := intercept.PinnedDialerDirect("test")(ctx, "tcp", net.JoinHostPort(webFetchPublicIP, srvPort))
	if err != nil {
		t.Fatalf("direct-hop dial of a hostname-pinned, sandbox-identified address: %v", err)
	}
	_ = conn.Close()
}

// TestSandboxIdentityHonorsNameOnlyApprovedPin proves a pin approved while
// this tool's own traffic was detected as going through a proxy (granted
// name-only, as a custom tool with its own proxy is) is still honored later,
// when the sandbox dials the same target directly: the addresses resolved
// and recorded at approval time still cover the sandbox-resolved address.
func TestSandboxIdentityHonorsNameOnlyApprovedPin(t *testing.T) {
	requireSandboxForTest(t)
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("NAME_ONLY_OK")) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)

	on := true
	task, err := d.CreateTaskWithOptions("name-only pin probe", "prove a name-only-approved pin is honored by the later, direct sandboxed dial", db.TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	taskID := fmt.Sprint(task.ID)
	ctx, scope, target, _ := sandboxedWebFetchHost(t, d, taskID, srv)
	// Approve while this tool's traffic is reported as proxied: the pin is
	// granted name-only, exactly as for a custom tool with its own proxy.
	scope.Interceptor.SetToolProxyCheck(func(string) bool { return true })
	pinTarget(t, d, scope, target+"/ok")
	scope.Interceptor.SetToolProxyCheck(nil)

	body, isErr := callWebFetch(t, ctx, "", target+"/ok")
	if isErr || !strings.Contains(body, "NAME_ONLY_OK") {
		t.Fatalf("sandboxed WebFetch honoring a name-only-approved pin: isError=%v body=%q", isErr, body)
	}
}

// TestSandboxedWebFetchBlockRuleAppliesDespiteDomainOverride proves an
// exact-IP asset block rule still catches a sandboxed dial once the sandbox
// identity fix has promoted its target to a domain kind: resolve() still
// fills ct.ips from the preresolved address regardless of Kind, and
// blockRule still matches a TargetDomain target's ips, so the rule is not
// silently bypassed by the Kind override.
func TestSandboxedWebFetchBlockRuleAppliesDespiteDomainOverride(t *testing.T) {
	requireSandboxForTest(t)
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("SHOULD_BE_BLOCKED")) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)

	on := true
	task, err := d.CreateTaskWithOptions("domain+ip block rule probe", "prove an exact-IP asset block rule still catches a sandboxed dial once its target has been promoted to a domain kind", db.TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	taskID := fmt.Sprint(task.ID)
	ctx, scope, target, dialer := sandboxedWebFetchHost(t, d, taskID, srv)
	pinTarget(t, d, scope, target+"/ok") // approve before creating the rule

	rule, err := d.CreateAssetInterceptRule("exact_ip", webFetchPublicIP, "block server ip", true)
	if err != nil {
		t.Fatalf("create block rule: %v", err)
	}
	t.Cleanup(func() { _ = d.DeleteAssetInterceptRule(rule.ID) })

	body, isErr := callWebFetch(t, ctx, "", target+"/ok")
	if !isErr || !strings.Contains(body, intercept.TargetRuleBlocked) {
		t.Fatalf("sandboxed WebFetch to a pinned hostname whose resolved IP is now rule-blocked: isError=%v body=%q, want %s", isErr, body, intercept.TargetRuleBlocked)
	}
	if got := dialer.calls(); len(got) > 0 {
		t.Fatalf("blocked hostname reached the socket opener: %v", got)
	}
}

// TestSandboxedWebFetchHonorsHostnamePin is a regression test for the sandbox
// dialer conflating "what address do we dial" with "what identity does the
// target gate check". Before the fix, ARTEX_SANDBOX=required mode resolved
// the target hostname and handed PinnedDialer the resolved IP instead of the
// hostname: an operator approval granted for the hostname (exactly how an
// approval is granted today, by hostname) could never match a pin check that
// only ever saw a literal IP, so a previously-approved, gated WebFetch call
// failed under sandbox mode even though the identical call succeeds with the
// sandbox off.
func TestSandboxedWebFetchHonorsHostnamePin(t *testing.T) {
	requireSandboxForTest(t)
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("SANDBOXED_PIN_OK")) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)

	on := true
	task, err := d.CreateTaskWithOptions("sandboxed pin probe", "prove a hostname pin is honored under ARTEX_SANDBOX=required", db.TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	taskID := fmt.Sprint(task.ID)
	ctx, scope, target, dialer := sandboxedWebFetchHost(t, d, taskID, srv)
	pinTarget(t, d, scope, target+"/ok") // approve as the decide API does

	body, isErr := callWebFetch(t, ctx, "", target+"/ok")
	if isErr || !strings.Contains(body, "SANDBOXED_PIN_OK") {
		t.Fatalf("sandboxed WebFetch to a hostname-approved target: isError=%v body=%q, want the pin to be honored", isErr, body)
	}

	// The preferred IP still matches, but an additional public DNS answer
	// absent from the pin must stop the connection before the socket opener.
	scope.Enabled = func() bool { return false }
	ctx = intercept.WithTargetScope(ctx, scope)
	ctx = sandbox.WithResolver(ctx, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(webFetchPublicIP), netip.MustParseAddr(webFetchAlternateIP)}, nil
	})
	body, isErr = callWebFetch(t, ctx, "", target+"/second")
	if !isErr || !strings.Contains(body, "TARGET_NOT_APPROVED") {
		t.Fatalf("sandboxed WebFetch with additional unapproved answer: isError=%v body=%q", isErr, body)
	}
	if calls := dialer.calls(); len(calls) != 1 {
		t.Fatalf("expected only the approved control to reach the socket opener, got %v", calls)
	}
}
