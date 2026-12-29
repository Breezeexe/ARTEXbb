package server

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/internal/managementnet"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/artex/traffic"
)

// browserLookupNetIP resolves one browser target host to its addresses. It is a
// variable so tests can exercise a DNS answer that rebinds to a local address.
var browserLookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return []netip.Addr{ip.Unmap().WithZone("")}, nil
	}
	r := &net.Resolver{PreferGo: true, StrictErrors: true}
	return managementnet.LookupBothFamilies(ctx, r.LookupNetIP, host)
}

// browserResolveAllowedTarget resolves host once and refuses any answer that is
// loopback, unspecified, link-local, multicast, metadata or otherwise local.
// All validated addresses are returned so the connection can try them in order
// without resolving the hostname again (DNS rebinding cannot swap in a local
// address between this check and the upstream connect).
func browserResolveAllowedTarget(ctx context.Context, host string, gateways browserGatewaySet) ([]netip.Addr, error) {
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		// Browser destinations are absolute names. The panel resolver's
		// service search domains are not part of the task's destination.
		ips, err = browserLookupNetIP(ctx, strings.TrimSuffix(host, ".")+".")
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("cannot resolve %s", host)
		}
	}
	out := make([]netip.Addr, 0, len(ips))
	seen := make(map[netip.Addr]bool, len(ips))
	for _, ip := range ips {
		if managementnet.IsNonPublic(ip) || gateways.matchesAddr(ip) {
			return nil, fmt.Errorf("%s resolves to a local or platform address", host)
		}
		ip = ip.Unmap()
		if !seen[ip] {
			seen[ip] = true
			out = append(out, ip)
		}
	}
	return out, nil
}

// browserProxyForTask returns a browser proxy listener dedicated to one task,
// or nil when there is no task. A task may not fall back to an unchecked
// browser connection if its policy proxy is unavailable.
func (s *Server) browserProxyForTask(taskID string) (*traffic.BrowserProxy, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || taskID == "0" {
		return nil, nil
	}
	if s == nil || s.m == nil || s.m.traffic == nil || !s.m.TrafficEnabled() {
		return nil, fmt.Errorf("browser egress denied: task policy proxy unavailable")
	}
	if s.m.taskStopBlocked(taskID) {
		return nil, fmt.Errorf("browser egress denied: task stopped")
	}
	bp, err := traffic.StartBrowserProxy(traffic.BrowserProxyConfig{
		Traffic:     s.m.traffic,
		TaskID:      taskID,
		Dial:        s.m.browserTaskPinDial(taskID),
		NoiseFilter: s.m.browserTaskNoiseFilter(taskID),
		// Direct Chromium rejects userinfo in --proxy-server; it authenticates
		// by reaching this task-dedicated loopback listener on its bare URL.
		AllowUnauthenticated: true,
	})
	if err != nil {
		return nil, err
	}
	return bp, nil
}

func parseRetestTaskID(taskID string) (int64, bool) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(taskID), "retest-")
	if !ok || raw == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, false
	}
	return id, true
}

func (m *Manager) browserRetestDialContext(ctx context.Context, convID int64, taskID string) (srcTaskID string, scope intercept.TargetScope, err error) {
	if m == nil || m.pg == nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: task store unavailable")
	}
	retest, err := m.pg.FindingRetestForConversation(ctx, convID)
	if err != nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: load retest %s: %w", taskID, err)
	}
	if retest == nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: retest %s not found", taskID)
	}
	finding, err := m.pg.GetFinding(retest.FindingID)
	if err != nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: load retest finding: %w", err)
	}
	if finding == nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: retest finding not found")
	}
	conv, err := m.pg.GetConversation(convID)
	if err != nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: load retest conversation: %w", err)
	}
	if conv == nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: retest conversation not found")
	}
	if finding.TaskID != nil && *finding.TaskID > 0 {
		srcTaskID = strconv.FormatInt(*finding.TaskID, 10)
		if m.taskStopBlocked(srcTaskID) {
			return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: task stopped")
		}
	}
	gate := conv.TargetGate
	scope = intercept.TargetScope{
		ConversationID: convID,
		Enabled:        func() bool { return gate },
		Interceptor:    m.interceptor,
	}
	if srcTaskID != "" {
		scope.PolicyCheck = m.interceptor.TaskPolicyCheck(srcTaskID)
	}
	return srcTaskID, scope, nil
}

