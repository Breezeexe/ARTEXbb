package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/internal/managementnet"
	"golang.org/x/net/idna"
)

// These prefixes support the runner's additional NAT64 isolation rules.
// User-directed connections use the shared perimeter check instead.
var defaultDeniedPrefixes = mustParsePrefixes([]string{
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"100.100.100.200/32", // Alibaba Cloud metadata
	"127.0.0.0/8",
	"168.63.129.16/32", // Azure wireserver / metadata
	"169.254.0.0/16",   // AWS/GCP/Azure link-local & 169.254.169.254 metadata
	"172.16.0.0/12",
	"192.0.0.192/32", // Oracle Cloud metadata
	"192.168.0.0/16",
	"224.0.0.0/4",
	"240.0.0.0/4",
	"::/128",
	"::1/128",
	"fc00::/7",
	"fe80::/10",
	"fd00:ec2::254/128", // AWS IPv6 IMDS
	"ff00::/8",
	"2001::/23",     // IETF Protocol Assignments (Teredo 2001::/32, Benchmarking, ORCHID)
	"2001:db8::/32", // IPv6 documentation (RFC 3849)
	"3fff::/20",     // IPv6 documentation (RFC 9637)
	"2002::/16",     // 6to4 (RFC 3056, embeds arbitrary IPv4)
})

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

