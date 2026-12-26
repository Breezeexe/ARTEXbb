package agent

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestWP08ClosedDatabaseBridge(t *testing.T) {
	facts := []*db.Node{grantOf(t, 20, "held", "write_database", pathHost), grantOf(t, 30, "required", "act_as_admin", pathHost)}
	history := chainHistory{yieldsOf: map[int64][]int64{}}
	for i, to := range []string{"act_as_admin", "write_file"} {
		id := int64(40 + i*10)
		hop := "capability_path#30:write_database-to-" + to
		history.intents = append(history.intents, historyIntent(t, id, "done", "closed ["+hop+"]"))
		facts = append(facts, makeTestNode(t, id+1, db.KindFact, "confirmed", map[string]any{"summary": "unavailable", "outcome": "negative", "source": factSourceToolOutput}))
		history.yieldsOf[id] = []int64{id + 1}
		if !history.closedNegative(UnlockedChain{ID: hop, EvidenceNodeIDs: []int64{20, 30}}, facts, nil) {
			t.Fatal("invalid negative-hop fixture")
		}
	}
	chains := perceiveUnlockedChains(facts, nil, nil, nil, history)
	bridge := false
	for _, c := range chains {
		bridge = bridge || c.RuleID == "capability_bridge"
	}
	t.Logf("closed_direct_hops=true generic_bridge_present=%t", bridge)
	if len(chains) != 0 {
		t.Fatalf("closed path reoffered: %+v", chains)
	}

	// An unrelated, genuinely unknown capability can still be considered, but
	// the closed database candidate must not be smuggled into the same bridge.
	unknown := grantOf(t, 21, "held", "inspect_widget", pathHost)
	chains = perceiveUnlockedChains(append(facts, unknown), nil, nil, nil, history)
	if len(chains) != 1 || chains[0].RuleID != "capability_bridge" || !strings.Contains(chains[0].NextAction, "inspect_widget") || strings.Contains(chains[0].NextAction, "write_database") {
		t.Fatalf("unknown bridge contract: %+v", chains)
	}
	other := grantOf(t, 22, "held", "inspect_widget", "other.example.test")
	if got := perceiveUnlockedChains(append(facts, other), nil, nil, nil, history); len(got) != 0 {
		t.Fatalf("cross-host bridge: %+v", got)
	}

	// A newer independently verified grant is new evidence, not a RuleID rename.
	newGrant := grantOf(t, 80, "held", "write_database", pathHost)
	chains = perceiveUnlockedChains(append(facts, newGrant), nil, nil, nil, history)
	if len(chains) != 1 || chains[0].RuleID != "capability_path" {
		t.Fatalf("new evidence did not reopen path: %+v", chains)
	}
	for _, qualifier := range []string{"own operator-supplied test account", "separate operator authorization", "restore its original role", "this host", "same program"} {
		if !strings.Contains(chains[0].NextAction, qualifier) {
			t.Errorf("missing qualifier %q", qualifier)
		}
	}
}
