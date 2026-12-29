package intercept

import (
	"context"
	"errors"
	"net/netip"
	"slices"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/managementnet"
)

// TargetNonPublic is final: neither approval nor a scope change may open a
// platform service or a non-public destination. Never include a raw URL,
// command, or resolver error in a refusal.
const TargetNonPublic = "TARGET_NON_PUBLIC"

const externalReason = "external actions require a public destination; internal, service and indeterminate destinations are blocked"

func (t Target) nonPublic() bool {
	switch t.Kind {
	case TargetDomain:
		return managementnet.IsInternalName(t.Host)
	case TargetIP:
		a, err := netip.ParseAddr(t.Host)
		return err != nil || managementnet.IsNonPublic(a)
	case TargetCIDR:
		p, err := netip.ParsePrefix(t.Host)
		return err != nil || managementnet.IsNonPublicPrefix(p)
	}
	return true
}

func nonPublicAnswers(ips []string) bool {
	for _, raw := range ips {
		ip, err := netip.ParseAddr(raw)
		if err != nil || managementnet.IsNonPublic(ip) {
			return true
		}
	}
	return len(ips) == 0
}

// CheckExternalTargets is the non-optional, DNS-free part of the tool guard.
// DNS must never be attempted here for a name not yet approved. The dialer
// and sandbox check every actual answer before a connection is opened.
func (i *Interceptor) CheckExternalTargets(tool string, input []byte) TargetResult {
	if inner, params, ok := UnwrapExtraTool(tool, input); ok {
		tool, input = inner, params
	}
	if tool == "WebFetch" {
		t, err := urlTarget(declaredFields(input).URL)
		if err != nil {
			return TargetResult{Code: TargetGateUnavailable, Reason: "invalid external destination"}
		}
		return i.checkExternal([]Target{t})
	}
	return i.checkExternal(ExtractTargets(tool, input))
}

func (i *Interceptor) checkExternal(targets []Target) TargetResult {
	if len(targets) == 0 {
		return TargetResult{}
	}
	services, err := i.ServiceEndpoints()
	if err != nil {
		return TargetResult{Code: TargetGateUnavailable, Reason: "service inventory unavailable"}
	}
	for _, t := range targets {
		if t.nonPublic() || t.isService(services) {
			return TargetResult{Code: TargetNonPublic, Reason: externalReason}
		}
	}
	return TargetResult{}
}

// Only a standalone client without a scope has no service provider. An
// installed interceptor must distinguish an empty inventory from a missing one.
func (i *Interceptor) dialServices() ([]db.TargetExemption, *dialError) {
	services, err := i.ServiceEndpoints()
	if err != nil || i != nil && services == nil {
		return nil, &dialError{code: TargetGateUnavailable, target: "destination", reason: "service inventory unavailable"}
	}
	return services, nil
}

// externalAddrs is the address check for transports without interactive
// approval. It returns literals only, never a name for a second lookup.
func (i *Interceptor) externalAddrs(ctx context.Context, t Target) ([]string, error) {
	scope, _ := TargetScopeFromContext(ctx)
	if err := scope.CheckPolicy(ctx); err != nil {
		return nil, &dialError{code: TargetGateUnavailable, target: "destination", reason: err.Error()}
	}
	denied := &dialError{code: TargetNonPublic, target: "destination", reason: externalReason}
	services, refusal := i.dialServices()
	if refusal != nil {
		return nil, refusal
	}
	if t.nonPublic() || t.isService(services) {
		return nil, denied
	}
	var ips []string
	var err error
	if t.Kind == TargetIP {
		ips = []string{t.Host}
	} else if i != nil && i.resolve != nil {
		var res resolution
		res, err = i.resolve.lookup(ctx, t.Host, true)
		ips = res.ips
	} else {
		var answers []netip.Addr
		answers, err = (systemResolver{}).LookupIPs(ctx, t.Host)
		ips = canonicalIPs(answers)
	}
	if err != nil || len(ips) == 0 {
		return nil, &dialError{code: TargetResolveFailed, target: t.String(), reason: "could not resolve a public destination"}
	}
	if nonPublicAnswers(ips) {
		return nil, denied
	}
	if t.Kind == TargetIP {
		if i.serviceAddress(ctx, services, t.Port, ips) {
			return nil, denied
		}
	} else if err := i.checkReservations(ctx, t, ips); err != nil {
		return nil, err
	}
	return ips, nil
}

func (c *targetCheck) blockInternal(ct *checkedTarget) ([]TargetRequest, TargetResult) {
	return c.block(TargetNonPublic, "non_public", ct, externalReason)
}

