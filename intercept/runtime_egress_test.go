package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/sandbox"
)

func TestRuntimeEgressDoesNotInterpretScriptData(t *testing.T) {
	g := newGate(t)
	ctx := WithRuntimeEgress(g.ctx())
	for _, command := range []string{
		`printf '%s' ready`,
		`printf '%s' 'https://nonexistent.test/path'`,
		"cat <<'EOF'\nhttps://example.test\n93.184.216.34\nEOF",
		`grep '93.184.216.34' logfile`,
		`curl "https://${DESTINATION}/"`,
	} {
		input, _ := json.Marshal(map[string]string{"command": command})
		requests, result := g.ic.CheckTargets(ctx, g.scope, "Bash", input)
		if result.Code != "" || len(requests) != 0 {
			t.Fatalf("script data gated: %s %+v %+v", command, requests, result)
		}
	}
	if result := GateRenderedCommand(ctx, "local_python", "print('https://unknown.test')"); result.Code != "" {
		t.Fatalf("rendered script data gated: %+v", result)
	}
	if g.res.total() != 0 {
		t.Fatal("script triggered DNS")
	}
	// Unmanaged remote tools and real native URLs retain their gate.
	for _, tool := range []string{"remote_tool", "WebFetch", "local_python"} {
		requests, result := g.ic.CheckTargets(ctx, g.scope, tool, []byte(`{"url":"https://unknown.test"}`))
		if result.Code != "" || len(requests) != 1 || requests[0].Reason != "no_pin" {
			t.Fatalf("unmanaged %s bypassed: %+v", tool, result)
		}
	}
}

func TestScriptCannotOptIntoRuntimeEgress(t *testing.T) {
	g := newGate(t)
	requests, result := g.ic.CheckTargets(t.Context(), g.scope, "Bash", []byte(`{"command":"echo https://unknown.test","runtime_egress":true}`))
	if result.Code != "" || len(requests) != 1 || requests[0].Reason != "no_pin" {
		t.Fatalf("model enabled bypass: %+v", result)
	}
}

func TestRuntimeEgressRetainsBlockRulesAndReadFailures(t *testing.T) {
	g := newGate(t)
	ctx := WithRuntimeEgress(g.ctx())
	input := []byte(`{"command":"echo https://app.example.com/admin"}`)
	for _, rule := range []db.AssetInterceptRule{
		{Enabled: true, Kind: "exact_domain", Pattern: "app.example.com"},
		{Enabled: true, Kind: "exact_url", Pattern: "https://app.example.com/admin"},
		{Enabled: true, Kind: "fuzzy_url", Pattern: "/admin"},
	} {
		g.store.rules = []db.AssetInterceptRule{rule}
		_, res := g.ic.CheckTargets(ctx, g.scope, "Bash", input)
		if res.Code != TargetRuleBlocked {
			t.Fatalf("lost rule %+v: %+v", rule, res)
		}
		if res := GateRenderedCommand(ctx, "local_python", "echo https://app.example.com/admin"); res.Code != TargetRuleBlocked {
			t.Fatalf("rendered command lost rule: %+v", res)
		}
	}
	g.store.rules = nil
	g.store.fail["BlockRules"] = errors.New("store offline")
	_, res := g.ic.CheckTargets(ctx, g.scope, "Bash", input)
	if res.Code != TargetGateUnavailable {
		t.Fatalf("read failure bypass: %+v", res)
	}
	if res := GateRenderedCommand(ctx, "local_python", "echo https://app.example.com/admin"); res.Code != TargetGateUnavailable {
		t.Fatal(res)
	}
	delete(g.store.fail, "BlockRules")
	if res := GateRenderedCommand(ctx, "local_python", "echo https://unknown.test"); res.Code != "" {
		t.Fatal(res)
	}
	// A newly enabled rule on the same context restores scanning immediately.
	g.store.rules = []db.AssetInterceptRule{{Enabled: true, Kind: "exact_domain", Pattern: "unknown.test"}}
	if res := GateRenderedCommand(ctx, "local_python", "echo https://unknown.test"); res.Code != TargetRuleBlocked {
		t.Fatal(res)
	}
}

