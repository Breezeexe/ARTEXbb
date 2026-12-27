package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/Autumn-27/artex/egress"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
	actool "github.com/Autumn-27/norma/tool"
)

// Every WebFetch connection is pinned, including the upstream of a
// registered recorder. A failed proxy must never trigger a direct retry.
func withWebFetch(ctx context.Context, tools []actool.CoreTool, proxy, caCert string) []actool.CoreTool {
	_, scoped := intercept.TargetScopeFromContext(ctx)
	hop := SandboxProxyHop(proxy)
	dialer := intercept.PinnedDialer("WebFetch", scoped)
	checkRedirect := intercept.RedirectCheck("WebFetch")
	var policyFn func(context.Context) *sandbox.EgressPolicy
	if SandboxRequired() {
		policyFn = func(callCtx context.Context) *sandbox.EgressPolicy {
			if _, ok := SandboxRunInfoFromContext(callCtx); ok {
				return SandboxEgressPolicy(callCtx)
			}
			return SandboxEgressPolicy(ctx)
		}
		dialer = sandboxScopeDialContextDynamic("WebFetch", policyFn, "", dialer)
		checkRedirect = sandboxRedirectCheckDynamic(policyFn, checkRedirect)
	} else if caCert != "" {
		if taskID := recordingProxyTaskID(ctx, nil); taskID != "" {
			proxy = RecordingProxyTaskURLFor(proxy, taskID, false)
		}
	}
	if proxy != "" {
		dialer = RecordingProxyDialer("WebFetch", hop, scoped, policyFn)
	}
	dialer = trackWebFetchDialRefusal(dialer)
	checkRedirect = trackWebFetchRedirectRefusal(checkRedirect)
	direct := proxy == "" && caCert == ""
	webFetch := actool.NewWebFetch(actool.WebFetchConfig{Proxy: proxy, CACert: caCert, DisableDirectRetry: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer(ctx, network, addr)
			if _, blocked := intercept.IsTargetBlocked(err); blocked || errors.Is(err, sandbox.ErrEgressDNS) || errors.Is(err, sandbox.ErrEgressDenied) {
				rememberFetchRefusal(ctx, err)
			}
			return conn, err
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if direct && hasEnvironmentProxy(req.URL) {
				rememberFetchRefusal(req.Context(), errUnverifiedProxy)
				return errUnverifiedProxy
			}
			err := checkRedirect(req, via)
			rememberFetchRefusal(req.Context(), err)
			return err
		},
	})
	var wrapped actool.CoreTool = guardedFetch{CoreTool: governedFetch{webFetch}, direct: direct, unverified: proxy != "" && hop == ""}
	if SandboxRequired() {
		wrapped = &sandboxScopeWebFetchTool{CoreTool: wrapped, policyFn: policyFn}
	}
	return append(tools[:len(tools):len(tools)], wrapped)
}

// The upstream HTTP client includes request and redirect URLs in its error
// text. Keep the actual policy decision separately; do not parse that text
// or trust a URL to distinguish a refusal from other transport errors.
type fetchRefusalKey struct{}

func rememberFetchRefusal(ctx context.Context, err error) {
	if ch, ok := ctx.Value(fetchRefusalKey{}).(chan error); ok && err != nil {
		select {
		case ch <- err:
		default:
		}
	}
}

var errUnverifiedProxy = errors.New(intercept.TargetNonPublic + ": unverified proxy destination")

// With no explicit proxy or CA the underlying client inherits the environment.
func hasEnvironmentProxy(u *url.URL) bool {
	proxy, err := http.ProxyFromEnvironment(&http.Request{URL: u})
	return err != nil || proxy != nil
}

type guardedFetch struct {
	actool.CoreTool
	direct, unverified bool
}

func (f guardedFetch) Call(ctx context.Context, input json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	var in struct{ URL string }
	if json.Unmarshal(input, &in) != nil {
		return actool.Errorf("invalid WebFetch request"), nil
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.Hostname() == "" {
		return actool.Errorf("invalid WebFetch destination"), nil
	}
	scope, _ := intercept.TargetScopeFromContext(ctx)
	if res := scope.Interceptor.CheckExternalTargets("WebFetch", input); res.Code != "" {
		return actool.Errorf(res.Code + ": " + res.Reason), nil
	}
	if f.unverified || (f.direct && hasEnvironmentProxy(u)) {
		return actool.Errorf(errUnverifiedProxy.Error()), nil
	}
	ch := make(chan error, 1)
	result, err := f.CoreTool.Call(context.WithValue(ctx, fetchRefusalKey{}, ch), input, tc)
	if result.IsError {
		select {
		case refusal := <-ch:
			return actool.Errorf(refusal.Error()), nil
		default:
		}
		if strings.HasPrefix(result.Flatten(), "Error fetching URL:") {
			return actool.Errorf("WebFetch connection failed"), nil
		}
	}
	return result, err
}

// egressGovernor resolves the governor of a WebFetch call, once per call so a
// changed noise profile applies to the next call; a test may pin it.
var egressGovernor = egress.Current

// governedFetch runs each WebFetch call as one send under the egress governor
// (off by default; then the call runs unchanged). Under a noise profile it
// paces the call by the rate, jitter and concurrency of the URL's host, and
// nothing else: WebFetch calls are neither coalesced nor cached, since each
// tool carries its own proxy and redirect and dial gate (see egress.Do).
// Norma owns the HTTP client, so redirect hops are not paced separately and a
// 429/503 is not retried.
type governedFetch struct {
	actool.CoreTool
}

func (f governedFetch) Call(ctx context.Context, input json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	var in struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(input, &in) != nil {
		return f.CoreTool.Call(ctx, input, tc)
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.Host == "" {
		return f.CoreTool.Call(ctx, input, tc) // the tool reports the bad URL
	}
	return egress.Do(egressGovernor(), ctx, u, func() (actool.Result, error) {
		return f.CoreTool.Call(ctx, input, tc)
	})
}

// NewWebFetchTool builds a WebFetch tool configured for ctx (including
// ARTEX_SANDBOX=required scope enforcement when SandboxRequired() is true).
func NewWebFetchTool(ctx context.Context, proxy, caCert string) actool.CoreTool {
	tools := withWebFetch(ctx, nil, proxy, caCert)
	return tools[len(tools)-1]
}
