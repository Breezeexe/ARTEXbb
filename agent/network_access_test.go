package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/sandbox"
)

type networkScopeRecorder struct {
	rows []db.TaskScope
	err  error
}

func TestNetworkAccessDeniedDoesNotCreateApprovalRequest(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	rules := []db.AssetInterceptRule{{Enabled: true, Kind: "exact_domain", Pattern: "blocked.test"}}
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", ScopeDomains: []string{"blocked.test"}, NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return rules, nil }})
	store := &networkScopeRecorder{}
	for _, host := range []string{"blocked.test", "BLOCKED.TEST."} {
		in, _ := json.Marshal(map[string]string{"host": host, "reason": "operator task"})
		result, err := declareNetworkAccess(ctx, 7, store, in)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"status":"denied"`) {
			t.Fatalf("%s: %v %s", host, err, result.Flatten())
		}
	}
	if len(store.rows) != 0 {
		t.Fatal("blocked destination created an approval request")
	}
	// An operator policy change, not a repeated declaration, permits access.
	rules = nil
	result, err := declareNetworkAccess(ctx, 7, store, []byte(`{"host":"blocked.test","reason":"operator task"}`))
	if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"status":"in_scope"`) || len(store.rows) != 0 {
		t.Fatalf("updated policy: %v %s", err, result.Flatten())
	}
}

func (s *networkScopeRecorder) AddAgentScope(id int64, kind, value, reason, source string) (db.TaskScope, error) {
	r := db.TaskScope{TaskID: id, Kind: kind, Domain: value, Reason: reason, Source: source}
	s.rows = append(s.rows, r)
	return r, s.err
}