// browserTaskPinDial is the upstream policy decision for every target a
// task's (or finding retest's) browser opens through the recording proxy. It
// applies the task's sandbox egress policy when ARTEX_SANDBOX=required and the
// task/conversation TargetGate for every browser hop, and refuses
// localhost/platform/LLM hosts outright so a rendered SPA request, XHR or
// WebSocket handshake cannot reach panel-local services or an LLM gateway.
func (m *Manager) browserTaskPinDial(taskID string) traffic.PinDial {
	taskID = strings.TrimSpace(taskID)
	return func(ctx context.Context, network, target string, open traffic.DialFunc) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(target)
		if err != nil {
			return nil, fmt.Errorf("browser egress denied: invalid target address")
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("browser egress denied: invalid target port")
		}
		host, public := browserTargetHost(host)
		if !public {
			return nil, fmt.Errorf("browser egress denied: destination is a local or platform host, or is not a valid external host")
		}
		if m == nil {
			return nil, fmt.Errorf("browser egress denied: task manager unavailable")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		if m.taskStopBlocked(taskID) {
			return nil, fmt.Errorf("browser egress denied: task stopped")
		}
		gateways, err := m.browserGatewaySet(ctx)
		if err != nil {
			return nil, fmt.Errorf("browser egress denied: cannot determine LLM gateway addresses")
		}
		if gateways.matchesHost(host) {
			return nil, fmt.Errorf("browser egress denied: %s is a local or platform host", host)
		}
		var (
			scopeTaskID string
			scope       intercept.TargetScope
		)
		if convID, isRetest := parseRetestTaskID(taskID); isRetest {
			scopeTaskID, scope, err = m.browserRetestDialContext(ctx, convID, taskID)
			if err != nil {
				return nil, err
			}
		} else {
			task, ok := m.Task(taskID)
			if !ok || task == nil {
				return nil, fmt.Errorf("browser egress denied: task %s not found", taskID)
			}
			scopeTaskID = taskID
			scope = task.targetScope(0)
		}
		// Check before the browser performs its own resolution, not just
		// when it later hands a pinned address to the dialer.
		if err := scope.CheckPolicy(ctx); err != nil {
			return nil, fmt.Errorf("browser egress denied: %w", err)
		}
		var pinnedIPs []netip.Addr
		if agent.SandboxRequired() {
			var info agent.SandboxRunInfo
			if scopeTaskID != "" {
				info, err = taskSandboxRunInfoChecked(m.pg, m.dir, scopeTaskID)
				if err != nil {
					return nil, fmt.Errorf("browser egress denied: %w", err)
				}
			} else {
				info = agent.SandboxRunInfo{TaskID: taskID}
			}
			sbCtx := agent.WithSandboxRunInfo(intercept.WithTargetScope(ctx, scope), info)
			pol := agent.SandboxEgressPolicy(sbCtx)
			pinnedIP, err := pol.Check(sbCtx, host, port, "browser")
			if err != nil {
				return nil, fmt.Errorf("browser egress denied: %w", err)
			}
			if managementnet.IsNonPublic(pinnedIP) || gateways.matchesAddr(pinnedIP) {
				return nil, fmt.Errorf("browser egress denied: %s resolves to a local or platform address", host)
			}
			pinnedIP = pinnedIP.Unmap()
			pinnedIPs = []netip.Addr{pinnedIP}
			ctx = intercept.WithSandboxIdentity(sbCtx, host, pinnedIP)
		} else {
			ips, err := browserResolveAllowedTarget(ctx, host, gateways)
			if err != nil {
				return nil, fmt.Errorf("browser egress denied: %w", err)
			}
			pinnedIPs = ips
			// Keep the hostname in the target-gate context while dialing only the
			// validated addresses, so domain approvals and asset rules still match
			// and a name that rebinds after this lookup cannot redirect the connection.
			ctx = intercept.WithSandboxIdentities(ctx, host, ips)
		}
		portStr = strconv.Itoa(port)
		addr := net.JoinHostPort(pinnedIPs[0].String(), portStr)
		// A browser connection cannot block for the tool-call wait bound: gate
		// checks still open/reference the approval request, and fail fast so
		// navigation/XHR retries after the operator decides.
		gateCtx := intercept.WithTargetScope(ctx, scope)
		tried := make(map[netip.Addr]bool, len(pinnedIPs))
		openDial := func(dctx context.Context, network, _ string) (net.Conn, error) {
			var last error
			for _, candidate := range pinnedIPs {
				if tried[candidate] {
					continue
				}
				tried[candidate] = true
				// This callback can try more than one address for a single
				// approved dial. Recheck reservations and interface ownership
				// at the actual attempt, including after a slow failed connect.
				if err := scope.Interceptor.CheckServiceDestination(dctx, target, pinnedIPs); err != nil {
					return nil, fmt.Errorf("browser egress denied: %w", err)
				}
				if managementnet.IsNonPublic(candidate) {
					return nil, fmt.Errorf("browser egress denied: local address")
				}
				conn, err := open(dctx, network, net.JoinHostPort(candidate.String(), portStr))
				if err == nil {
					return conn, nil
				}
				last = err
			}
			if last == nil {
				last = fmt.Errorf("browser egress denied: no validated address for %s", host)
			}
			return nil, last
		}
		return intercept.PinnedDialerVia("Browser", true, openDial)(gateCtx, network, addr)
	}
}