func TestRuntimeEgressTaskAllowRulesAndReadFailures(t *testing.T) {
	g := newGate(t)
	ctx := WithRuntimeEgress(g.ctx())
	input := []byte(`{"command":"curl http://93.184.216.34/"}`)
	g.store.allows = []db.AssetInterceptRule{{Enabled: true, Action: "allow", Kind: "exact_ip", Pattern: "93.184.216.34"}}
	requests, res := g.ic.CheckTargets(ctx, g.scope, "Bash", input)
	if res.Code != "" || len(requests) != 1 || requests[0].Reason != "no_pin" {
		t.Fatalf("allow replaced a pin: %+v %+v", requests, res)
	}
	g.store.allows[0].Enabled = false
	requests, res = g.ic.CheckTargets(ctx, g.scope, "Bash", input)
	if res.Code != "" || len(requests) != 0 {
		t.Fatalf("disabled allow kept scan: %+v %+v", requests, res)
	}
	g.store.fail["TaskAllowRules"] = errors.New("store offline")
	_, res = g.ic.CheckTargets(ctx, g.scope, "Bash", input)
	if res.Code != TargetGateUnavailable {
		t.Fatal(res)
	}
	if res := GateRenderedCommand(ctx, "local_python", "print('http://93.184.216.34/')"); res.Code != TargetGateUnavailable {
		t.Fatal(res)
	}
}

func TestRuntimeEgressConversationUsesClassicScan(t *testing.T) {
	g := newGate(t)
	g.scope.TaskID, g.scope.ConversationID = "", 7
	ctx := WithRuntimeEgress(g.ctx())
	if requests, res := g.ic.CheckTargets(ctx, g.scope, "Bash", []byte(`{"command":"echo hi"}`)); res.Code != "" || len(requests) != 0 {
		t.Fatalf("local conversation command: %+v %+v", requests, res)
	}
	if res := GateRenderedCommand(ctx, "local_python", "print('hi')"); res.Code != "" {
		t.Fatal(res)
	}
	requests, res := g.ic.CheckTargets(ctx, g.scope, "Bash", []byte(`{"command":"curl http://93.184.216.34/"}`))
	if res.Code != "" || len(requests) != 1 || requests[0].Reason != "no_pin" {
		t.Fatalf("conversation skipped target scan: %+v %+v", requests, res)
	}
}

// A worker may use the proxy selected by the runner, but explicitly naming it
// as a target does not get the worker the same service privileges.
func TestRuntimeEgressRefusesOwnProxyName(t *testing.T) {
	g := newGate(t)
	commands := []struct {
		tool  string
		input string
	}{
		{"Bash", `{"command":"curl -x http://artex-egress-7:3128 https://app.example.com/"}`},
		{"Bash", `{"command":"ALL_PROXY=socks5h://ARTEX-EGRESS-7:1080 curl https://app.example.com/"}`},
		{"Bash", `{"command":"bash -c 'cat < /dev/null > /dev/tcp/artex-egress-7/3128'"}`},
		{"Bash", `{"command":"curl http://artex-egress-7:8080/"}`},
		{"Bash", `{"command":"curl -x http://artex-egress-8:3128 https://app.example.com/"}`},
		{"shell_open", `{"command":"curl -x http://artex-egress-7:3128 https://app.example.com/"}`},
		{"shell_send", `{"text":"ALL_PROXY=socks5h://artex-egress-7:1080 curl https://app.example.com/"}`},
		{"ExecuteExtraTool", `{"tool_name":"shell_open","params":{"command":"curl http://artex-egress-7:3128/"}}`},
		{"WebFetch", `{"url":"http://artex-egress-7:3128/"}`},
	}
	check := func(ctx context.Context, scope TargetScope) {
		t.Helper()
		for _, cmd := range commands {
			reqs, res := g.ic.CheckTargets(ctx, scope, cmd.tool, []byte(cmd.input))
			if res.Code != TargetNonPublic || len(reqs) != 0 {
				t.Errorf("%s %s: requests=%+v result=%+v, want final deny", cmd.tool, cmd.input, reqs, res)
			}
		}
		ctx = WithTargetScope(ctx, scope)
		if res := GateRenderedCommand(ctx, "probe", `curl -x http://artex-egress-7:3128 https://app.example.com/`); res.Code != TargetNonPublic {
			t.Errorf("rendered command = %+v, want final deny", res)
		}
	}
	sandboxed := WithRuntimeEgress(g.ctx())
	check(sandboxed, g.scope)
	g.store.rules = []db.AssetInterceptRule{{Enabled: true, Kind: "exact_domain", Pattern: "blocked.example"}}
	check(sandboxed, g.scope)
	check(g.ctx(), g.scope)
	check(WithDirectHop(sandboxed), g.scope)
	off := g.scope
	off.Enabled = func() bool { return false }
	check(sandboxed, off)

	g.store.rules = []db.AssetInterceptRule{{Enabled: true, Kind: "exact_domain", Pattern: "artex-egress-7"}}
	reqs, res := g.ic.CheckTargets(sandboxed, g.scope, "Bash", []byte(`{"command":"curl http://artex-egress-7:3128/"}`))
	if res.Code != TargetRuleBlocked || len(reqs) != 0 {
		t.Fatalf("block rule on proxy: requests=%+v result=%+v, want %s", reqs, res, TargetRuleBlocked)
	}
	if res := GateRenderedCommand(sandboxed, "probe", `curl http://artex-egress-7:3128/`); res.Code != TargetRuleBlocked {
		t.Fatalf("rendered command with block rule: %+v, want %s", res, TargetRuleBlocked)
	}
	if got := g.res.total(); got != 0 {
		t.Fatalf("denied proxy targets triggered %d DNS lookups, want zero", got)
	}
}