func (t Target) isService(services []db.TargetExemption) bool {
	return slices.ContainsFunc(services, func(e db.TargetExemption) bool {
		return e.Host == t.Host && e.Port == t.Port
	})
}

func (ex exemptions) isService(t Target) bool {
	return ex.derived[db.TargetKey(t.Host, t.Port)]
}

// CheckServiceDestination applies the server's service reservations to a
// transport which has already checked and pinned its own public DNS answers.
// Never re-resolve the caller's name in place of checking those exact IPs.
func (i *Interceptor) CheckServiceDestination(ctx context.Context, address string, ips []netip.Addr) error {
	t, err := parseTargetAddr(address)
	if err != nil || len(ips) == 0 {
		return errors.New("indeterminate destination")
	}
	if i == nil {
		return errors.New("service inventory unavailable")
	}
	scope, _ := TargetScopeFromContext(ctx)
	if err := scope.CheckPolicy(ctx); err != nil {
		return err
	}
	if refusal := i.checkReservations(ctx, t, canonicalIPs(ips)); refusal != nil {
		return errors.New(refusal.reason)
	}
	return nil
}

// A scope without a working store cannot authorize a destination. New(nil)
// is used by standalone clients that do not have a target database.
func (i *Interceptor) hasTargetStore() bool {
	if i == nil || i.targets == nil {
		return false
	}
	store, dbBacked := i.targets.(dbTargetStore)
	return !dbBacked || store.d != nil
}

// AllowsPinnedDestination reports whether the whole answer is covered.
func (s TargetScope) AllowsPinnedDestination(ctx context.Context, tool, address string, answers []netip.Addr) bool {
	return s.CheckPinnedDestination(ctx, tool, address, answers) == nil
}

// CheckPinnedDestination applies the same direct-connection gate to a
// transport that owns its DNS pins. Never prompt, re-resolve the target,
// or accept a previously approved subset of its answers.
func (s TargetScope) CheckPinnedDestination(ctx context.Context, tool, address string, answers []netip.Addr) error {
	t, err := parseTargetAddr(address)
	if err != nil {
		return &dialError{code: TargetGateUnavailable, target: "destination", reason: "invalid connection address"}
	}
	return s.checkPinned(ctx, tool, t, canonicalIPs(answers))
}

func (s TargetScope) checkPinned(ctx context.Context, tool string, t Target, ips []string) error {
	if nonPublicAnswers(ips) || t.Kind == TargetIP && (len(ips) != 1 || ips[0] != t.Host) {
		return &dialError{code: TargetNonPublic, target: "destination", reason: externalReason}
	}
	check := targetCheck{
		i: s.Interceptor, ctx: ctx, scope: s, tool: tool, fresh: true, direct: true,
		preresolved: &preresolvedTarget{host: t.Host, port: t.Port, ips: ips, source: "transport"},
	}
	pending, result := check.run([]Target{t})
	if result.Code != "" {
		return &dialError{code: result.Code, target: "destination", reason: result.Reason}
	}
	if len(pending) != 0 {
		return &dialError{code: targetNotApproved, target: "destination", reason: "no current approval for this destination"}
	}
	if refusal := s.Interceptor.checkSocket(WithTargetScope(ctx, s), t, ips); refusal != nil {
		return refusal
	}
	return nil
}

// A target lookup or earlier connection attempt may have outlived the
// service inventory. Re-read reservations, never the target's pinned IPs.
func (i *Interceptor) checkReservations(ctx context.Context, t Target, ips []string) *dialError {
	services, refusal := i.dialServices()
	if refusal != nil {
		return refusal
	}
	if t.isService(services) || i.serviceAddress(ctx, services, t.Port, ips) {
		return &dialError{code: TargetNonPublic, target: "destination", reason: externalReason}
	}
	return nil
}

// serviceAddress compares the checked answers with the socket(s) reserved
// by configured services. A different DNS name does not change ownership.
// Resolve only trusted configuration, never an unapproved target here.
func (i *Interceptor) serviceAddress(ctx context.Context, services []db.TargetExemption, port int, ips []string) bool {
	for _, service := range services {
		if service.Port != port {
			continue
		}
		if slices.Contains(ips, service.Host) {
			return true
		}
		if _, err := netip.ParseAddr(service.Host); err == nil {
			continue
		}
		if i == nil || i.resolve == nil {
			return true
		}
		answer, err := i.resolve.lookup(ctx, service.Host, true)
		if err != nil || len(answer.ips) == 0 {
			return true
		}
		for _, addr := range answer.ips {
			if slices.Contains(ips, addr) {
				return true
			}
		}
	}
	return false
}
