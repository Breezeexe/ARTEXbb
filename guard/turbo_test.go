package guard

import (
	"testing"

	"github.com/Autumn-27/artex/intercept"
)

// A plain ask that ties with a human-only ask preserves the human-only classification,
// whichever of the two is considered first; a deny still wins over both.
func TestConsiderKeepsHumanOnlyOnTie(t *testing.T) {
	plain := intercept.Decision{Action: "ask", Message: "plain", RuleID: 1}
	humanOnly := intercept.Decision{Action: "ask", Message: "human only", RuleID: 2, HumanOnly: true}
	for name, order := range map[string][]intercept.Decision{
		"plain first":      {plain, humanOnly},
		"human-only first": {humanOnly, plain},
	} {
		var d ruleDecision
		for _, dec := range order {
			d.consider(dec, "Bash", nil, true)
		}
		if !d.ok || d.dec.Action != "ask" || !d.dec.HumanOnly || d.dec.RuleID != order[0].RuleID {
			t.Fatalf("%s: decision = %+v, want the first ask, human-only", name, d.dec)
		}
	}
	var d ruleDecision
	d.consider(plain, "Bash", nil, true)
	d.consider(plain, "Bash", nil, true)
	if d.dec.HumanOnly {
		t.Fatalf("two plain asks: %+v, want no human-only mark", d.dec)
	}
	d = ruleDecision{}
	d.consider(humanOnly, "Bash", nil, true)
	d.consider(intercept.Decision{Action: "deny", Message: "deny"}, "Bash", nil, true)
	if d.dec.Action != "deny" {
		t.Fatalf("deny after a human-only ask: %+v, want deny", d.dec)
	}
}

func TestDenyAndAskDoNotGrantTargetAccess(t *testing.T) {
	g := newGateDB(t)
	m := marker(t)
	g.rule("deny", m+"-deny")
	g.rule("ask", m+"-ask")
	guard := NewWithInterceptor(g.ic)
	ctx := intercept.WithTaskContext(t.Context(), g.task, "worker", nil)
	ctx = intercept.WithTargetScope(ctx, intercept.TargetScope{TaskID: g.task, Enabled: func() bool { return true },
		WaitBound: 0, Interceptor: g.ic})

	block, msg := pre(guard, ctx, "Bash", `{"command":"curl https://app.example.com/ # `+m+`-deny"}`)
	if !block || msg != systemBlockMessage("deny by the guard test") {
		t.Fatalf("deny: block=%v msg=%q", block, msg)
	}
	rows := g.rows()
	if len(rows) != 1 || rows[0].status != "denied" || rows[0].decidedBy != "rule" || rows[0].targetKey != "" {
		t.Fatalf("rows = %+v, want the denied rule row only", rows)
	}
	if len(g.pins()) != 0 || g.res.lookups() != 0 {
		t.Fatalf("pins=%+v lookups=%d, want none", g.pins(), g.res.lookups())
	}

	// The separate ask remains pending, without a pin or an allow-decision.
	block, msg = pre(guard, ctx, "Bash", `{"command":"curl https://app.example.com/ # `+m+`-ask"}`)
	if !block {
		t.Fatalf("ask unexpectedly allowed: %s", msg)
	}
	if p := g.pending(); len(p) != 1 || p[0].decidedBy != "" {
		t.Fatalf("pending = %+v, want one undecided row", p)
	}
	if p := g.pins(); len(p) != 0 {
		t.Fatalf("pins = %+v, want none", p)
	}
}
