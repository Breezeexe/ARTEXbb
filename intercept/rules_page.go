package intercept

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// DialRulesPage is for an operator reading a document before a program
// exists. It cannot borrow or create a task's grants. Enforce the global
// URL rules in addition to the same host, DNS and socket checks as other
// standalone reads, and never permit a different destination.
func (i *Interceptor) DialRulesPage(ctx context.Context, page *url.URL, network, addr string) (net.Conn, error) {
	denied := &dialError{code: TargetRuleBlocked, target: "rules page", reason: "page reading is not available for this destination"}
	if _, scoped := TargetScopeFromContext(ctx); scoped || i == nil || i.db == nil || page == nil || page.Scheme != "https" || !strings.EqualFold(addr, net.JoinHostPort(page.Hostname(), "443")) {
		return nil, denied
	}
	input, _ := json.Marshal(map[string]string{"url": page.String()})
	if i.CheckExternalTargets("WebFetch", input).Code != "" {
		return nil, denied
	}
	if decision, matched := i.Match("WebFetch", input); matched && decision.Action != "allow" {
		return nil, denied
	}
	t, err := addrTarget(network, addr)
	if err != nil || t.Kind != TargetDomain {
		return nil, denied
	}
	rules, err := i.targets.BlockRules(db.TargetScopeRef{})
	if err != nil {
		return nil, denied
	}
	if _, _, hit := db.MatchAssetInterceptRules(rules, nil, nil, []string{page.String()}); hit {
		return nil, denied
	}
	checked, err := i.checkUnscopedTarget(ctx, "WebFetch", t)
	if err != nil {
		return nil, err
	}
	return i.dialCompared(ctx, network, t, checked.ips, "", i.baseDialer())
}
