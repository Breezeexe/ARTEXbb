package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
)

// The HTTP clients the platform owns (WebFetch and the custom http tool)
// connect through PinnedDialer. The hook, the rendered-URL gate and the
// redirect policy decide on a URL, and the client then resolves the name again
// on its own when it connects: a name can answer differently in between. In a
// gated scope the dialer takes a second, independent decision on the address
// it is asked to connect to (the target of the call, of a redirect hop, or a
// proxy). It resolves the name afresh and compares the answer with the pins;
// under a pin, a grant or a stored exemption it connects only to the addresses
// it compared. Turning off interactive approval does not disable this boundary.

// baseDial opens a connection with the dialer settings of http.DefaultTransport.
var baseDial = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext

// PinnedDialer returns the DialContext of a platform-owned HTTP client run by
// the tool toolName. The scope is read from the context net/http passes to the
// dial, which carries the values of the request's context: the scope the hook,
// the rendered-URL gate and the redirect policy read.
//
// A missing scope never authorizes an external action. scoped distinguishes
// a lost session context from a client constructed without a scope.
func PinnedDialer(toolName string, scoped bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return pinnedDial(ctx, toolName, scoped, network, addr, "", nil)
	}
}

// PinnedDialerVia is PinnedDialer with an alternate function for opening an
// address after the target decision. It is used by clients whose checked,
// pinned connection must leave through another transport such as the traffic
// recorder's configured global proxy.
func PinnedDialerVia(toolName string, scoped bool, open func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return pinnedDial(ctx, toolName, scoped, network, addr, "", open)
	}
}

// pinnedDial decides one connection to addr for PinnedDialer. at, when not
// empty, is the only address the connection may be opened to
// (PinnedDialerDirectAt): every path that would dial addr dials at instead.
func pinnedDial(ctx context.Context, toolName string, scoped bool, network, addr, at string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	scope, err := connectionScope(ctx, scoped)
	if err != nil {
		return nil, err
	}
	return scope.Interceptor.dialTargetVia(ctx, scope, toolName, network, addr, at, dial)
}

func connectionScope(ctx context.Context, scoped bool) (TargetScope, error) {
	scope, ok := TargetScopeFromContext(ctx)
	switch {
	case !ok && scoped:
		return scope, &dialError{code: TargetGateUnavailable, target: "destination", reason: "the target scope of the session did not reach the connection"}
	case !ok:
		return scope, &dialError{code: TargetGateUnavailable, target: "destination", reason: "external actions require an approved target scope"}
	case !scope.Interceptor.hasTargetStore():
		return scope, &dialError{code: TargetGateUnavailable, target: "destination", reason: "the session's target scope carries no available gate"}
	}
	return scope, nil
}

// PinnedDialerDirect is PinnedDialer for a connection ARTEX opens itself to a
// named hop, such as a custom HTTP tool's own proxy. The hop is not behind the
// proxy: under a pin, a grant or a stored exemption the dial is checked and
// opened on the addresses the decision compared, so a pin for its name cannot
// be satisfied by a name that later rebinds.
func PinnedDialerDirect(toolName string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dial := PinnedDialer(toolName, true)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dial(WithDirectHop(ctx), network, addr)
	}
}

// PinnedDialerDirectAt is PinnedDialerDirect for a named hop that another
// layer resolved first: in ARTEX_SANDBOX=required the task's egress policy
// resolves the name of a custom HTTP tool's own proxy and allows one address,
// at (that IP and the port of addr). The gate decides on addr, the name, as
// PinnedDialerDirect does, and the connection is opened to at and nowhere
// else: under a pin, a grant or a stored exemption at must be one of the
// addresses the decision compared, or the connection fails closed, so a name
// that answers another address between the approval and the dial is not
// dialled, even when the other layer allows that address.
func PinnedDialerDirectAt(toolName string) func(ctx context.Context, network, addr, at string) (net.Conn, error) {
	return func(ctx context.Context, network, addr, at string) (net.Conn, error) {
		if at == "" {
			name := "destination"
			if t, err := addrTarget(network, addr); err == nil && (t.Kind == TargetIP || validHostname(t.Host)) {
				name = t.String()
			}
			return nil, &dialError{code: TargetGateUnavailable, target: name, reason: "no address was allowed for the connection"}
		}
		return pinnedDial(WithDirectHop(ctx), toolName, true, network, addr, at, nil)
	}
}

// GateOn reports whether interactive approval prompts are enabled.
// It does not grant or waive authority to open a connection.
func GateOn(ctx context.Context) bool {
	_, on := renderedScope(ctx)
	return on
}