func mustParsePrefixes(raw []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

// EgressLogEntry is one JSON line logged per connection per CONTRACT.md §5.
type EgressLogEntry struct {
	TaskID     string `json:"task_id"`
	TS         string `json:"ts"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	ResolvedIP string `json:"resolved_ip"`
	Protocol   string `json:"protocol"`
	Decision   string `json:"decision"`
	Bytes      int64  `json:"bytes"`
}

// EgressLogger writes JSONL connection records to stdout and optionally a per-task file.
type EgressLogger struct {
	mu     sync.Mutex
	stdout io.Writer
	file   *os.File
	taskID string
}

// NewEgressLogger creates a logger writing to stdout (or w) and optionally logPath.
func NewEgressLogger(taskID, logPath string, stdout io.Writer) *EgressLogger {
	if stdout == nil {
		stdout = os.Stdout
	}
	l := &EgressLogger{taskID: taskID, stdout: stdout}
	if strings.TrimSpace(logPath) != "" {
		_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			l.file = f
		}
	}
	return l
}

// Close closes the underlying log file if open.
func (l *EgressLogger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

// Log emits one JSONL line to both stdout and the per-task egress.jsonl file.
func (l *EgressLogger) Log(e EgressLogEntry) {
	if l == nil {
		return
	}
	if e.TaskID == "" {
		e.TaskID = l.taskID
	}
	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stdout != nil {
		_, _ = l.stdout.Write(raw)
	}
	if l.file != nil {
		_, _ = l.file.Write(raw)
	}
}

// EgressPolicy enforces per-task domain/CIDR allowlists with DNS pinning.

// egressScopeHint makes sandbox egress denials non-silent regarding target-gate approvals.
const egressScopeHint = " (approve target in Task Scope; target-gate approval only clears the tool gate and does not widen worker egress)"

var errManagementNetwork = &egressDeniedError{msg: "egress denied: protected management network; task scope cannot allow this destination"}

type EgressPolicy struct {
	TaskID   string
	Domains  []string
	CIDRs    []netip.Prefix
	Resolver func(ctx context.Context, host string) ([]netip.Addr, error)
	Dialer   func(ctx context.Context, network, addr string) (net.Conn, error)
	Logger   *EgressLogger
	// Never lists prefixes denied even when a scope CIDR covers them (the
	// Kubernetes backend passes cluster and metadata ranges here).
	Never []netip.Prefix
	// ADBEndpoints are exact reserved service sockets. Neither a task
	// scope nor a configured device serial grants external egress to them.
	ADBEndpoints []netip.AddrPort
	// ADBSerial is the single device serial the egress proxy's ADB protocol
	// filter exposes for ADBEndpoints. Empty refuses all ADB protocol streams
	// on those endpoints.
	ADBSerial string

	domainSet    map[string]struct{}
	domainSetLen int
	// exactSet is hosts approved as that name only. A suffix entry in Domains
	// still allows its children; an exact entry does not.
	exactSet map[string]struct{}
	// Reload is panel-owned. The container proxy receives an immutable policy.
	Reload func(context.Context) (*EgressPolicy, error)
	// ServiceCheck is the panel's live service inventory check. It must see
	// every validated answer before a single address is selected for pinning.
	ServiceCheck func(context.Context, string, []netip.Addr) error
	// TargetCheck is the live Target Gate for connections opened by this
	// policy itself. A startup snapshot or service check cannot replace it.
	TargetCheck func(context.Context, string, []netip.Addr) error

	// denyDomains, denyIPs and denyCIDRs are block rules layered over the
	// allowlists: a match denies even when the same host or address is allowed.
	// They can only narrow egress, never widen it.
	denyDomains []DenyRule
	denyIPs     []netip.Addr
	denyCIDRs   []netip.Prefix
	// Runner-only snapshot of reserved service hosts by port.
	denyServices map[int][]string
}

// IsNeverAllowedIP checks the common runner hard denies without resolving a name.
// Runner-specific networks are checked by the runtime proxy.
func IsNeverAllowedIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, prefix := range neverCIDRs {
		if netip.MustParsePrefix(prefix).Contains(addr) {
			return true
		}
	}
	if nat64WKP.Contains(addr) {
		b := addr.As16()
		return isDefaultDeniedAddr(netip.AddrFrom4([4]byte(b[12:])))
	}
	return false
}

// IsNeverAllowedPrefix reports whether pfx overlaps any common runner hard-deny
// prefix (loopback, link-local, metadata, management overlays, or NAT64 forms
// of default-denied IPv4 ranges). Automatic scope promotion refuses any prefix
// that matches here so Turbo mode can never widen egress into hard-denied space.
func IsNeverAllowedPrefix(pfx netip.Prefix) bool {
	if !pfx.IsValid() {
		return true
	}
	pfx = unmapDenyPrefix(pfx).Masked()
	for _, raw := range neverCIDRs {
		if pfx.Overlaps(netip.MustParsePrefix(raw)) {
			return true
		}
	}
	if pfx.Overlaps(nat64WKP) {
		if pfx.Bits() < 96 {
			return true
		}
		b := pfx.Addr().As16()
		v4 := netip.PrefixFrom(netip.AddrFrom4([4]byte(b[12:])), pfx.Bits()-96).Masked()
		for _, d := range defaultDeniedPrefixes {
			if d.Addr().Is4() && v4.Overlaps(d) {
				return true
			}
		}
	}
	return false
}

// HostInScope checks a declaration without DNS. Runtime address checks still apply.
func (p *EgressPolicy) HostInScope(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return p.addressDenial(addr, 0) == nil && p.ipInScopeCIDR(addr)
	}
	if managementnet.IsInternalName(host) {
		return false
	}
	if _, hit := p.deniedDomain(host); hit {
		return false
	}
	return p.domainAllowed(host)
}

// DenyServiceSocket carries a platform reservation, not an operator grant.
// Older runners reject unknown deny kinds instead of dropping the reservation.
const DenyServiceSocket = "service_socket"

// DenyRule is one block rule carried into the sandbox egress policy. In
// addition to DenyServiceSocket, kinds are
// the db.AssetInterceptRule kinds that can be expressed at the host/IP layer:
// exact_domain, domain_suffix, fuzzy_domain, exact_ip and cidr. URL kinds have
// no L3/L4 equivalent and are not accepted here.
type DenyRule struct {
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
}

// NewEgressPolicy parses domain suffixes, exact hosts (a leading "=") and IP/CIDR entries.
func NewEgressPolicy(taskID string, domains, cidrs []string, logger *EgressLogger) (*EgressPolicy, error) {
	p := &EgressPolicy{
		TaskID: taskID,
		Logger: logger,
	}
	if len(domains) > 0 {
		p.Domains = make([]string, 0, len(domains))
		p.domainSet = make(map[string]struct{}, len(domains))
	}
	for _, d := range domains {
		d = strings.ToLower(strings.TrimSpace(d))
		// A leading "=" is one exact host. It must not join the suffix set:
		// approving a.example.test would otherwise allow every name under it.
		exact := false
		if strings.HasPrefix(d, "=") {
			exact = true
			d = strings.TrimPrefix(d, "=")
			if d == "" || strings.Contains(d, "=") || strings.HasPrefix(d, "*.") || strings.HasPrefix(d, ".") {
				continue
			}
		}
		d = strings.TrimPrefix(d, "*.")
		d = strings.TrimPrefix(d, ".")
		d = strings.TrimSuffix(d, ".")
		if d == "" {
			continue
		}
		// A Unicode entry is kept as written and also in its ASCII spelling,
		// the one clients send.
		spellings := []string{d}
		if ascii := ScopeDomainASCII(d); ascii != d {
			spellings = append(spellings, ascii)
		}
		for _, d := range spellings {
			if exact {
				if p.exactSet == nil {
					p.exactSet = map[string]struct{}{}
				}
				p.exactSet[d] = struct{}{}
				continue
			}
			p.Domains = append(p.Domains, d)
			p.domainSet[d] = struct{}{}
		}
	}
	p.domainSetLen = len(p.Domains)
	if len(cidrs) > 0 {
		p.CIDRs = make([]netip.Prefix, 0, len(cidrs))
	}
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.IndexByte(raw, '/') >= 0 {
			pfx, err := netip.ParsePrefix(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid scope CIDR %q: %w", raw, err)
			}
			p.CIDRs = append(p.CIDRs, pfx.Masked())
		} else {
			addr, err := netip.ParseAddr(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid scope IP %q: %w", raw, err)
			}
			addr = addr.Unmap()
			p.CIDRs = append(p.CIDRs, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return p, nil
}

// ParseCSV splits a comma-separated environment value into trimmed non-empty items.
func ParseCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func toLowerFast(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 0x80 {
			return strings.ToLower(s)
		}
	}
	return s
}

// parsedDenyRule is one validated block rule: the normalized kind and pattern
// plus the parsed value for the IP kinds.
type parsedDenyRule struct {
	kind    string
	pattern string
	port    int
	addr    netip.Addr
	prefix  netip.Prefix
}

// parseDenyRule validates one block rule and returns its normalized form.
// SetDeny and ValidateExecRequest share it, so a request the runner accepts is
// exactly one the policy can build, and vice versa.
func parseDenyRule(r DenyRule) (parsedDenyRule, error) {
	if r.Kind == "" || len(r.Kind) > MaxDenyKindBytes {
		return parsedDenyRule{}, fmt.Errorf("deny rule kind must be 1-%d bytes, got %q", MaxDenyKindBytes, r.Kind)
	}
	pat := strings.TrimSpace(r.Pattern)
	if pat == "" {
		return parsedDenyRule{}, fmt.Errorf("deny rule %q has an empty pattern", r.Kind)
	}
	if len(pat) > MaxDenyPatternBytes {
		return parsedDenyRule{}, fmt.Errorf("deny rule %q pattern exceeds %d bytes", r.Kind, MaxDenyPatternBytes)
	}
	if strings.ContainsRune(pat, 0) {
		return parsedDenyRule{}, fmt.Errorf("deny rule %q pattern contains a NUL byte", r.Kind)
	}
	switch r.Kind {
	case DenyServiceSocket:
		host, portText, err := net.SplitHostPort(pat)
		port, portErr := strconv.Atoi(portText)
		if err != nil || portErr != nil || port < 1 || port > 65535 || host == "" {
			return parsedDenyRule{}, errors.New("invalid reserved service socket")
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			host = ip.Unmap().String()
		} else {
			host = canonicalDenyDomain(host, "exact_domain")
			if host == "" || checkDenyDomainPattern(host, r.Kind) != nil {
				return parsedDenyRule{}, errors.New("invalid reserved service name")
			}
		}
		return parsedDenyRule{kind: r.Kind, pattern: host, port: port}, nil
	case "exact_domain", "domain_suffix", "fuzzy_domain":
		pat = canonicalDenyDomain(pat, r.Kind)
		if pat == "" {
			return parsedDenyRule{}, fmt.Errorf("deny rule %q has an empty domain pattern", r.Kind)
		}
		if err := checkDenyDomainPattern(pat, r.Kind); err != nil {
			return parsedDenyRule{}, err
		}
		return parsedDenyRule{kind: r.Kind, pattern: pat}, nil
	case "exact_ip":
		addr, err := netip.ParseAddr(pat)
		if err != nil {
			return parsedDenyRule{}, fmt.Errorf("invalid deny IP %q: %w", pat, err)
		}
		addr = addr.Unmap().WithZone("")
		return parsedDenyRule{kind: r.Kind, pattern: addr.String(), addr: addr}, nil
	case "cidr":
		pfx, err := netip.ParsePrefix(pat)
		if err != nil {
			return parsedDenyRule{}, fmt.Errorf("invalid deny CIDR %q: %w", pat, err)
		}
		pfx = unmapDenyPrefix(pfx).Masked()
		return parsedDenyRule{kind: r.Kind, pattern: pfx.String(), prefix: pfx}, nil
	default:
		return parsedDenyRule{}, fmt.Errorf("unsupported deny rule kind %q", r.Kind)
	}
}

// checkDenyDomainPattern rejects a host pattern that can never match a name: a
// block rule is a host or a host fragment, not a URL, a glob or a host:port.
func checkDenyDomainPattern(pat, kind string) error {
	for _, c := range pat {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '.', c == '_':
		case c > 0x7f: // Unicode input IDNA folded, or a fuzzy fragment
		default:
			return fmt.Errorf("deny rule %q pattern %q contains %q, which cannot appear in a host name", kind, pat, c)
		}
	}
	return nil
}

// unmapDenyPrefix rewrites an IPv4-mapped IPv6 prefix (::ffff:a.b.c.d/n) to the
// IPv4 prefix it covers. deniedAddr compares against unmapped addresses, so a
// mapped prefix would otherwise never match anything. A prefix that starts
// above the mapped range (bits < 96) keeps its form: it covers IPv6 space that
// the mapped addresses do not.
func unmapDenyPrefix(pfx netip.Prefix) netip.Prefix {
	addr := pfx.Addr()
	if addr.Is4In6() && pfx.Bits() >= 96 {
		return netip.PrefixFrom(addr.Unmap(), pfx.Bits()-96)
	}
	return pfx
}

// SetDeny parses and stores block rules on top of the allowlists. An unknown
// kind or an invalid pattern is an error: callers must fail closed rather than
// silently drop a rule. The new set replaces the old one only after every rule
// validates, so a bad rule cannot leave the policy half-applied.
func (p *EgressPolicy) SetDeny(rules []DenyRule) error {
	domains := make([]DenyRule, 0, len(rules))
	services := make(map[int][]string)
	var ips []netip.Addr
	var cidrs []netip.Prefix
	for _, r := range rules {
		parsed, err := parseDenyRule(r)
		if err != nil {
			return err
		}
		switch parsed.kind {
		case DenyServiceSocket:
			services[parsed.port] = append(services[parsed.port], parsed.pattern)
		case "exact_ip":
			ips = append(ips, parsed.addr)
		case "cidr":
			cidrs = append(cidrs, parsed.prefix)
		default:
			domains = append(domains, DenyRule{Kind: parsed.kind, Pattern: parsed.pattern})
		}
	}
	p.denyDomains = domains
	p.denyIPs = ips
	p.denyCIDRs = cidrs
	p.denyServices = services
	return nil
}

// canonicalDenyDomain normalizes one side of a domain comparison the same way
// db.CanonicalInterceptDomain does: trim, lower-case, drop one trailing dot,
// and map to IDNA ASCII. A fuzzy pattern IDNA cannot map is compared as written,
// matching the intercept layer. For a suffix rule one leading "*." or "." is
// dropped first.
func canonicalDenyDomain(pattern, kind string) string {
	d := strings.ToLower(strings.TrimSpace(pattern))
	if kind == "domain_suffix" {
		if rest, ok := strings.CutPrefix(d, "*."); ok {
			d = rest
		} else {
			d = strings.TrimPrefix(d, ".")
		}
	}
	d = strings.TrimSuffix(d, ".")
	if d == "" {
		return ""
	}
	return idnaASCII(d)
}

// idnaASCII maps a lower-cased name to IDNA ASCII. A name IDNA cannot map is
// returned as written. Allow entries and block rules share this profile.
func idnaASCII(d string) string {
	if ascii, err := idna.Lookup.ToASCII(d); err == nil && ascii != "" {
		return strings.TrimSuffix(strings.ToLower(ascii), ".")
	}
	return d
}

// ScopeDomainASCII returns the spelling under which a lower-cased scope or host
// name is also matched: its IDNA ASCII form. The name is returned unchanged if
// it is already ASCII, if IDNA cannot map it, or if the result is not a host
// name (empty, an empty label, an IP literal), so the mapping never adds a
// grant for something other than the same name.
func ScopeDomainASCII(d string) string {
	if strings.IndexFunc(d, func(r rune) bool { return r >= utf8.RuneSelf }) < 0 {
		return d
	}
	ascii := idnaASCII(d)
	if ascii == "" || strings.HasPrefix(ascii, ".") || strings.Contains(ascii, "..") {
		return d
	}
	if _, err := netip.ParseAddr(ascii); err == nil {
		return d
	}
	return ascii
}

// deniedDomain returns the first block rule matching a host name.
func (p *EgressPolicy) deniedDomain(host string) (DenyRule, bool) {
	h := canonicalDenyDomain(host, "exact_domain")
	if h == "" {
		return DenyRule{}, false
	}
	for _, r := range p.denyDomains {
		switch r.Kind {
		case "exact_domain":
			if h == r.Pattern {
				return r, true
			}
		case "domain_suffix":
			if h == r.Pattern || strings.HasSuffix(h, "."+r.Pattern) {
				return r, true
			}
		case "fuzzy_domain":
			if strings.Contains(h, r.Pattern) {
				return r, true
			}
		}
	}
	return DenyRule{}, false
}

// deniedAddr returns the first block rule matching an address. A NAT64 address
// (64:ff9b::a.b.c.d) is also matched through the IPv4 address it carries: a
// NAT64 gateway reaches that host, so a rule written as an IPv4 literal or CIDR
// must still win. The reverse does not hold — an IPv4 target is not reachable
// through the NAT64 prefix — so only the mapped form is decoded.
func (p *EgressPolicy) deniedAddr(addr netip.Addr) (DenyRule, bool) {
	addr = addr.Unmap().WithZone("")
	if r, hit := p.deniedAddrExact(addr); hit {
		return r, true
	}
	if nat64WKP.Contains(addr) {
		b := addr.As16()
		if r, hit := p.deniedAddrExact(netip.AddrFrom4([4]byte(b[12:]))); hit {
			return r, true
		}
	}
	return DenyRule{}, false
}

func (p *EgressPolicy) deniedAddrExact(addr netip.Addr) (DenyRule, bool) {
	for _, blocked := range p.denyIPs {
		if blocked == addr {
			return DenyRule{Kind: "exact_ip", Pattern: blocked.String()}, true
		}
	}
	for _, pfx := range p.denyCIDRs {
		if pfx.Contains(addr) {
			return DenyRule{Kind: "cidr", Pattern: pfx.String()}, true
		}
	}
	return DenyRule{}, false
}

func denyReason(r DenyRule) string {
	return fmt.Sprintf("blocked by %s rule %q", r.Kind, r.Pattern)
}

func (p *EgressPolicy) domainAllowed(host string) bool {
	h := toLowerFast(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	if p.scopeCovers(h) {
		return true
	}
	// An ASCII host is returned unchanged, without allocating.
	ascii := ScopeDomainASCII(h)
	return ascii != h && p.scopeCovers(ascii)
}

// scopeCovers matches one spelling of a normalized host against the allowlists.
func (p *EgressPolicy) scopeCovers(h string) bool {
	if _, ok := p.exactSet[h]; ok {
		return true
	}
	if p.domainSet != nil && len(p.Domains) == p.domainSetLen {
		for rem := h; ; {
			if _, ok := p.domainSet[rem]; ok {
				return true
			}
			dot := strings.IndexByte(rem, '.')
			if dot < 0 || dot+1 >= len(rem) {
				return false
			}
			rem = rem[dot+1:]
		}
	}
	for _, suffix := range p.Domains {
		if h == suffix || (len(h) > len(suffix) && h[len(h)-len(suffix)-1] == '.' && strings.HasSuffix(h, suffix)) {
			return true
		}
	}
	return false
}

// AllowsDomain reports whether host is in scope and not covered by a block
// rule, the check ResolveAndCheck makes on a name before it resolves it. A
// block rule wins over the allowlist here as everywhere else: enrich calls this
// before it emits a panel-side DNS query, so it must not look up a blocked name.
// It resolves nothing.
func (p *EgressPolicy) AllowsDomain(host string) bool {
	current, err := p.current(context.Background())
	if err != nil {
		return false
	}
	if managementnet.IsInternalName(host) {
		return false
	}
	if _, hit := current.deniedDomain(host); hit {
		return false
	}
	return current.domainAllowed(host)
}

// Refresh only scope; preserve caller-owned transport and hard-deny constraints.
func (p *EgressPolicy) current(ctx context.Context) (*EgressPolicy, error) {
	if p.Reload == nil {
		return p, nil
	}
	fresh, err := p.Reload(ctx)
	if err != nil || fresh == nil {
		// Storage/configuration errors can include internal addresses or
		// credentials. Return the failure class, not the underlying error.
		return nil, errors.New("egress policy unavailable")
	}
	current := *fresh
	current.Reload = nil
	// Reload may narrow scope; it cannot supply a new source of authority.
	current.TargetCheck = p.TargetCheck
	if p.ServiceCheck != nil {
		current.ServiceCheck = p.ServiceCheck
	}
	current.Never = append(append([]netip.Prefix{}, fresh.Never...), p.Never...)
	current.ADBEndpoints = append(append([]netip.AddrPort{}, fresh.ADBEndpoints...), p.ADBEndpoints...)
	if current.ADBSerial == "" {
		current.ADBSerial = p.ADBSerial
	}
	if p.Resolver != nil {
		current.Resolver = p.Resolver
	}
	if p.Dialer != nil {
		current.Dialer = p.Dialer
	}
	if p.Logger != nil {
		current.Logger = p.Logger
	}
	return &current, nil
}

func (p *EgressPolicy) inNever(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, pfx := range p.Never {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// ipInScopeCIDR checks only scope membership. The hard deny is checked
// independently before scope can allow an address.
func (p *EgressPolicy) ipInScopeCIDR(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, pfx := range p.CIDRs {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// A port of zero is a host-only check, never permission to open a socket.
func (p *EgressPolicy) addressDenial(addr netip.Addr, port int) error {
	if managementnet.Contains(addr) {
		return errManagementNetwork
	}
	if managementnet.IsNonPublic(addr) || p.inNever(addr) {
		return deniedf("destination is local, internal, or otherwise non-public")
	}
	if r, hit := p.deniedAddr(addr); hit {
		return deniedf("destination is %s", denyReason(r))
	}
	if port != 0 && p.IsADBEndpoint(addr, port) {
		return errReservedADB
	}
	return nil
}

func isDefaultDeniedAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	// Only allow public global unicast IPv6 (2000::/3) minus special-use/transition
	// prefixes in defaultDeniedPrefixes; everything else requires ARTEX_SCOPE_CIDRS.
	if addr.Is6() {
		if !ipv6GlobalUnicast.Contains(addr) {
			return true
		}
		for _, pfx := range defaultDeniedPrefixes {
			if pfx.Contains(addr) {
				return true
			}
		}
		return false
	}
	if !addr.Is4() {
		return true
	}
	b := addr.As4()
	switch b[0] {
	case 0, 10, 127:
		return true // 0.0.0.0/8, 10.0.0.0/8, 127.0.0.0/8
	case 100:
		return (b[1] >= 64 && b[1] <= 127) || (b[1] == 100 && b[2] == 100 && b[3] == 200) // 100.64.0.0/10, 100.100.100.200/32
	case 168:
		return b[1] == 63 && b[2] == 129 && b[3] == 16 // 168.63.129.16/32
	case 169:
		return b[1] == 254 // 169.254.0.0/16
	case 172:
		return b[1] >= 16 && b[1] <= 31 // 172.16.0.0/12
	case 192:
		return b[1] == 168 || b == [4]byte{192, 0, 0, 192} // 192.168.0.0/16, 192.0.0.192/32
	default:
		return b[0] >= 224 // 224.0.0.0/4, 240.0.0.0/4
	}
}

type resolverCtxKey struct{}

// WithResolver returns ctx carrying fn: a policy without its own Resolver
// resolves names through fn for calls made with ctx (or a context derived from
// it). It is the seam tests use to answer lookups without the network, for the
// policies the panel tools build themselves; production code does not set it.
func WithResolver(ctx context.Context, fn func(ctx context.Context, host string) ([]netip.Addr, error)) context.Context {
	return context.WithValue(ctx, resolverCtxKey{}, fn)
}

// ErrEgressDNS marks an in-scope host whose name did not resolve to any
// address: the policy allowed it, but there is nothing to connect to. It is not
// a scope refusal, and the proxy reports it as such (decision resolve_failed, HTTP
// 502, SOCKS host unreachable), so an agent does not mistake a host without a
// public address for one waiting on operator approval, or the reverse.
var ErrEgressDNS = errors.New("dns lookup failed")

// ErrEgressUpstream marks an allowed, resolved destination the proxy could not
// connect to (refused, timed out, unreachable).
var ErrEgressUpstream = errors.New("upstream connection failed")

// ErrEgressDenied marks a refusal of the destination itself: out of scope, on a
// deny rule or the never list, a protected network, or a scheme, port or ADB
// request the sandbox does not allow. Only this proves the policy said no. Any
// other error is a failure to reach a decision or to connect, and a client that
// read it as a refusal would report a scope denial for a target the policy never
// evaluated.
var ErrEgressDenied = errors.New("egress denied")

// ErrGateUnavailable is safe to show in place of a raw TargetCheck error.
var ErrGateUnavailable = errors.New("current Target Gate decision unavailable")

// egressDeniedError carries ErrEgressDenied while keeping the message the
// operator and the client already see, so wrapping a refusal changes nothing but
// its classification.
type egressDeniedError struct {
	msg string
	err error
}

func (e *egressDeniedError) Error() string { return e.msg }

func (e *egressDeniedError) Unwrap() error { return e.err }

func (e *egressDeniedError) Is(target error) bool { return target == ErrEgressDenied }

// deniedf builds a refusal of the destination. The message is rendered with
// fmt.Errorf so a %w renders the wrapped error rather than a formatting
// diagnostic, and the chain is kept so errors.As still finds it.
func deniedf(format string, args ...any) error {
	rendered := fmt.Errorf("egress denied: "+format, args...)
	return &egressDeniedError{msg: rendered.Error(), err: rendered}
}

// Egress audit decisions besides allow and deny.
const (
	EgressDecisionResolveFailed = "resolve_failed"
	EgressDecisionError         = "error"
	// EgressDecisionCancelled records a client-side cancellation/timeout of a
	// request or tunnel, not an upstream target failure. Target health ignores it.
	EgressDecisionCancelled = "cancelled"
	// EgressDecisionCaptureError records a failure of the recording-proxy capture
	// hop (dial or CONNECT handshake), not of the target behind it. The failure
	// stays visible in the audit log; target health ignores it.
	EgressDecisionCaptureError = "capture_error"
	// EgressDecisionBusy records a tunnel refused because the proxy already
	// relays its maximum. It is neither a scope refusal nor a target failure.
	EgressDecisionBusy = "proxy_busy"
)

var perimeterDNSResolver = net.Resolver{PreferGo: true, StrictErrors: true}

// resolve looks up the spelling DNS knows: Go's resolver does not map Unicode
// names. The final dot of an absolute name stays, so that it does not go through
// the search domains. That dot is looked for after the IDNA mapping too, which
// reads the Unicode full stops as dots and drops invisible characters.
func (p *EgressPolicy) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	host = toLowerFast(host)
	mapped, _ := idna.Lookup.ToASCII(host)
	rooted := strings.HasSuffix(host, ".") || strings.HasSuffix(mapped, ".")
	host = ScopeDomainASCII(host)
	if rooted && !strings.HasSuffix(host, ".") {
		host += "."
	}
	if p.Resolver != nil {
		return p.Resolver(ctx, host)
	}
	if fn, ok := ctx.Value(resolverCtxKey{}).(func(ctx context.Context, host string) ([]netip.Addr, error)); ok && fn != nil {
		return fn(ctx, host)
	}
	// Never let an unqualified DNS lookup try a configured search suffix.
	// Never accept a partial answer when either family fails.
	ips, err := managementnet.LookupBothFamilies(ctx, perimeterDNSResolver.LookupNetIP, strings.TrimSuffix(host, ".")+".")
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		out = append(out, ip.Unmap())
	}
	return out, nil
}

// ResolveAndCheck validates the destination before any connection. A domain
// must be in scope and all of its fresh DNS answers must be allowed; only then
// is one validated IP selected, preferring IPv4 for IPv4-only runner networks.
func (p *EgressPolicy) ResolveAndCheck(ctx context.Context, host string) (netip.Addr, error) {
	addr, _, err := p.checkTarget(ctx, host, 0)
	return addr, err
}

func (p *EgressPolicy) checkServices(ctx context.Context, host string, port int, answers []netip.Addr) error {
	if port == 0 { // host-only validation, never socket authorization
		return nil
	}
	if p.ServiceCheck != nil {
		if err := p.ServiceCheck(ctx, net.JoinHostPort(host, strconv.Itoa(port)), answers); err != nil {
			return deniedf("platform service destination or unavailable service inventory")
		}
	}
	// The worker cannot call the panel. Re-resolve trusted service names
	// on every check and compare to the exact target pins, including aliases.
	for _, service := range p.denyServices[port] {
		if service == canonicalDenyDomain(host, "exact_domain") {
			return deniedf("destination reserved for a platform service")
		}
		ip, err := netip.ParseAddr(service)
		reserved := []netip.Addr{ip}
		if err != nil {
			reserved, err = p.resolve(ctx, service)
			if err != nil || len(reserved) == 0 {
				return deniedf("platform service address unavailable")
			}
		}
		for _, addr := range reserved {
			if !addr.IsValid() || addr.Zone() != "" {
				return deniedf("platform service address unavailable")
			}
			for _, answer := range answers {
				if addr.Unmap() == answer.Unmap() {
					return deniedf("destination reserved for a platform service")
				}
			}
		}
	}
	return nil
}

func (p *EgressPolicy) resolveDestination(ctx context.Context, host string, port int) (netip.Addr, []netip.Addr, error) {
	h := strings.TrimSpace(host)
	ipLiteral := strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]")
	if ipLiteral {
		h = h[1 : len(h)-1]
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		if err := p.addressDenial(addr, port); err != nil {
			return addr.Unmap(), nil, err
		}
		if !p.ipInScopeCIDR(addr) {
			return addr.Unmap(), nil, deniedf("IP %s is not in task scope CIDRs%s", addr.Unmap(), egressScopeHint)
		}
		if err := p.checkServices(ctx, h, port, []netip.Addr{addr}); err != nil {
			return addr.Unmap(), nil, err
		}
		return addr.Unmap(), []netip.Addr{addr.Unmap()}, nil
	}
	if ipLiteral || managementnet.IsInternalName(h) {
		return netip.Addr{}, nil, deniedf("destination name is internal or invalid")
	}
	if r, hit := p.deniedDomain(h); hit {
		return netip.Addr{}, nil, deniedf("domain %q is %s", h, denyReason(r))
	}
	if !p.domainAllowed(h) {
		return netip.Addr{}, nil, deniedf("domain %q is not in task scope%s", h, egressScopeHint)
	}
	var addrs []netip.Addr
	var err error
	if pin := redirectFor(ctx, h, port); pin != nil && pin.used.CompareAndSwap(false, true) {
		// Recheck the live scope and services against exactly the answer
		// already checked for this hop. Reconnects do a fresh lookup.
		addrs = pin.answers
	} else {
		addrs, err = p.resolve(ctx, h)
	}
	if err != nil {
		// A resolver can include internal endpoints or credentials in its
		// errors. Keep the platform classification, not the underlying text.
		return netip.Addr{}, nil, fmt.Errorf("TARGET_RESOLVE_FAILED: %w for %q", ErrEgressDNS, h)
	}
	if len(addrs) == 0 {
		return netip.Addr{}, nil, fmt.Errorf("TARGET_RESOLVE_FAILED: %w for %q: no addresses", ErrEgressDNS, h)
	}

	validated := make([]netip.Addr, 0, len(addrs))
	preferred := addrs[0].Unmap()
	for _, addr := range addrs {
		if err := p.addressDenial(addr, port); err != nil {
			return addr.Unmap(), nil, err
		}
		addr = addr.Unmap()
		validated = append(validated, addr)
		if !preferred.Is4() && addr.Is4() {
			preferred = addr
		}
	}
	if err := p.checkServices(ctx, h, port, addrs); err != nil {
		return preferred, nil, err
	}
	return preferred, validated, nil
}

// Check enforces the policy on host:port without dialling: it logs a denial or
// resolve failure as DialPinned does and returns the address DialPinned would dial.
func (p *EgressPolicy) Check(ctx context.Context, host string, port int, protocol string) (netip.Addr, error) {
	addr, _, err := p.checkAddresses(ctx, host, port, protocol)
	return addr, err
}

// CheckAddresses enforces the same policy as Check. It returns the preferred
// address and the complete validated, unmapped answer for this connection,
// so the caller can use those exact addresses without resolving again.
// No address is returned when any check fails.
func (p *EgressPolicy) CheckAddresses(ctx context.Context, host string, port int, protocol string) (netip.Addr, []netip.Addr, error) {
	addr, answers, err := p.checkAddresses(ctx, host, port, protocol)
	if err != nil {
		return netip.Addr{}, nil, err
	}
	return addr, answers, nil
}

func (p *EgressPolicy) checkAddresses(ctx context.Context, host string, port int, protocol string) (netip.Addr, []netip.Addr, error) {
	if port <= 0 || port > 65535 {
		p.logDecision(host, port, "", protocol, "deny", 0)
		return netip.Addr{}, nil, deniedf("invalid port %d", port)
	}
	addr, answers, err := p.checkTarget(ctx, host, port)
	if err != nil {
		ipStr := ""
		if addr.IsValid() {
			ipStr = addr.String()
		}
		decision := "deny"
		if errors.Is(err, ErrEgressDNS) {
			decision = EgressDecisionResolveFailed
		} else if errors.Is(err, errReservedADB) {
			decision = "deny_adb"
		}
		p.logDecision(host, port, ipStr, protocol, decision, 0)
		return addr, nil, err
	}
	return addr, answers, nil
}

var errReservedADB = deniedf("address reserved for a platform service")

// checkTarget enforces the perimeter before any service-specific filter.
func (p *EgressPolicy) checkTarget(ctx context.Context, host string, port int) (netip.Addr, []netip.Addr, error) {
	current, err := p.current(ctx)
	if err != nil {
		return netip.Addr{}, nil, err
	}
	return current.resolveDestination(ctx, host, port)
}

// connectionTarget is mandatory for every proxy leg, including a handoff
// to the recorder. Check/CheckAddresses alone are only preflight checks.
func (p *EgressPolicy) connectionTarget(ctx context.Context, host string, port int, protocol string) (netip.Addr, error) {
	if p.TargetCheck == nil || ctx.Err() != nil {
		p.logDecision(host, port, "", protocol, "deny", 0)
		return netip.Addr{}, deniedf("%w", ErrGateUnavailable)
	}
	addr, answers, err := p.CheckAddresses(ctx, host, port, protocol)
	if err != nil {
		return netip.Addr{}, err
	}
	target := net.JoinHostPort(host, strconv.Itoa(port))
	if err := p.TargetCheck(ctx, target, answers); err != nil || ctx.Err() != nil {
		p.logDecision(host, port, addr.String(), protocol, "deny", 0)
		if ctx.Err() != nil || errors.Is(err, ErrGateUnavailable) {
			return netip.Addr{}, deniedf("%w", ErrGateUnavailable)
		}
		return netip.Addr{}, deniedf("destination lacks current Target Gate approval")
	}
	return addr, nil
}

// DialPinned enforces the policy, pins the resolved IP, and dials directly to that IP.
func (p *EgressPolicy) DialPinned(ctx context.Context, host string, port int, protocol string) (net.Conn, netip.Addr, error) {
	addr, err := p.connectionTarget(ctx, host, port, protocol)
	if err != nil {
		return nil, addr, err
	}
	conn, err := p.dialPinnedAddr(ctx, host, port, addr, protocol)
	if err != nil {
		return nil, addr, err
	}
	return conn, addr, nil
}

func (p *EgressPolicy) dialPinnedAddr(ctx context.Context, host string, port int, addr netip.Addr, protocol string) (net.Conn, error) {
	// Service lookups can outlive the interface inventory read during Check.
	if managementnet.IsNonPublic(addr) {
		p.logDecision(host, port, addr.String(), protocol, "deny", 0)
		return nil, deniedf("destination is local, internal, or otherwise non-public")
	}
	target := net.JoinHostPort(addr.String(), strconv.Itoa(port))
	dialFn := p.Dialer
	if dialFn == nil {
		d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		dialFn = d.DialContext
	}
	conn, err := dialFn(ctx, "tcp", target)
	if err != nil {
		decision := EgressDecisionError
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
			decision = EgressDecisionCancelled
		}
		p.logDecision(host, port, addr.String(), protocol, decision, 0)
		return nil, fmt.Errorf("egress: %w to %s: %w", ErrEgressUpstream, target, err)
	}
	return conn, nil
}

func (p *EgressPolicy) logDecision(host string, port int, ip, protocol, decision string, n int64) {
	if p.Logger != nil {
		p.Logger.Log(EgressLogEntry{
			TaskID:     p.TaskID,
			Host:       host,
			Port:       port,
			ResolvedIP: ip,
			Protocol:   protocol,
			Decision:   decision,
			Bytes:      n,
		})
	}
}

// CheckURL applies the same destination checks as DialPinned to an
// HTTP/HTTPS/WebSocket URL. It opens no connection; its caller must still
// check and pin at the actual dial boundary.
func (p *EgressPolicy) CheckURL(ctx context.Context, rawURL string) error {
	host, port, err := urlDestination(rawURL)
	if err != nil {
		return err
	}
	_, _, err = p.checkTarget(ctx, host, port)
	return err
}

type redirectAnswerKey struct{}

type redirectAnswer struct {
	host    string
	port    int
	answers []netip.Addr
	used    atomic.Bool
}

// CheckRedirect binds a single following socket to this checked response.
// The URL and request headers are not part of the approval evidence.
func (p *EgressPolicy) CheckRedirect(req *http.Request) error {
	host, port, err := urlDestination(req.URL.String())
	if err != nil {
		return err
	}
	_, answers, err := p.checkTarget(req.Context(), host, port)
	if err != nil {
		return err
	}
	pin := &redirectAnswer{host: ScopeDomainASCII(host), port: port, answers: answers}
	*req = *req.WithContext(context.WithValue(req.Context(), redirectAnswerKey{}, pin))
	return nil
}

func redirectFor(ctx context.Context, host string, port int) *redirectAnswer {
	pin, _ := ctx.Value(redirectAnswerKey{}).(*redirectAnswer)
	if pin == nil || pin.port != port || pin.host != ScopeDomainASCII(host) {
		return nil
	}
	return pin
}

// RedirectAnswers gives Target Gate the same complete answer used by the
// sandbox. It never grants permission to use a name or an address.
func RedirectAnswers(ctx context.Context, host string, port int) []netip.Addr {
	if pin := redirectFor(ctx, host, port); pin != nil && !pin.used.Load() {
		return append([]netip.Addr(nil), pin.answers...)
	}
	return nil
}

func urlDestination(rawURL string) (string, int, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", 0, deniedf("invalid URL")
	}
	defaultPort := 80
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		defaultPort = 443
	case "http", "ws":
	default:
		return "", 0, deniedf("unsupported URL scheme")
	}
	host, port, err := splitHostPortDefault(u.Host, defaultPort)
	if err != nil || host == "" {
		return "", 0, deniedf("URL has no valid destination")
	}
	return host, port, nil
}
