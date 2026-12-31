package intercept

import (
	"context"
	"encoding/json"
)

// LookupAllowed decides whether the panel may resolve host, a name it looks up
// on its own outside a tool call (the DNS lookup of asset enrichment), for the
// target scope ctx carries. A lookup leaves the panel through its resolver,
// past the sandbox egress boundary, so it follows the gate's rule for
// resolving a name (targetCheck.run): no asset block rule matches the name,
// and a stored exemption on the name on any of its ports, an operator-approved
// egress grant of the task or an active pin of the scope on any port of it
// approves it. A lookup has no port: an exemption on host:port already lets
// the gate resolve the name for a call to that port, so it approves the
// lookup on any port, as a pin does; a connection still needs the exemption
// on its exact host and port. A derived exemption does not approve a lookup.
// A name nothing approved is refused; no approval request is opened and
// nothing is logged as a gate decision.
//
// Everything is read when it is called, so a caller that queues the lookup
// decides when the lookup runs: a pin or grant revoked in between stops it.
//
// It fails closed like PinnedDialer for a scoped client: a nil context, a
// context without a target scope and a scope without its gate are refused.
// Turning off interactive prompts never grants permission to use DNS.
func LookupAllowed(ctx context.Context, host string) error {
	return lookupPermission(ctx, "", host, 0)
}

// PrepareTargetLookup is for an interactive client that resolves its own
// target. An unknown name can be submitted for approval, but neither a
// pending request nor a disabled prompt permits DNS.
func PrepareTargetLookup(ctx context.Context, tool, host string, port int) error {
	if port <= 0 || port > 65535 {
		return lookupRefused(TargetGateUnavailable, "destination", "invalid connection port")
	}
	return lookupPermission(ctx, tool, host, port)
}

func lookupPermission(ctx context.Context, tool, host string, port int) error {
	if ctx == nil {
		return lookupRefused(TargetGateUnavailable, host, "no target scope reached the lookup")
	}
	kind, h, valid := normalizeHost(host, false)
	if !valid || kind != TargetDomain || (Target{Kind: kind, Host: h}).nonPublic() {
		return lookupRefused(TargetNonPublic, "destination", externalReason)
	}
	scope, ok := TargetScopeFromContext(ctx)
	if err := scope.CheckPolicy(ctx); err != nil {
		return lookupRefused(TargetGateUnavailable, host, err.Error())
	}
	switch {
	case !ok:
		return lookupRefused(TargetGateUnavailable, host, "no target scope reached the lookup")
	case !scope.Interceptor.hasTargetStore():
		return lookupRefused(TargetGateUnavailable, host, "the target scope carries no gate")
	}
	i := scope.Interceptor
	if err := i.checkProgramTarget(ctx, scope, h, nil); err != nil {
		return lookupRefused(TargetRuleBlocked, h, "Destination is outside the current program policy scope.")
	}
	c := &targetCheck{i: i, ctx: ctx, scope: scope, tool: tool}
	var err error
	if c.ref, err = scope.ref(); err != nil {
		return lookupRefused(TargetGateUnavailable, h, "invalid target scope")
	}
	ct := &checkedTarget{Target: Target{Kind: kind, Host: h, Port: port}}
	rules, err := i.targets.BlockRules(c.ref)
	if err != nil {
		return lookupRefused(TargetGateUnavailable, h, "the asset rules could not be read")
	}
	if rule, hit := blockRule(rules, ct); hit {
		return lookupRefused(TargetRuleBlocked, h, "an asset rule blocks it. "+rule.Reason())
	}
	ex, err := i.loadExemptions()
	if err != nil {
		return lookupRefused(TargetGateUnavailable, h, "the exemption list could not be read")
	}
	grants, err := i.targets.EgressGrants(c.ref)
	if err != nil {
		return lookupRefused(TargetGateUnavailable, h, "the egress grants could not be read")
	}
	approved, err := c.nameApproved(ct, ex, grants)
	if err != nil {
		return lookupRefused(TargetGateUnavailable, h, "the pins could not be read")
	}
	if ex.isService(ct.Target) || port != 0 && ex.services == nil {
		return lookupRefused(TargetNonPublic, h, externalReason)
	}
	if !approved && (port != 0 || !ex.storedName[h]) {
		if port != 0 {
			c.input, _ = json.Marshal(map[string]string{"dial": ct.Target.String()})
			c.ctx = WithCall(ctx, tool, c.input)
			res := c.requestConnection(ct, TargetRequest{Host: h, Port: port, Kind: kind, Reason: "no_pin"})
			return &dialError{code: res.Code, target: ct.Target.String(), reason: res.Reason}
		}
		return lookupRefused(targetNotApproved, h, "it is not approved for "+scope.scopeName())
	}
	return nil
}

// targetNotApproved: a name the panel would resolve on its own is not
// approved for the scope (LookupAllowed).
const targetNotApproved = "TARGET_NOT_APPROVED"

func lookupRefused(code, host, reason string) error {
	return &dialError{code: code, target: host, reason: reason, lookup: true}
}