func (i *Interceptor) baseDialer() func(ctx context.Context, network, addr string) (net.Conn, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.dial
}

// authorizeConnection applies one decision to TCP, UDP and redirect hops.
// The live switch controls prompts, not the need for a matching approval.
// A request that was released without a decision never authorizes this hop.
func (c *targetCheck) authorizeConnection(t Target) TargetResult {
	pending, res := c.run([]Target{t})
	if res.Code != "" || len(pending) == 0 {
		return res
	}
	return c.requestConnection(c.checked[0], pending[0])
}

func (c *targetCheck) requestConnection(ct *checkedTarget, req TargetRequest) TargetResult {
	req.RedirectFrom = c.redirectFrom
	if c.scope.Enabled != nil && c.scope.Enabled() && c.i.db != nil {
		scope := c.scope
		scope.WaitBound = 0
		res := c.i.RequestTargets(c.ctx, scope, c.tool, c.input, []TargetRequest{req}, nil)
		if res.Code != "" {
			if res.Code == TargetApprovalPending {
				res.Reason = notCovered(req, scope)
			}
			return res
		}
	}
	_, res := c.block(targetNotApproved, "not_approved", ct, notCovered(req, c.scope))
	return res
}

// dialTargetVia checks the complete current answer and passes only literal
// addresses from that decision to the opener.
func (i *Interceptor) dialTargetVia(ctx context.Context, scope TargetScope, toolName, network, addr, at string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	if dial == nil {
		dial = i.baseDialer()
	}
	input, _ := json.Marshal(map[string]string{"dial": addr})
	ctx = WithCall(ctx, toolName, input)
	t, err := addrTarget(network, addr)
	if err != nil {
		res := undeterminedTarget(ctx, scope, toolName, input, "the address of the connection could not be read")
		return nil, &dialError{code: res.Code, target: "destination", reason: res.Reason}
	}
	// Preserve the sandbox's exact socket choice while comparing every
	// answer to the hostname's pin. A literal target stays a literal.
	var preresolved *preresolvedTarget
	if v, present := ctx.Value(sandboxIdentitiesKey{}).(sandboxIdentities); present {
		host, ips, ok := sandboxIdentitiesFor(ctx, addr)
		if !ok || v.bound && at != "" && at != addr {
			return nil, &dialError{code: TargetResolveFailed, target: "destination", reason: "connection does not match the validated destination"}
		}
		if v.bound {
			at = addr
		}
		if host != "" {
			preresolved = &preresolvedTarget{host: host, port: t.Port, ips: canonicalIPs(ips), source: "sandbox-policy"}
			t.Kind, t.Host = TargetDomain, host
		}
	} else if host, ip, ok := sandboxIdentityFor(ctx, addr); ok {
		preresolved = &preresolvedTarget{host: host, port: t.Port, ips: []string{ip.String()}, source: "sandbox-policy"}
		t.Kind, t.Host = TargetDomain, host
	}
	if pin, _ := ctx.Value(redirectPinKey{}).(*redirectPin); pin != nil && pin.used.CompareAndSwap(false, true) {
		if pin.answer.host != t.Host || pin.answer.port != t.Port || preresolved != nil {
			return nil, &dialError{code: TargetResolveFailed, target: "destination", reason: "connection does not match the checked redirect"}
		}
		preresolved = &pin.answer
	}
	c := &targetCheck{i: i, ctx: ctx, scope: scope, tool: toolName, input: input, fresh: true, direct: true, preresolved: preresolved}
	if res := c.authorizeConnection(t); res.Code != "" {
		return nil, &dialError{code: res.Code, target: t.String(), reason: res.Reason}
	}
	return i.dialCompared(ctx, network, t, c.checked[0].ips, at, dial)
}