func (m *Manager) browserTaskNoiseFilter(taskID string) func(host, path string) bool {
	return func(host, path string) bool {
		if strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(host), "."), "www.google.com") && path == "" {
			scopeTaskID := taskID
			if convID, isRetest := parseRetestTaskID(taskID); isRetest {
				scopeTaskID = ""
				if m != nil && m.pg != nil {
					if r, err := m.pg.FindingRetestForConversation(context.Background(), convID); err == nil && r != nil {
						if f, err := m.pg.GetFinding(r.FindingID); err == nil && f != nil && f.TaskID != nil && *f.TaskID > 0 {
							scopeTaskID = strconv.FormatInt(*f.TaskID, 10)
						}
					}
				}
			}
			if scopeTaskID != "" && m.browserTaskScopeAllowsHost(scopeTaskID, host) {
				return false
			}
		}
		return traffic.IsChromiumBackgroundNoise(host, path)
	}
}

func (m *Manager) browserTaskScopeAllowsHost(taskID, host string) bool {
	if m == nil {
		return false
	}
	info, err := taskSandboxRunInfoChecked(m.pg, m.dir, strings.TrimSpace(taskID))
	if err != nil {
		return false
	}
	pol, err := sandbox.NewEgressPolicy(info.TaskID, info.ScopeDomains, info.ScopeCIDRs, nil)
	if err != nil {
		return false
	}
	return pol.HostInScope(host)
}

func browserHostFromEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

func normalizeBrowserHostOrIP(raw string) (string, netip.Addr, bool) {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	h = strings.Trim(h, "[]")
	if h == "" {
		return "", netip.Addr{}, false
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		ip = ip.Unmap().WithZone("")
		return ip.String(), ip, true
	}
	return h, netip.Addr{}, false
}

type browserGatewaySet struct {
	hosts map[string]bool
	ips   map[netip.Addr]bool
}

func (g browserGatewaySet) matchesHost(host string) bool {
	h, ip, isIP := normalizeBrowserHostOrIP(host)
	if h == "" {
		return false
	}
	if isIP {
		return g.containsAddr(ip)
	}
	return g.hosts[h]
}

func (g browserGatewaySet) matchesAddr(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	return ip.IsValid() && g.containsAddr(ip)
}

// addAddr records one gateway address together with the IPv4 address a
// translating form of it carries, so a request matches whichever form it names:
// a gateway configured as 64:ff9b::a00:5 is also the host 10.0.0.5. The exact
// address is kept as well, so an IPv6 gateway still matches on its own.
func (g browserGatewaySet) addAddr(ip netip.Addr) {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() {
		return
	}
	g.ips[ip] = true
	if v4, ok := gatewayAlias(ip); ok {
		g.ips[v4] = true
	}
}

// gatewayAlias returns the IPv4 address a NAT64 literal names, which is the
// address the dial actually reaches. A 6to4 address is not that: it carries the
// tunnel endpoint, and traffic to 2002:cb00:7101:: is not traffic to 203.0.113.1,
// so aliasing it would refuse an unrelated service that happens to sit at the
// endpoint. The local-use NAT64 prefix keeps its IPv4 at an operator-chosen
// offset, so the bytes that would be read are not an address either.
func gatewayAlias(ip netip.Addr) (netip.Addr, bool) {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || !ip.Is6() {
		return netip.Addr{}, false
	}
	b := ip.As16()
	if b[0] == 0x20 && b[1] == 0x02 { // 2002::/16, 6to4
		return netip.Addr{}, false
	}
	if managementnet.IsLocalUseNAT64(ip) {
		return netip.Addr{}, false
	}
	return managementnet.TranslatedIPv4(ip)
}

