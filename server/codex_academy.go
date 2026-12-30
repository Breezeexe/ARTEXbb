package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/internal/codexaccount"
)

const codexAcademyTool = "WebFetch"

var errAcademyScope = errors.New("Academy scope unavailable")

type academyScopeTransport struct {
	base   *http.Transport
	scope  intercept.TargetScope
	active *atomic.Bool
}

// No pooled connection can outlive a policy/session decision. The central
// pinned dialer runs on every request, independently of model/tool arguments.
func (t academyScopeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !t.active.Load() || !academyURL(r.URL) || t.scope.CheckPolicy(r.Context()) != nil {
		return nil, errAcademyScope
	}
	input, _ := json.Marshal(map[string]string{"url": r.URL.String()})
	targets, blocked := t.scope.Interceptor.CheckTargets(r.Context(), t.scope, codexAcademyTool, input)
	if blocked.Code != "" || len(targets) != 0 {
		return nil, errAcademyScope
	}
	return t.base.RoundTrip(r.Clone(intercept.WithTargetScope(r.Context(), t.scope)))
}

func academyURL(u *url.URL) bool {
	origin, _ := url.Parse(codexaccount.AcademyOrigin)
	return u != nil && u.Scheme == "https" && u.Host == origin.Host && u.User == nil && u.Fragment == "" && u.Opaque == ""
}

// This factory is reachable only after a strict, same-origin authenticated
// operator POST with authorize:true and a fresh model catalogue check. Neither
// the model nor target content can create or expand this one-use approval.
func (s *Server) codexAcademyClient(r *http.Request, authorize func() (int64, error)) func(context.Context) (*http.Client, func() error, error) {
	return func(ctx context.Context) (*http.Client, func() error, error) {
		if s.m == nil || s.m.pg == nil || s.m.interceptor == nil {
			return nil, nil, errAcademyScope
		}
		if _, err := authorize(); err != nil || ctx.Err() != nil {
			return nil, nil, errAcademyScope
		}
		conv, release, err := s.m.pg.CreateCodexAcademyConversation(ctx)
		if err != nil {
			return nil, nil, errAcademyScope
		}
		var active atomic.Bool
		active.Store(true)
		transport := &http.Transport{Proxy: nil, DialContext: intercept.PinnedDialer(codexAcademyTool, true), TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second, DisableKeepAlives: true, ForceAttemptHTTP2: false}
		cleanup := func() error {
			active.Store(false)
			transport.CloseIdleConnections()
			return release()
		}
		scope := intercept.TargetScope{ConversationID: conv.ID, Enabled: active.Load, Interceptor: s.m.interceptor, PolicyCheck: func(ctx context.Context) error {
			if !active.Load() || ctx.Err() != nil {
				return errAcademyScope
			}
			if _, err := authorize(); err != nil {
				return errAcademyScope
			}
			return s.m.pg.CheckConversationPolicy(ctx, conv.ID)
		}}
		fail := func() (*http.Client, func() error, error) { cleanup(); return nil, nil, errAcademyScope }
		origin, _ := url.Parse(codexaccount.AcademyOrigin)
		input, _ := json.Marshal(map[string]string{"url": codexaccount.AcademyOrigin + "/"})
		targets, blocked := s.m.interceptor.CheckTargets(ctx, scope, codexAcademyTool, input)
		if blocked.Code != "" || len(targets) != 1 || targets[0].Host != origin.Host || targets[0].Port != 443 {
			return fail()
		}
		requested := s.m.interceptor.RequestTargets(ctx, scope, codexAcademyTool, input, targets, nil)
		if requested.Code != intercept.TargetApprovalPending || requested.PendingID <= 0 {
			return fail()
		}
		pending, err := s.m.pg.GetInterceptPending(requested.PendingID)
		key, keyErr := s.m.pg.TargetRequestKey(requested.PendingID)
		if err != nil || keyErr != nil || key != origin.Host+":443" || pending == nil || pending.ConversationID == nil || *pending.ConversationID != conv.ID || pending.TaskID != nil || pending.Status != "pending" || scope.CheckPolicy(ctx) != nil {
			return fail()
		}
		if s.m.interceptor.Decide(requested.PendingID, true, s.approver(r), clientIP(r, s.trustedProxies)) != nil {
			return fail()
		}
		jar, err := cookiejar.New(nil)
		if err != nil {
			return fail()
		}
		client := &http.Client{Timeout: 20 * time.Second, Jar: jar, Transport: academyScopeTransport{transport, scope, &active}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !academyURL(req.URL) {
				return errAcademyScope
			}
			// net/http keeps the original unscoped request for redirects; explicitly
			// rebind the same persisted scope before invoking the shared hop evaluator.
			*req = *req.WithContext(intercept.WithTargetScope(req.Context(), scope))
			return intercept.RedirectCheck(codexAcademyTool)(req, via)
		}}
		return client, cleanup, nil
	}
}
