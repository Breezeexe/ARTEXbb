// Package targetgate is the transport-independent perimeter of Target Gate.
// Resolving a destination or matching a runner restriction never grants access.
// The authority over task grants and pins stays with intercept.TargetScope.
package targetgate

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/internal/managementnet"
	"golang.org/x/net/idna"
)

var (
	ErrNonPublic   = errors.New("internal or non-public destination")
	ErrResolve     = errors.New("indeterminate destination")
	ErrUnavailable = errors.New("current Target Gate decision unavailable")
	ErrScope       = errors.New("destination outside task scope")
)

// Scope is an additional upper bound, not an alternative to an approval.
// CIDRs constrain literals only; a name must match the domain scope itself.
type Scope struct {
	Domain func(string) bool
	CIDRs  []netip.Prefix
	Never  []netip.Prefix
}

// Hooks can only add refusals. No callback replaces the mandatory host
// and address checks, even for an operator-approved name.
type Policy struct {
	Scope        *Scope
	DenyName     func(string) error
	DenyIP       func(netip.Addr, int) error
	BeforeLookup func(context.Context, string) error
}

type Lookup func(context.Context, string) ([]netip.Addr, error)
type Approval func(context.Context, string, []netip.Addr) error

// DNS queries both families with an absolute name. A local resolver search
// suffix must not change an external destination.
func DNS(lookup func(context.Context, string, string) ([]netip.Addr, error)) Lookup {
	return func(ctx context.Context, host string) ([]netip.Addr, error) {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil || lookup == nil {
			return nil, ErrResolve
		}
		return managementnet.LookupBothFamilies(ctx, lookup, strings.TrimSuffix(ascii, ".")+".")
	}
}

func contains(prefixes []netip.Prefix, ip netip.Addr) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

// CheckHeader applies explicit block rules to virtual-host test data, not
// the socket perimeter. An internal Host value grants no connection rights;
// the actual destination must separately pass Resolve and CheckSocket.
func (p Policy) CheckHeader(host string, port int) error {
	if ip, err := netip.ParseAddr(host); err == nil {
		if p.DenyIP != nil {
			return p.DenyIP(ip.Unmap(), port)
		}
		return nil
	}
	if p.DenyName != nil {
		if err := p.DenyName(host); err != nil {
			return err
		}
	}
	return nil
}

// CheckName checks the declaration without looking anything up.
func (p Policy) CheckName(host string) error {
	if managementnet.IsInternalName(host) {
		return ErrNonPublic
	}
	if err := p.CheckHeader(host, 0); err != nil {
		return err
	}
	if p.Scope != nil && (p.Scope.Domain == nil || !p.Scope.Domain(host)) {
		return ErrScope
	}
	return nil
}

// CheckIP also applies to every answer in a DNS response. Never unmap an
// address before checking it: that would drop the zone on mapped IPv4.
func (p Policy) CheckIP(ip netip.Addr, port int) error {
	if managementnet.IsNonPublic(ip) || p.Scope != nil && contains(p.Scope.Never, ip.Unmap()) {
		return ErrNonPublic
	}
	if p.DenyIP != nil {
		return p.DenyIP(ip.Unmap(), port)
	}
	return nil
}

func (p Policy) CheckLiteral(ip netip.Addr, port int) error {
	if err := p.CheckIP(ip, port); err != nil {
		return err
	}
	if p.Scope != nil && !contains(p.Scope.CIDRs, ip.Unmap()) {
		return ErrScope
	}
	return nil
}

// AddressError retains the address for internal audit, not the public message.
type AddressError struct {
	IP  netip.Addr
	Err error
}

func (e *AddressError) Error() string { return e.Err.Error() }
func (e *AddressError) Unwrap() error { return e.Err }

func (p Policy) CheckAnswers(answers []netip.Addr, port int) error {
	if len(answers) == 0 {
		return ErrResolve
	}
	for _, ip := range answers {
		if err := p.CheckIP(ip, port); err != nil {
			return &AddressError{IP: ip, Err: err}
		}
	}
	return nil
}

// Resolve is preflight only. A host-only check uses port 0 and cannot open
// a socket. Never filter a bad address out of an otherwise usable answer.
func (p Policy) Resolve(ctx context.Context, host string, port int, lookup Lookup) ([]netip.Addr, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if port < 0 || port > 65535 {
		return nil, ErrResolve
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if err := p.CheckLiteral(ip, port); err != nil {
			return nil, &AddressError{IP: ip, Err: err}
		}
		return []netip.Addr{ip.Unmap()}, nil
	}
	if err := p.CheckName(host); err != nil {
		return nil, err
	}
	if p.BeforeLookup != nil {
		if err := p.BeforeLookup(ctx, host); err != nil {
			return nil, err
		}
	}
	if lookup == nil {
		return nil, ErrResolve
	}
	ips, err := lookup(ctx, host)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, ErrResolve
	}
	answers := slices.Clone(ips)
	if err := p.CheckAnswers(answers, port); err != nil {
		return nil, err
	}
	for i, ip := range answers {
		answers[i] = ip.Unmap()
	}
	return answers, nil
}

// CheckSocket is called for each attempt, including retries. The live
// decision must cover the same complete answer, not a mutable subset.
// Recheck all interface addresses after a potentially blocking decision.
func (p Policy) CheckSocket(ctx context.Context, host string, port int, answers []netip.Addr, check Approval) error {
	if check == nil || port <= 0 || port > 65535 {
		return ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if len(answers) != 1 || ip.Unmap() != answers[0].Unmap() {
			return ErrResolve
		}
		if err := p.CheckLiteral(ip, port); err != nil {
			return err
		}
	} else if err := p.CheckName(host); err != nil {
		return err
	}
	if err := p.CheckAnswers(answers, port); err != nil {
		return err
	}
	if err := CheckDecision(ctx, host, port, answers, check); err != nil {
		return err
	}
	return p.CheckAnswers(answers, port)
}

// CheckDecision gives a policy reader a private copy. Both a reservation
// veto and an approval must concern the original, unmodified answer.
func CheckDecision(ctx context.Context, host string, port int, answers []netip.Addr, check Approval) error {
	if check == nil || ctx.Err() != nil {
		return ErrUnavailable
	}
	decision := slices.Clone(answers)
	if err := check(ctx, net.JoinHostPort(host, strconv.Itoa(port)), decision); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !slices.Equal(decision, answers) {
		return ErrUnavailable
	}
	return nil
}