func TestParseADBEndpointsValidation(t *testing.T) {
	got := ParseADBEndpoints("192.168.1.50:5555, tcp:127.0.0.1:5037  tcp://[::1]:5555\nAndroid-Emu.Local:5555 192.168.1.50:5555")
	want := []string{"192.168.1.50:5555", "127.0.0.1:5037", "::1:5555", "android-emu.local:5555"}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseADBEndpoints = %v, want %v", got, want)
	}
	// Bare hosts without port, invalid ports, CIDRs, URLs with paths/userinfo,
	// metadata, link-local, unspecified, 0.0.0.0/8, and multicast are refused.
	for _, bad := range []string{
		"",
		"192.168.1.50",
		"android-emu.local",
		"192.168.1.50:0",
		"192.168.1.50:70000",
		"10.0.0.0/24",
		"10.0.0.0/24:5555",
		"http://192.168.1.50:5555/path",
		"user@192.168.1.50:5555",
		"169.254.169.254:5555",
		"[fd00:ec2::254]:5555",
		"100.100.100.200:5555",
		"[fe80::1]:5555",
		"0.0.0.0:5555",
		"0.1.2.3:5555",
		"[::]:5555",
		"224.0.0.1:5555",
		"[ff02::1]:5555",
		"*.example.com:5555",
	} {
		if got := ParseADBEndpoints(bad); len(got) != 0 {
			t.Errorf("ParseADBEndpoints(%q) = %v, want empty", bad, got)
		}
	}
}

func TestWorkerCommandRefusesConfiguredADBEndpoints(t *testing.T) {
	t.Setenv(ADBEndpointsEnv, "192.168.1.50:5555,tcp:127.0.0.1:5037")
	g := newGate(t)
	g.ic.SetWorkerCommandExemptions(ADBEndpointsFromEnv)
	sandboxed := WithRuntimeEgress(g.ctx())
	off := g.scope
	off.Enabled = func() bool { return false }
	cmd := `adb -s 192.168.1.50:5555 shell id`
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		scope TargetScope
	}{
		{"worker", g.ctx(), g.scope},
		{"runtime", sandboxed, g.scope},
		{"direct hop", WithDirectHop(g.ctx()), g.scope},
		{"interactive gate off", sandboxed, off},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, call := range []struct {
				tool  string
				input string
			}{
				{"Bash", `{"command":"` + cmd + `"}`},
				{"Bash", `{"command":"adb connect 192.168.1.50:5555"}`},
				{"Bash", `{"command":"ADB_SERVER_SOCKET=tcp:127.0.0.1:5037 adb devices"}`},
				{"Bash", `{"command":"adb -s 192.168.1.50:5555 shell curl https://app.example.com/"}`},
				{"Bash", `{"command":"adb -s 192.168.1.51:5555 shell id"}`},
				{"Bash", `{"command":"ping -c1 192.168.1.50"}`},
				{"shell_open", `{"command":"` + cmd + `"}`},
				{"shell_send", `{"text":"adb connect 192.168.1.50:5555\n"}`},
				{"ExecuteExtraTool", `{"tool_name":"shell_open","params":{"command":"` + cmd + `"}}`},
				{"WebFetch", `{"url":"http://192.168.1.50:5555/"}`},
				{"mcp__http__request", `{"url":"http://192.168.1.50:8080/"}`},
			} {
				reqs, res := g.ic.CheckTargets(tc.ctx, tc.scope, call.tool, []byte(call.input))
				if res.Code != TargetNonPublic || len(reqs) != 0 {
					t.Errorf("%s %s: requests=%+v result=%+v, want final deny", call.tool, call.input, reqs, res)
				}
			}
			ctx := WithTargetScope(tc.ctx, tc.scope)
			if res := GateRenderedCommand(ctx, "adb_probe", cmd); res.Code != TargetNonPublic {
				t.Errorf("rendered endpoint command: %+v, want final deny", res)
			}
			if res := GateRenderedURL(ctx, "probe", "http://192.168.1.50:5555/"); res.Code != TargetNonPublic {
				t.Errorf("rendered endpoint URL: %+v, want final deny", res)
			}
		})
	}

	// Neither trusted worker metadata nor user-supplied JSON may turn a
	// declared private destination into a platform service connection.
	ctx := WithWorkerCommandExemptions(g.ctx(), "10.0.2.15:5555")
	input := []byte(`{"command":"adb -s 10.0.2.15:5555 shell id","worker_exempt":["10.0.2.15:5555"]}`)
	for _, callCtx := range []context.Context{g.ctx(), ctx} {
		if reqs, res := g.ic.CheckTargets(callCtx, g.scope, "Bash", input); res.Code != TargetNonPublic || len(reqs) != 0 {
			t.Errorf("worker metadata changed result: requests=%+v result=%+v", reqs, res)
		}
	}

	for _, rule := range []db.AssetInterceptRule{
		{Enabled: true, Kind: "exact_ip", Pattern: "192.168.1.50"},
		{Enabled: true, Kind: "cidr", Pattern: "192.168.1.0/24"},
	} {
		g.store.rules = []db.AssetInterceptRule{rule}
		if reqs, res := g.ic.CheckTargets(sandboxed, g.scope, "Bash", []byte(`{"command":"`+cmd+`"}`)); res.Code != TargetRuleBlocked || len(reqs) != 0 {
			t.Errorf("block rule %+v bypassed: requests=%+v result=%+v", rule, reqs, res)
		}
		if res := GateRenderedCommand(sandboxed, "adb_probe", cmd); res.Code != TargetRuleBlocked {
			t.Errorf("rendered command bypassed block rule %+v: %+v", rule, res)
		}
	}
	g.store.rules = nil
	t.Setenv(ADBEndpointsEnv, "")
	if reqs, res := g.ic.CheckTargets(g.ctx(), g.scope, "Bash", []byte(`{"command":"`+cmd+`"}`)); res.Code != TargetNonPublic || len(reqs) != 0 {
		t.Fatalf("unconfigured ADB endpoint: requests=%+v result=%+v, want final deny", reqs, res)
	}
}

