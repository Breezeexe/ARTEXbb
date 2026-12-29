package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"

	"github.com/Autumn-27/artex/sandbox"
)

// The HTTP clients the platform owns (WebFetch and the custom http tool)
// follow redirects. The hook and the rendered-URL gate decide on the URL a call
// names; a redirect sends the client to a URL nobody checked. RedirectCheck is
// the redirect policy of those clients: the client asks it before it follows
// each hop, and the hop goes through the same target decision as the call, on
// the URL the client is about to request: the asset block rules on that URL and
// on its target, before any lookup, then exemptions, resolution and pins.

// maxRedirects is the limit net/http applies to a client without a redirect
// policy. Setting a policy replaces it, so RedirectCheck restates it, with the
// same error text.
const maxRedirects = 10

// RedirectCheck returns the redirect policy (http.Client.CheckRedirect) of a
// platform-owned client run by the tool toolName. Everything it needs comes
// from the context of the request, which net/http keeps on every hop: the
// target scope of the session and the Interceptor that owns its gate.
//
// Each hop needs an approval even when interactive prompts are disabled.
//
// A hop no pin or exemption covers is not followed, and the policy never waits:
// the fetch has its own deadline, which a human decision does not fit in. The
// request row for the hop's target is found or created (it is durable, so an
// approval given later lets the retried call follow), and the call fails at
// once with TARGET_APPROVAL_PENDING. A block rule, a failed lookup or a hop
// whose target cannot be read fails the call with its block code, and opens no
// request.
func RedirectCheck(toolName string) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("stopped after 10 redirects")
		}
		ctx := req.Context()
		scope, err := connectionScope(ctx, true)
		if err != nil {
			return err
		}
		if len(via) == 0 {
			return errors.New(TargetGateUnavailable + ": missing redirect origin")
		}
		return checkRedirectHop(req, scope, toolName, via[len(via)-1].URL.String())
	}
}

type redirectPinKey struct{}

type redirectPin struct {
	answer preresolvedTarget
	used   atomic.Bool
}

// checkRedirectHop runs the gate decision on one hop, from the URL that
// redirected (from) to the URL the client will request (hop).
func checkRedirectHop(req *http.Request, scope TargetScope, toolName, from string) error {
	ctx, hop := req.Context(), req.URL.String()
	// Only the in-memory URL rule matcher gets the original path and query.
	// Approvals, audit rows and activity entries receive origins only.
	input, _ := json.Marshal(map[string]string{"url": redirectOrigin(hop), "redirect_from": redirectOrigin(from)})
	blocked := func(res TargetResult) error {
		return &redirectError{res: res, from: redirectOrigin(from), hop: redirectOrigin(hop), scope: scope.scopeName()}
	}
	t, err := urlTarget(hop)
	if err != nil {
		return blocked(undeterminedTarget(ctx, scope, toolName, input, "the target of the redirect could not be read"))
	}
	i := scope.Interceptor
	if i == nil {
		return blocked(TargetResult{Code: TargetGateUnavailable, Host: t.Host, Port: t.Port, Reason: "the session's target scope carries no gate"})
	}
	var origin string
	if o, err := urlTarget(from); err == nil {
		origin = o.String()
	}
	ctx = WithCall(ctx, toolName, input)
	c := &targetCheck{i: i, ctx: ctx, scope: scope, tool: toolName, input: input, urls: []string{hop}, redirectFrom: origin, fresh: true, direct: true}
	if ips := sandbox.RedirectAnswers(ctx, t.Host, t.Port); len(ips) != 0 {
		c.preresolved = &preresolvedTarget{host: t.Host, port: t.Port, ips: canonicalIPs(ips), source: "sandbox-redirect"}
	}
	if res := c.authorizeConnection(t); res.Code != "" {
		return blocked(res)
	}
	if t.Kind == TargetDomain && c.preresolved == nil {
		pin := &redirectPin{answer: preresolvedTarget{host: t.Host, port: t.Port, ips: c.checked[0].ips, source: "redirect"}}
		*req = *req.WithContext(context.WithValue(req.Context(), redirectPinKey{}, pin))
	}
	return nil
}

// Only the origin belongs in a refusal, never userinfo, path or query.
func redirectOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "unknown destination"
	}
	return u.Scheme + "://" + u.Host + "/"
}

// redirectError is what the client returns when a hop is not followed. Both
// tools hand the client error to the model as the tool result.
type redirectError struct {
	res              TargetResult
	from, hop, scope string
}

func (e *redirectError) Error() string {
	target := e.hop
	if e.res.Host != "" {
		target = targetName(TargetRequest{Host: e.res.Host, Port: e.res.Port})
	}
	msg := "[ARTEX platform control, not target defense] " + e.res.Code + ": " + e.from + " redirects to " + target
	if e.res.Code == TargetApprovalPending {
		return msg + ", which is not approved for " + e.scope + ". The redirect was not followed and an approval was requested. " +
			"Retry the same call after the approval. Do not fetch the redirect target directly or with another tool."
	}
	return msg + ": " + e.res.Reason + ". The redirect was not followed. Do not fetch the redirect target directly or with another tool."
}