// dialCompared keeps the entire answer set for the final service check,
// even when another policy restricts the connection to one pinned address.
func (i *Interceptor) dialCompared(ctx context.Context, network string, t Target, ips []string, at string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	candidates := ips
	if at != "" {
		ip, ok := comparedAddr(at, t.Port, ips)
		if !ok {
			return nil, &dialError{code: TargetResolveFailed, target: t.String(), reason: "the address allowed for the connection is not one of the addresses the gate compared"}
		}
		candidates = []string{ip}
	}
	var last error
	for _, ip := range candidates {
		a, err := netip.ParseAddr(ip)
		if err != nil || network == "tcp4" && !a.Is4() || network == "tcp6" && !a.Is6() {
			continue
		}
		if err := i.recheckSocket(ctx, t, ips); err != nil {
			return nil, err
		}
		conn, err := dial(ctx, network, net.JoinHostPort(ip, strconv.Itoa(t.Port)))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	if last == nil {
		last = &net.AddrError{Err: "no suitable address found", Addr: strings.Join(ips, ", ")}
	}
	return nil, last
}

// comparedAddr returns the IP of at, an IP literal and a port, when the port is
// port and the IP is one of ips (canonical, as canonicalIPs writes them).
func comparedAddr(at string, port int, ips []string) (string, bool) {
	host, p, err := net.SplitHostPort(at)
	if err != nil || validPort(p) != port {
		return "", false
	}
	a, err := netip.ParseAddr(host)
	if err != nil || a.Zone() != "" {
		return "", false
	}
	ip := a.Unmap().String()
	return ip, slices.Contains(ips, ip)
}

// addrTarget reads the address net/http dials, host:port with the host in
// ASCII form and the port always written, as the target urlTarget reads from
// the URL.
func addrTarget(network, addr string) (Target, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
		return parseTargetAddr(addr)
	default:
		return Target{}, fmt.Errorf("network %q is not tcp", network)
	}
}

// addrTargetUDP reads the address a UDP relay datagram names.
func addrTargetUDP(network, addr string) (Target, error) {
	switch network {
	case "udp", "udp4", "udp6":
		return parseTargetAddr(addr)
	default:
		return Target{}, fmt.Errorf("network %q is not udp", network)
	}
}

func parseTargetAddr(addr string) (Target, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return Target{}, err
	}
	kind, h, ok := normalizeHost(host, true)
	if !ok || kind == TargetCIDR || strings.Contains(host, "%") || strings.HasSuffix(host, "..") {
		return Target{}, fmt.Errorf("host %q", host)
	}
	t := Target{Kind: kind, Host: h, Port: validPort(port)}
	if t.Port == 0 {
		return Target{}, fmt.Errorf("port %q", port)
	}
	return t, nil
}

// DNS or a failed attempt can outlive a grant. Recheck the exact original
// answers before each socket, without another target lookup or prompt.
func (i *Interceptor) recheckSocket(ctx context.Context, t Target, ips []string) error {
	if scope, scoped := TargetScopeFromContext(ctx); scoped {
		return scope.checkPinned(ctx, "connect", t, ips)
	}
	// The operator's standalone rules page is not a task or conversation.
	if refusal := i.checkReservations(ctx, t, ips); refusal != nil {
		return refusal
	}
	if refusal := checkSocket(ctx, ips); refusal != nil {
		return refusal
	}
	return nil
}

// Do not introduce any more DNS work after re-reading the approval.
func checkSocket(ctx context.Context, ips []string) *dialError {
	scope, _ := TargetScopeFromContext(ctx)
	if err := scope.CheckPolicy(ctx); err != nil {
		return &dialError{code: TargetGateUnavailable, target: "destination", reason: err.Error()}
	}
	if ctx.Err() != nil {
		return &dialError{code: TargetGateUnavailable, target: "destination", reason: "connection authorization expired"}
	}
	if nonPublicAnswers(ips) {
		return &dialError{code: TargetNonPublic, target: "destination", reason: externalReason}
	}
	return nil
}

// notCovered says why a connection needs an approval: the addresses the dial
// resolved, and the pin they fall outside of.
func notCovered(r TargetRequest, scope TargetScope) string {
	if r.Pin != nil {
		return fmt.Sprintf("%s now resolves to %s, outside pin v%d (%s) of %s",
			r.Host, strings.Join(r.ResolvedIPs, ", "), r.Pin.Version, strings.Join(r.Pin.PinnedIPs, ", "), scope.scopeName())
	}
	if r.Kind != TargetDomain || len(r.ResolvedIPs) == 0 {
		return fmt.Sprintf("%s is not approved for %s", r.Host, scope.scopeName())
	}
	return fmt.Sprintf("%s resolves to %s and is not approved for %s", r.Host, strings.Join(r.ResolvedIPs, ", "), scope.scopeName())
}

// dialError is what PinnedDialer returns for a connection it does not open.
// Both clients hand the error to the model as the tool result.
type dialError struct {
	code, target, reason string
}

func (e *dialError) Error() string {
	msg := "[ARTEX platform control, not target defense] " + e.code + ": the connection to " + e.target + " was not opened: " + e.reason + "."
	if e.code == TargetApprovalPending {
		msg += " An approval was requested. Retry the same call after the approval."
	}
	return msg + " Do not fetch the target with another tool or by its address."
}

// IsTargetBlocked reports whether err came from PinnedDialer / DialSOCKS5
// refusing a target before dialing (rule block, unpinned target, or unavailable
// target gate), returning its platform control code.
func IsTargetBlocked(err error) (string, bool) {
	var de *dialError
	if errors.As(err, &de) {
		return de.code, true
	}
	return "", false
}