// containsAddr reports whether ip, or the IPv4 address it translates to, is a
// configured gateway. A NAT64 literal names the gateway's address without
// spelling it, and the dial would reach the same host, so the translated form
// has to match too. The exact lookup stays first, so a gateway configured as an
// IPv6 address still matches on its own.
func (g browserGatewaySet) containsAddr(ip netip.Addr) bool {
	if g.ips[ip] {
		return true
	}
	if v4, ok := gatewayAlias(ip); ok {
		return g.ips[v4]
	}
	return false
}

func browserGatewayHosts(m *Manager) ([]string, error) {
	var hosts []string
	seen := map[string]bool{}
	add := func(raw string) {
		if h := browserHostFromEndpoint(raw); h != "" && !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	if m != nil && m.pg != nil {
		profiles, err := m.pg.ListProfiles()
		if err != nil {
			return nil, err
		}
		for _, p := range profiles {
			add(p.BaseURL)
		}
	}
	for _, env := range []string{"ARTEX_LLM_BASE_URL", "LLM_BASE_URL"} {
		add(os.Getenv(env))
	}
	return hosts, nil
}

func (m *Manager) browserGatewaySet(ctx context.Context) (browserGatewaySet, error) {
	set := browserGatewaySet{hosts: map[string]bool{}, ips: map[netip.Addr]bool{}}
	hosts, err := browserGatewayHosts(m)
	if err != nil {
		return set, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, raw := range hosts {
		h, ip, isIP := normalizeBrowserHostOrIP(raw)
		if h == "" {
			continue
		}
		set.hosts[h] = true
		if isIP {
			set.addAddr(ip)
			continue
		}
		ips, err := browserLookupNetIP(ctx, h)
		if err != nil {
			return set, fmt.Errorf("resolve LLM gateway %s: %w", h, err)
		}
		if len(ips) == 0 {
			return set, fmt.Errorf("resolve LLM gateway %s: no addresses", h)
		}
		for _, resolved := range ips {
			resolved = resolved.Unmap().WithZone("")
			if !resolved.IsValid() {
				return set, fmt.Errorf("resolve LLM gateway %s: invalid address", h)
			}
			set.addAddr(resolved)
		}
	}
	return set, nil
}

func browserHardDeniedHostName(host string) bool {
	_, public := browserTargetHost(host)
	return !public
}

// browserTargetHost normalizes only the destination host, not a URL or
// arbitrary authority. Browser numeric literals and DNS names use the same
// spelling as the target gate; the shared hard deny comes before approval.
func browserTargetHost(host string) (string, bool) {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if addr, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		return addr.Unmap().String(), !managementnet.IsNonPublic(addr)
	}
	if h == "" || strings.HasSuffix(h, ".") || strings.ContainsAny(h, ":/?#@%[]\\") {
		return "", false
	}
	t, ok := intercept.NormalizeTarget(h)
	if !ok {
		return "", false
	}
	if t.Kind == intercept.TargetIP {
		addr, err := netip.ParseAddr(t.Host)
		return t.Host, err == nil && !managementnet.IsNonPublic(addr)
	}
	return t.Host, t.Kind == intercept.TargetDomain && !managementnet.IsInternalName(t.Host)
}

// browserHardDeniedHost refuses localhost/loopback/link-local/metadata names
// and every configured LLM gateway host, independently of whether the task's
// TargetGate or sandbox scope would otherwise ask for approval.
func (m *Manager) browserHardDeniedHost(host string) bool {
	if browserHardDeniedHostName(host) {
		return true
	}
	hosts, err := browserGatewayHosts(m)
	if err != nil {
		// Fail closed: without the profile list the LLM gateway hosts
		// cannot be excluded from browser egress.
		return true
	}
	h, ip, isIP := normalizeBrowserHostOrIP(host)
	if h == "" {
		return false
	}
	for _, raw := range hosts {
		gh, gip, gisIP := normalizeBrowserHostOrIP(raw)
		if gisIP && isIP && gip == ip {
			return true
		}
		if !gisIP && !isIP && gh == h {
			return true
		}
	}
	return false
}
