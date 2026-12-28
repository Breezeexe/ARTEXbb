package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/egress"
	"github.com/Autumn-27/artex/intercept"
	"golang.org/x/net/html"
)

var (
	ErrRulesURL    = errors.New("expected a public HTTPS rules page without credentials or query parameters")
	ErrRulesAccess = errors.New("rules page access denied")
	ErrRulesPage   = errors.New("rules page unavailable")
)

// This reader is deliberately not a registered tool. Only the operator's
// one-shot instruction supplies a destination. The model sees text, never
// a browsing capability, task context, cookies or the operator's session.
type rulesPageAgent struct {
	transport http.RoundTripper
	complete  func(context.Context, string, string, int) (string, error)
}

func ReviewRulesPage(ctx context.Context, raw string, gate *intercept.Interceptor, complete func(context.Context, string, string, int) (string, error)) (RulesReview, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Host != u.Hostname() && u.Port() != "443" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(u.Host, "\\%") {
		return RulesReview{}, ErrRulesURL
	}
	u.Fragment, u.RawFragment = "", ""
	if gate == nil || hasEnvironmentProxy(u) {
		return RulesReview{}, ErrRulesAccess
	}
	return (rulesPageAgent{rulesPageTransport{gate}, complete}).review(ctx, u.String())
}

type rulesPageTransport struct{ gate *intercept.Interceptor }

func (t rulesPageTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	transport := &http.Transport{
		DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
		DialContext: func(_ context.Context, network, addr string) (net.Conn, error) {
			// net/http detaches dials from request cancellation. Keep the
			// document deadline and the operator's cancellation during DNS too.
			return t.gate.DialRulesPage(req.Context(), req.URL, network, addr)
		},
	}
	return transport.RoundTrip(req)
}

func (a rulesPageAgent) review(ctx context.Context, page string) (RulesReview, error) {
	if a.complete == nil || a.transport == nil {
		return RulesReview{}, ErrRulesAgent
	}
	doc, err := a.document(ctx, page)
	if err != nil {
		return RulesReview{}, err
	}
	return ReviewRules(ctx, doc, a.complete)
}

func (a rulesPageAgent) document(ctx context.Context, page string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	if err != nil {
		return "", ErrRulesURL
	}
	req.Header.Set("Accept", "text/html, text/plain")
	return egress.Do(egress.Current(), ctx, req.URL, func() (string, error) {
		// RoundTrip cannot follow a redirect or fetch linked resources.
		resp, err := a.transport.RoundTrip(req)
		if err != nil {
			if _, blocked := intercept.IsTargetBlocked(err); blocked {
				return "", ErrRulesAccess
			}
			return "", ErrRulesPage
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusUnauthorized || loginRedirect(resp):
			return "", ErrRulesLogin
		case resp.StatusCode == http.StatusForbidden || resp.StatusCode/100 == 3:
			return "", ErrRulesAccess
		case resp.StatusCode != http.StatusOK:
			return "", ErrRulesPage
		}
		media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if err != nil || (media != "text/html" && media != "text/plain") || resp.Header.Get("Content-Disposition") != "" {
			return "", ErrRulesNotFound
		}
		const limit = 2 << 20
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(body) > limit || !utf8.Valid(body) {
			return "", ErrRulesPage
		}
		if media == "text/plain" {
			if len(body) > maxRuleDocumentBytes {
				return "", ErrRulesPage
			}
			return ruleBreaks.Replace(string(body)), nil
		}
		return rulesPageText(body)
	})
}

// Report an explicit sign-in redirect without opening or returning its URL.
func loginRedirect(resp *http.Response) bool {
	if resp.StatusCode/100 != 3 {
		return false
	}
	target, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(target.Path), "/") {
		switch part {
		case "login", "log-in", "signin", "sign-in":
			return true
		}
	}
	return false
}

// A paragraph can contain several independent clauses. Give them separate
// references before classification, without rewriting the quoted words.
var ruleBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", ". ", ".\n", "; ", ";\n", "? ", "?\n", "! ", "!\n", "。", "。\n", "；", "；\n")

// Preserve inline text and break on document blocks, not formatting tags.
// Never render the page or pass markup, resource attributes or scripts on.
func rulesPageText(body []byte) (string, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", ErrRulesNotFound
	}
	var lines []string
	var line strings.Builder
	flush := func() {
		if text := strings.Join(strings.Fields(line.String()), " "); text != "" {
			lines = append(lines, text)
		}
		line.Reset()
	}
	var visit func(*html.Node) error
	visit = func(node *html.Node) error {
		if node.Type == html.TextNode {
			line.WriteString(node.Data)
			return nil
		}
		if node.Type == html.ElementNode {
			switch node.Data {
			case "head", "script", "style", "noscript", "template", "svg", "iframe", "nav":
				return nil
			case "footer", "br", "p", "li", "div", "section", "article", "main", "h1", "h2", "h3", "h4", "h5", "h6", "tr", "dt", "dd", "pre", "blockquote":
				flush()
				defer flush()
			case "td", "th":
				line.WriteByte(' ')
			}
			for _, attr := range node.Attr {
				if attr.Key == "hidden" || attr.Key == "aria-hidden" && strings.EqualFold(attr.Val, "true") ||
					attr.Key == "style" && hiddenRulesStyle(attr.Val) {
					return nil
				}
				if node.Data == "input" && attr.Key == "type" && strings.EqualFold(attr.Val, "password") {
					return ErrRulesLogin
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if err := visit(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(doc); err != nil {
		return "", err
	}
	flush()
	source := strings.Join(lines, "\n")
	if len(source) > maxRuleDocumentBytes {
		return "", ErrRulesPage
	}
	return ruleBreaks.Replace(source), nil
}

// Static text extraction never loads stylesheets or runs scripts. Exclude
// explicit inline hiding, without trying to reproduce browser layout.
func hiddenRulesStyle(style string) bool {
	for decl := range strings.SplitSeq(strings.ToLower(style), ";") {
		key, value, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value, _, _ = strings.Cut(value, "!")
		value = strings.TrimSpace(value)
		if key == "display" && value == "none" || key == "visibility" && (value == "hidden" || value == "collapse") {
			return true
		}
	}
	return false
}
