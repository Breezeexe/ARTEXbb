package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"github.com/Autumn-27/artex/db"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/internal/codexaccount"
)

const codexAcademyTool = "WebFetch"

type academyScopeTransport struct {
	base   *http.Transport
	scope  intercept.TargetScope
	active *atomic.Bool
}

// No pooled connection can outlive a policy/session decision. The central
// pinned dialer runs on every request, independently of model/tool arguments.
func (t academyScopeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !t.active.Load() || !academyURL(r.URL) || t.scope.CheckPolicy(r.Context()) != nil {
		return nil, codexaccount.AcademyError("target_check", "denied", 0, false)
	}
	input, _ := json.Marshal(map[string]string{"url": r.URL.String()})
	targets, blocked := t.scope.Interceptor.CheckTargets(intercept.WithDirectHop(r.Context()), t.scope, codexAcademyTool, input)
	if blocked.Code != "" || len(targets) != 0 {
		return nil, codexaccount.AcademyError("target_check", "denied", 0, false)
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
			return nil, nil, codexaccount.AcademyError("configuration", "unavailable", 0, false)
		}
		if _, err := authorize(); err != nil || ctx.Err() != nil {
			return nil, nil, codexaccount.AcademyError("authorize", "denied", 0, false)
		}
		conv, release, err := s.m.pg.CreateCodexAcademyConversation(ctx)
		if err != nil {
			return nil, nil, codexaccount.AcademyError("create_scope", "storage", 0, false)
		}
		var active atomic.Bool
		active.Store(true)
		transport := &http.Transport{Proxy: nil, DialContext: intercept.PinnedDialerVia(codexAcademyTool, true, s.codexAcademyDialer()), TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: s.academyRootCAs}, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second, DisableKeepAlives: true, ForceAttemptHTTP2: false}
		cleanup := func() error {
			active.Store(false)
			transport.CloseIdleConnections()
			return release()
		}
		scope := intercept.TargetScope{ConversationID: conv.ID, Enabled: active.Load, Interceptor: s.m.interceptor, PolicyCheck: func(ctx context.Context) error {
			if !active.Load() || ctx.Err() != nil {
				return db.ErrTaskPolicy
			}
			if _, err := authorize(); err != nil {
				return db.ErrTaskPolicy
			}
			return s.m.pg.CheckConversationPolicy(ctx, conv.ID)
		}}
		fail := func(stage, code string) (*http.Client, func() error, error) {
			released := cleanup() == nil
			return nil, nil, codexaccount.AcademyError(stage, code, 0, released)
		}
		origin, _ := url.Parse(codexaccount.AcademyOrigin)
		input, _ := json.Marshal(map[string]string{"url": codexaccount.AcademyOrigin + "/"})
		targets, blocked := s.m.interceptor.CheckTargets(intercept.WithDirectHop(ctx), scope, codexAcademyTool, input)
		if blocked.Code != "" || len(targets) != 1 || targets[0].Host != origin.Host || targets[0].Port != 443 {
			return fail("target_check", "denied")
		}
		requested := s.m.interceptor.RequestTargets(ctx, scope, codexAcademyTool, input, targets, nil)
		if requested.Code != intercept.TargetApprovalPending || requested.PendingID <= 0 {
			return fail("target_request", "storage")
		}
		pending, err := s.m.pg.GetInterceptPending(requested.PendingID)
		key, keyErr := s.m.pg.TargetRequestKey(requested.PendingID)
		if err != nil || keyErr != nil || key != origin.Host+":443" || pending == nil || pending.ConversationID == nil || *pending.ConversationID != conv.ID || pending.TaskID != nil || pending.Status != "pending" || scope.CheckPolicy(ctx) != nil {
			return fail("pending_validate", "policy")
		}
		if err := s.m.interceptor.Decide(requested.PendingID, true, s.approver(r), clientIP(r, s.trustedProxies)); err != nil {
			code := "denied"
			if errors.Is(err, db.ErrTaskPolicy) {
				code = "policy"
			}
			if errors.Is(err, db.ErrTargetPinEmpty) {
				code = "dns"
			}
			return fail("target_approval", code)
		}
		jar, err := cookiejar.New(nil)
		if err != nil {
			return fail("client", "unavailable")
		}
		client := &http.Client{Timeout: 20 * time.Second, Jar: jar, Transport: academyScopeTransport{transport, scope, &active}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !academyURL(req.URL) {
				return codexaccount.AcademyError("home_http", "redirect", 0, false)
			}
			// net/http keeps the original unscoped request for redirects; explicitly
			// rebind the same persisted scope before invoking the shared hop evaluator.
			*req = *req.WithContext(intercept.WithTargetScope(req.Context(), scope))
			return intercept.RedirectCheck(codexAcademyTool)(req, via)
		}}
		return client, cleanup, nil
	}
}

// A blackholed first address must not consume the whole HTTP budget before
// the shared pinned dialer can try another already-approved public address.
func (s *Server) codexAcademyDialer() func(context.Context, string, string) (net.Conn, error) {
	dial := s.academyDialContext
	if dial == nil {
		dial = (&net.Dialer{KeepAlive: -1}).DialContext
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		return dial(ctx, network, address)
	}
}