func (i *Interceptor) socksScope(ctx context.Context) (TargetScope, error) {
	scope, err := connectionScope(ctx, true)
	if err != nil {
		return TargetScope{}, err
	}
	if scope.Interceptor != i {
		return TargetScope{}, &dialError{code: TargetGateUnavailable, target: "destination", reason: "the target scope belongs to another gate"}
	}
	return scope, nil
}

// DialSOCKS5 uses the same approval as HTTP. A listener without a task
// or conversation cannot substitute its global block rules for an approval.
func (i *Interceptor) DialSOCKS5(ctx context.Context, network, addr string) (net.Conn, error) {
	scope, err := i.socksScope(ctx)
	if err != nil {
		return nil, err
	}
	return i.dialTargetVia(ctx, scope, "socks5", network, addr, "", nil)
}

// Only the operator's standalone rules-page reader uses this path. Its
// caller has already bound the request to the explicitly selected page.
func (i *Interceptor) checkUnscopedTarget(ctx context.Context, tool string, t Target) (*checkedTarget, error) {
	rules, err := i.targets.BlockRules(db.TargetScopeRef{})
	if err != nil {
		return nil, &dialError{code: TargetGateUnavailable, target: t.String(), reason: "the asset rules could not be read"}
	}
	ct := &checkedTarget{Target: t}
	if t.Kind != TargetDomain {
		ct.ips, ct.resolver, ct.resolvedAt = []string{t.Host}, literalResolver, time.Now().UTC()
	}
	if rule, hit := blockRule(rules, ct); hit {
		return nil, &dialError{code: TargetRuleBlocked, target: t.String(), reason: fmt.Sprintf("%s is blocked by an asset rule. %s", t, rule.Reason())}
	}
	ct.ips, err = i.externalAddrs(ctx, t)
	if err != nil {
		return nil, err
	}
	if t.Kind == TargetDomain {
		if rule, hit := blockRule(rules, ct); hit {
			return nil, &dialError{code: TargetRuleBlocked, target: t.String(), reason: fmt.Sprintf("%s is blocked by an asset rule. %s", t, rule.Reason())}
		}
	}
	return ct, nil
}

// PinnedUDP4Resolver checks each datagram against the current scope.
func PinnedUDP4Resolver(toolName string, scoped bool) func(ctx context.Context, addr string) (*net.UDPAddr, error) {
	return func(ctx context.Context, addr string) (*net.UDPAddr, error) {
		scope, err := connectionScope(ctx, scoped)
		if err != nil {
			return nil, err
		}
		return scope.Interceptor.resolveTargetUDP4(ctx, scope, toolName, addr)
	}
}

// ResolveUDP4 is the SOCKS5 UDP equivalent of DialSOCKS5.
func (i *Interceptor) ResolveUDP4(ctx context.Context, addr string) (*net.UDPAddr, error) {
	scope, err := i.socksScope(ctx)
	if err != nil {
		return nil, err
	}
	return i.resolveTargetUDP4(ctx, scope, "socks5-udp", addr)
}

func (i *Interceptor) resolveTargetUDP4(ctx context.Context, scope TargetScope, toolName, addr string) (*net.UDPAddr, error) {
	input, _ := json.Marshal(map[string]string{"udp": addr})
	ctx = WithCall(ctx, toolName, input)
	t, err := addrTargetUDP("udp4", addr)
	if err != nil {
		res := undeterminedTarget(ctx, scope, toolName, input, "the address of the datagram could not be read")
		return nil, &dialError{code: res.Code, target: "destination", reason: res.Reason}
	}
	c := &targetCheck{i: i, ctx: ctx, scope: scope, tool: toolName, input: input, fresh: true, direct: true}
	if res := c.authorizeConnection(t); res.Code != "" {
		return nil, &dialError{code: res.Code, target: t.String(), reason: res.Reason}
	}
	return i.firstIPv4UDPAddr(ctx, t, c.checked[0].ips)
}

func (i *Interceptor) firstIPv4UDPAddr(ctx context.Context, t Target, ips []string) (*net.UDPAddr, error) {
	for _, raw := range ips {
		a, err := netip.ParseAddr(raw)
		if err == nil && a.Is4() {
			if err := i.recheckSocket(ctx, t, ips); err != nil {
				return nil, err
			}
			return &net.UDPAddr{IP: net.IP(a.AsSlice()), Port: t.Port}, nil
		}
	}
	return nil, &net.AddrError{Err: "no IPv4 address found", Addr: strings.Join(ips, ", ")}
}