func TestIntentURLBlockRulesEnforced(t *testing.T) {
	g := newGate(t)
	for _, tc := range []struct {
		name string
		rule db.AssetInterceptRule
		cmd  string
	}{
		{
			name: "intent https exact_url block",
			rule: db.AssetInterceptRule{Enabled: true, Kind: "exact_url", Pattern: "https://evil.example/admin"},
			cmd:  `adb shell am start -d 'intent://evil.example/admin#Intent;scheme=https;end'`,
		},
		{
			name: "intent https fuzzy_url block",
			rule: db.AssetInterceptRule{Enabled: true, Kind: "fuzzy_url", Pattern: "/admin"},
			cmd:  `adb shell am start -d 'intent://evil.example/admin#Intent;scheme=https;end'`,
		},
		{
			name: "intent encoded fallback exact_url block",
			rule: db.AssetInterceptRule{Enabled: true, Kind: "exact_url", Pattern: "https://evil.example/admin"},
			cmd:  `adb shell am start -d 'intent://foo#Intent;scheme=myapp;S.browser_fallback_url=https%3A%2F%2Fevil.example%2Fadmin;end'`,
		},
		{
			name: "intent unencoded fallback exact_domain block",
			rule: db.AssetInterceptRule{Enabled: true, Kind: "exact_domain", Pattern: "evil.example"},
			cmd:  `adb shell am start -d 'intent://foo#Intent;scheme=myapp;S.browser_fallback_url=https://evil.example/login;end'`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g.store.rules = []db.AssetInterceptRule{tc.rule}
			input, _ := json.Marshal(map[string]string{"command": tc.cmd})
			if _, res := g.ic.CheckTargets(g.ctx(), g.scope, "Bash", input); res.Code != TargetRuleBlocked {
				t.Fatalf("CheckTargets = %+v, want %s", res, TargetRuleBlocked)
			}
		})
	}
}

// ownProxyAddrs stands in for the agent's record of the address the runner
// last reported for each task's proxy.
func ownProxyAddrs(addrs map[int64]string) func(int64) []string {
	return func(taskID int64) []string {
		if a, ok := addrs[taskID]; ok {
			return []string{a}
		}
		return nil
	}
}

