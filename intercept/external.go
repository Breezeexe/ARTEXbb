package intercept

import (
	"context"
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
	var services []db.TargetExemption
	if i != nil {
		services = i.DerivedExemptions()
	}
	for _, t := range targets {
		if t.nonPublic() || slices.ContainsFunc(services, func(e db.TargetExemption) bool { return e.Host == t.Host && e.Port == t.Port }) {
			return TargetResult{Code: TargetNonPublic, Reason: externalReason}
		}
	}
	return TargetResult{}
}

// externalAddrs is the address check for transports without interactive
// approval. It returns literals only, never a name for a second lookup.
func (i *Interceptor) externalAddrs(ctx context.Context, t Target) ([]string, error) {
	denied := &dialError{code: TargetNonPublic, target: "destination", reason: externalReason}
	if i.checkExternal([]Target{t}).Code != "" {
		return nil, denied
	}
	if t.Kind == TargetIP {
		return []string{t.Host}, nil
	}
	var ips []string
	var err error
	if i != nil && i.resolve != nil {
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
	return ips, nil
}

func (c *targetCheck) blockInternal(ct *checkedTarget) ([]TargetRequest, TargetResult) {
	return c.block(TargetNonPublic, "non_public", ct, externalReason)
}

func (ex exemptions) isService(t Target) bool {
	return ex.derived[db.TargetKey(t.Host, t.Port)]
}