func TestNetworkAccessIntentAndAuthority(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	approved := []string{"example.test"}
	var refreshErr error
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil }, RefreshScope: func(context.Context) ([]string, []string, error) {
		return approved, []string{"93.184.215.0/24"}, refreshErr
	}})
	store := &networkScopeRecorder{}
	for _, host := range []string{"example.test", "api.example.test", "93.184.215.7"} {
		input, _ := json.Marshal(map[string]string{"host": host, "reason": "operator task"})
		result, err := declareNetworkAccess(ctx, 7, store, input)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"status":"in_scope"`) {
			t.Fatalf("%s: %+v %v", host, result, err)
		}
	}
	if len(store.rows) != 0 {
		t.Fatal("already-approved intent changed scope")
	}
	input := []byte(`{"host":"other.test","reason":"operator task"}`)
	result, _ := declareNetworkAccess(ctx, 7, store, input)
	if result.IsError || !strings.Contains(result.Flatten(), `"status":"approval_pending"`) || !strings.Contains(result.Flatten(), "do not retry") {
		t.Fatal(result.Flatten())
	}
	if len(store.rows) != 1 || store.rows[0].ApprovedByOperator || store.rows[0].TaskID != 7 {
		t.Fatalf("bad request: %+v", store.rows)
	}
	// Only a trusted policy update can change the next result.
	approved = append(approved, "other.test")
	result, _ = declareNetworkAccess(ctx, 7, store, input)
	if result.IsError || !strings.Contains(result.Flatten(), `"status":"in_scope"`) {
		t.Fatal(result.Flatten())
	}
	refreshErr = errors.New("store offline")
	result, _ = declareNetworkAccess(ctx, 7, store, input)
	if !result.IsError || !strings.Contains(result.Flatten(), "NETWORK_POLICY_UNAVAILABLE") {
		t.Fatal("used stale grant", result.Flatten())
	}
}

func TestNetworkAccessRejectsForgedIdentityAndBroadInputs(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil }})
	store := &networkScopeRecorder{}
	for _, in := range []string{
		fmt.Sprintf(`{"host":%q,"reason":"task"}`, strings.Repeat("a.", 127)+"a"),
		`{"host":".blocked.test","reason":"task"}`,
		`{"host":"evil.com?x=1","reason":"task"}`,
		`{"host":"evil.com#frag","reason":"task"}`,
		`{"host":"foo bar","reason":"task"}`,
		`{"host":"a..b.com","reason":"task"}`,
		`{"host":"foo:bar:baz","reason":"task"}`,
		`{"host":"example.com\n","reason":"task"}`,
		`{"host":"example.test","reason":"task","task_id":8}`,
		`{"host":"example.test","reason":"task","approved":true}`,
		`{"host":"https://example.test/a","reason":"task"}`,
		`{"host":"example.test:443","reason":"task"}`,
		`{"host":"*.example.test","reason":"task"}`,
		`{"host":"93.184.215.0/24","reason":"task"}`,
		`{"host":"example.test","reason":""}`,
		`{"host":"example.test","reason":"task"} {}`,
	} {
		res, _ := declareNetworkAccess(ctx, 7, store, []byte(in))
		if !res.IsError {
			t.Fatal("accepted", in, res.Flatten())
		}
	}
	res, _ := declareNetworkAccess(ctx, 8, store, []byte(`{"host":"example.test","reason":"task"}`))
	if !res.IsError || len(store.rows) != 0 {
		t.Fatal("cross-task request persisted")
	}
	res, _ = declareNetworkAccess(ctx, 7, nil, []byte(`{"host":"example.test","reason":"task"}`))
	if !res.IsError || strings.Contains(res.Flatten(), "approval_pending") {
		t.Fatal("fake pending approval")
	}
}

func TestNetworkAccessUnavailablePolicyDoesNotRequest(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	store := &networkScopeRecorder{}
	input := []byte(`{"host":"example.test","reason":"operator task"}`)
	for _, info := range []SandboxRunInfo{
		{TaskID: "7"},
		{TaskID: "7", ScopeDomains: []string{"example.test"}, NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, errors.New("offline") }},
	} {
		res, _ := declareNetworkAccess(WithSandboxRunInfo(t.Context(), info), 7, store, input)
		if !res.IsError || !strings.Contains(res.Flatten(), "NETWORK_POLICY_UNAVAILABLE") {
			t.Fatal(res.Flatten())
		}
	}
	SetSandboxExecutor(nil)
	res, _ := declareNetworkAccess(t.Context(), 7, store, input)
	if !res.IsError || len(store.rows) != 0 {
		t.Fatal("unavailable policy created request", res.Flatten())
	}
}

func TestNetworkScopeRefreshRebuildsDomainPolicy(t *testing.T) {
	domain := "old.example"
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", ScopeDomains: []string{domain}, RefreshScope: func(context.Context) ([]string, []string, error) {
		return []string{domain}, nil, nil
	}})
	addresses := []netip.Addr{netip.MustParseAddr("2606:4700::1111"), netip.MustParseAddr("1.1.1.1")}
	ctx = sandbox.WithResolver(ctx, func(context.Context, string) ([]netip.Addr, error) { return addresses, nil })
	policy := SandboxEgressPolicy(ctx)
	for _, current := range []string{"old.example", "new.example"} {
		domain = current // Same-sized domain list must still invalidate the old cache.
		host := "sub." + current
		if ip, err := policy.ResolveAndCheck(ctx, host); err != nil || ip.String() != "1.1.1.1" {
			t.Fatalf("refreshed dual-stack scope: %v, %v", ip, err)
		}
		if err := policy.CheckURL(ctx, "https://"+host); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := policy.ResolveAndCheck(ctx, "sub.old.example"); err == nil {
		t.Fatal("dial retained revoked domain")
	}
	if err := policy.CheckURL(ctx, "https://sub.old.example"); err == nil {
		t.Fatal("URL retained revoked domain")
	}
	addresses = addresses[:1]
	if ip, err := policy.ResolveAndCheck(ctx, "new.example"); err != nil || ip != addresses[0] {
		t.Fatalf("refreshed IPv6-only scope: %v, %v", ip, err)
	}
	addresses = append(addresses, netip.MustParseAddr("169.254.169.254"))
	if err := policy.CheckURL(ctx, "https://new.example"); err == nil {
		t.Fatal("refreshed URL allowed a metadata DNS answer")
	}
}

// Upstream retests use ResolveScope; task contexts can carry both callbacks.
// Neither path may lose refreshes or fall back after a checked refresh fails.
func TestNetworkScopeRefreshKeepsUpstreamResolver(t *testing.T) {
	for _, checked := range []bool{false, true} {
		t.Run(fmt.Sprint(checked), func(t *testing.T) {
			cidrs := []string{"93.184.215.7"}
			var readErr error
			info := SandboxRunInfo{TaskID: "7", ScopeCIDRs: []string{"93.184.215.8"}, ResolveScope: func() ([]string, []string) { return nil, cidrs }}
			if checked {
				info.RefreshScope = func(context.Context) ([]string, []string, error) { return nil, cidrs, readErr }
			}
			ctx := WithSandboxRunInfo(t.Context(), info)
			policy := SandboxEgressPolicy(ctx)
			for _, current := range []string{"93.184.215.7", "93.184.215.9"} {
				cidrs = []string{current}
				fresh, err := CurrentSandboxRunInfo(ctx)
				if err != nil || len(fresh.ScopeCIDRs) != 1 || fresh.ScopeCIDRs[0] != current {
					t.Fatalf("refresh: %+v %v", fresh, err)
				}
				if _, err := policy.ResolveAndCheck(ctx, current); err != nil {
					t.Fatal(err)
				}
				if _, err := policy.ResolveAndCheck(ctx, "93.184.215.8"); err == nil {
					t.Fatal("used stale scope")
				}
			}
			if checked {
				readErr = errors.New("store unavailable")
				if _, ok := ResolveSandboxRunInfo(ctx); ok {
					t.Fatal("legacy wrapper hid refresh failure")
				}
				if _, err := policy.ResolveAndCheck(ctx, cidrs[0]); err == nil {
					t.Fatal("fell back to unchecked resolver")
				}
			}
		})
	}
}

func TestNetworkScopeReloadForDNSAndHardDenies(t *testing.T) {
	approved := []string{"old.example"}
	var refreshErr error
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", ScopeDomains: approved, RefreshScope: func(context.Context) ([]string, []string, error) {
		return approved, []string{"93.184.215.0/24"}, refreshErr
	}})
	policy := SandboxEgressPolicy(ctx)
	if !policy.AllowsDomain("old.example") {
		t.Fatal("initial approval missing")
	}
	approved = []string{"new.example"}
	if policy.AllowsDomain("old.example") || !policy.AllowsDomain("new.example") {
		t.Fatal("DNS authorization retained stale scope")
	}
	policy.Never = []netip.Prefix{netip.MustParsePrefix("93.184.215.1/32")}
	resolved := 0
	policy.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		resolved++
		return []netip.Addr{netip.MustParseAddr("93.184.215.1")}, nil
	}
	if _, err := policy.ResolveAndCheck(ctx, "new.example"); err == nil || resolved != 1 {
		t.Fatal("refresh dropped Resolver or Never")
	}
	refreshErr = errors.New("offline")
	if policy.AllowsDomain("new.example") {
		t.Fatal("failed refresh allowed DNS")
	}
}

func TestNetworkAccessNeverDeniedAndIDN(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", ScopeCIDRs: []string{"0.0.0.0/0", "::/0"}, NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil }})
	store := &networkScopeRecorder{}
	for _, host := range []string{"10.0.0.5", "service.internal", "db.svc.cluster.local", "127.0.0.1", "169.254.169.254", "100.100.100.200", "168.63.129.16", "::1", "fd00:ec2::254", "fd20:ce::254", "::ffff:169.254.169.254", "64:ff9b::a9fe:a9fe"} {
		in, _ := json.Marshal(map[string]string{"host": host, "reason": "task"})
		result, err := declareNetworkAccess(ctx, 7, store, in)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"status":"denied"`) {
			t.Fatalf("%s: %v %s", host, err, result.Flatten())
		}
	}
	// Single-label names are rejected even earlier, by input validation.
	if result, err := declareNetworkAccess(ctx, 7, store, json.RawMessage(`{"host":"localhost","reason":"task"}`)); err != nil || !result.IsError || !strings.Contains(result.Flatten(), "NETWORK_INVALID_INPUT") {
		t.Fatalf("localhost: %v %s", err, result.Flatten())
	}
	if len(store.rows) != 0 {
		t.Fatal("hard deny created an approval request")
	}
	for _, host := range []string{"bücher.test", "xn--bcher-kva.test"} {
		in, _ := json.Marshal(map[string]string{"host": host, "reason": "task"})
		result, err := declareNetworkAccess(ctx, 7, store, in)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"host":"xn--bcher-kva.test"`) {
			t.Fatalf("%s: %v %s", host, err, result.Flatten())
		}
	}
}