func TestRuntimeEgressOwnProxyAddressRemainsDeniedAfterRestart(t *testing.T) {
	g := newGate(t)
	addrs := map[int64]string{7: "172.29.0.2", 8: "172.29.0.9"}
	lookup := ownProxyAddrs(addrs)
	sandboxed := WithOwnProxyHosts(WithRuntimeEgress(g.ctx()), lookup)
	check := func(ctx context.Context, tool, input string) {
		t.Helper()
		reqs, res := g.ic.CheckTargets(ctx, g.scope, tool, []byte(input))
		if res.Code != TargetNonPublic || len(reqs) != 0 {
			t.Errorf("%s %s: requests=%+v result=%+v, want final deny", tool, input, reqs, res)
		}
	}
	for _, ctx := range []context.Context{sandboxed, WithOwnProxyHosts(g.ctx(), lookup), WithDirectHop(sandboxed)} {
		check(ctx, "Bash", `{"command":"curl -x http://172.29.0.2:3128 https://app.example.com/"}`)
		check(ctx, "Bash", `{"command":"ALL_PROXY=socks5h://172.29.0.2 curl https://app.example.com/"}`)
		check(ctx, "shell_open", `{"command":"curl http://172.29.0.2:8080/"}`)
		check(ctx, "shell_send", `{"text":"ALL_PROXY=socks5h://172.29.0.2:1080 curl https://app.example.com/"}`)
		check(ctx, "ExecuteExtraTool", `{"tool_name":"shell_open","params":{"command":"curl http://172.29.0.2:3128/"}}`)
		check(ctx, "WebFetch", `{"url":"http://172.29.0.2:3128/"}`)
	}
	check(sandboxed, "Bash", `{"command":"curl -x http://172.29.0.9:3128 https://app.example.com/"}`)
	addrs[7] = "172.29.0.5"
	check(sandboxed, "Bash", `{"command":"curl http://172.29.0.2:3128/"}`)
	check(sandboxed, "Bash", `{"command":"curl http://172.29.0.5:3128/"}`)
	if res := GateRenderedCommand(sandboxed, "probe", `bash -c 'cat </dev/null >/dev/tcp/172.29.0.5/3128'`); res.Code != TargetNonPublic {
		t.Fatalf("rendered command naming new proxy address: %+v, want final deny", res)
	}

	g.store.rules = []db.AssetInterceptRule{{Enabled: true, Kind: "exact_ip", Pattern: "172.29.0.5"}}
	if reqs, res := g.ic.CheckTargets(sandboxed, g.scope, "Bash", []byte(`{"command":"curl http://172.29.0.5:3128/"}`)); res.Code != TargetRuleBlocked || len(reqs) != 0 {
		t.Fatalf("block rule on proxy address: requests=%+v result=%+v, want %s", reqs, res, TargetRuleBlocked)
	}
}

func TestRuntimeEgressPanelDialNeverOpensServiceApproval(t *testing.T) {
	t.Setenv(ADBEndpointsEnv, "192.168.1.50:5555")
	d := targetTestDB(t)
	ic, dns, rec := pgDialGate(t, d)
	ic.SetWorkerCommandExemptions(ADBEndpointsFromEnv)
	scope := taskScope(t, d, ic, time.Minute)
	ref, err := scope.ref()
	if err != nil {
		t.Fatal(err)
	}
	proxy := sandbox.ProxyName(scope.TaskID)
	dns.set(proxy, "172.29.0.2")
	ctx := WithOwnProxyHosts(WithRuntimeEgress(WithTargetScope(t.Context(), scope)), ownProxyAddrs(map[int64]string{ref.TaskID: "172.29.0.2"}))
	off := scope
	off.Enabled = func() bool { return false }

	for _, dialCtx := range []context.Context{ctx, WithTargetScope(ctx, off)} {
		for _, addr := range []string{proxy + ":3128", "172.29.0.2:3128", "192.168.1.50:5555"} {
			conn, err := PinnedDialer("WebFetch", true)(dialCtx, "tcp", addr)
			if conn != nil {
				_ = conn.Close()
				t.Errorf("service connection opened to %s", addr)
			}
			if code, ok := IsTargetBlocked(err); !ok || code != TargetNonPublic {
				t.Errorf("panel dial of %s: %v, want %s", addr, err, TargetNonPublic)
			}
		}
	}
	if got := rec.calls(); len(got) != 0 {
		t.Fatalf("services reached the dialer: %v", got)
	}
	if got := dns.total(); got != 0 {
		t.Fatalf("service targets triggered %d DNS lookups", got)
	}
	if open := openRows(t, d, scope); len(open) != 0 {
		t.Fatalf("%d open rows, want no approval for services", len(open))
	}
	if grants, err := d.TaskEgressGrants(ref.TaskID); err != nil || len(grants) != 0 {
		t.Fatalf("task_scope grants = %+v, %v; want none", grants, err)
	}
}
