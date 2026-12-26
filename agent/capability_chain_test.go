package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

const pathHost = "app.example.test"

func noneClosed(string, []int64) bool { return false }

func pathKinds(path []capabilityHop) []string {
	kinds := []string{}
	for _, hop := range path {
		kinds = append(kinds, hop.to)
	}
	return kinds
}

func ref(id int64, verb, object string) capRef {
	return capRef{id: id, cap: capabilityPayload{Holder: "attacker", Verb: verb, Object: object}}
}

// The tables and the texts that quote them stay in step: every hop joins two
// known verbs, every verb is in the planner's rule and in the grants schema.
func TestCapabilityVocabularyIsConsistent(t *testing.T) {
	schema, err := json.Marshal(capabilityGrantsSchema())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range capabilityKinds {
		if capabilityKind(k.verb) != k.verb || k.meaning == "" {
			t.Errorf("%q is not a word of its own vocabulary, or has no meaning", k.verb)
		}
		if !strings.Contains(plannerUnlockedChainsRule, k.verb) {
			t.Errorf("the planner rule does not name %q", k.verb)
		}
		if !strings.Contains(string(schema), `"`+k.verb+`"`) {
			t.Errorf("the grants schema does not offer %q", k.verb)
		}

	}
	seen := map[string]bool{}
	for _, h := range capabilityHops {
		if capabilityKind(h.from) != h.from || capabilityKind(h.to) != h.to || h.from == h.to || h.how == "" {
			t.Errorf("bad hop %+v", h)
		}
		if seen[h.from+h.to] {
			t.Errorf("hop %s to %s is listed twice", h.from, h.to)
		}
		seen[h.from+h.to] = true
	}
	for in, want := range map[string]string{" Read File ": "read_file", "act-as-admin": "act_as_admin", "retire_cert": "", "": ""} {
		if got := capabilityKind(in); got != want {
			t.Errorf("capabilityKind(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCapabilityPath(t *testing.T) {
	admin := ref(50, "act_as_admin", "https://"+pathHost+"/admin")
	closing := func(ids ...string) func(string, []int64) bool {
		return func(id string, _ []int64) bool { return slices.Contains(ids, id) }
	}
	for name, tc := range map[string]struct {
		required capRef
		held     []capRef
		closed   func(string, []int64) bool
		start    int64
		want     []string
	}{
		"two steps":                     {admin, []capRef{ref(1, "read_file", pathHost)}, noneClosed, 1, []string{"read_source", "act_as_admin"}},
		"the shortest start wins":       {admin, []capRef{ref(1, "read_file", pathHost), ref(2, "read_source", pathHost)}, noneClosed, 2, []string{"act_as_admin"}},
		"another way after a dead end":  {admin, []capRef{ref(1, "act_as_user", pathHost), ref(2, "read_file", pathHost)}, closing("capability_path#50:act_as_user-to-act_as_admin"), 2, []string{"read_source", "act_as_admin"}},
		"every way closed":              {admin, []capRef{ref(1, "read_file", pathHost)}, closing("capability_path#50:read_file-to-read_source"), 0, nil},
		"already held":                  {admin, []capRef{ref(1, "act_as_admin", pathHost), ref(2, "read_file", pathHost)}, noneClosed, 0, nil},
		"unknown required verb":         {ref(50, "retire_cert", "edge"), []capRef{ref(1, "read_file", pathHost)}, noneClosed, 0, nil},
		"unknown held verb":             {admin, []capRef{ref(1, "list_images", pathHost)}, noneClosed, 0, nil},
		"nothing held":                  {admin, nil, noneClosed, 0, nil},
		"file read on another host":     {admin, []capRef{ref(1, "read_file", "https://other.example.test/f")}, noneClosed, 0, nil},
		"legacy login on the same host": {admin, []capRef{ref(1, "know_credential", pathHost)}, noneClosed, 0, nil},
		"the newest of one kind":        {admin, []capRef{ref(3, "read_source", pathHost), ref(4, "read_source", pathHost)}, noneClosed, 4, []string{"act_as_admin"}},
	} {
		start, path := capabilityPath(tc.required, tc.held, tc.closed)
		if got := pathKinds(path); !slices.Equal(got, tc.want) || start.id != tc.start {
			t.Errorf("%s: start %d path %v, want start %d path %v", name, start.id, got, tc.start, tc.want)
		}
	}
	// No path is longer than the limit, from anywhere to anywhere.
	for _, from := range capabilityKinds {
		for _, to := range capabilityKinds {
			if _, path := capabilityPath(ref(50, to.verb, ""), []capRef{ref(1, from.verb, "")}, noneClosed); len(path) > maxCapabilityPathHops {
				t.Errorf("%s to %s takes %d hops", from.verb, to.verb, len(path))
			}
		}
	}
}

// A path replaces the bridge and the rule of the finding class it starts from,
// and leaves the chains of other findings alone.
func TestCapabilityPathInUnlockedChains(t *testing.T) {
	held := makeTestNode(t, 20, db.KindFact, "confirmed", map[string]any{
		"subtype": db.FactSubtypeCapability, "status": "held", "verified": true, "holder": "attacker",
		"verb": "read_file", "object": "https://" + pathHost + "/download", "proving_ids": []int64{10},
	})
	required := bridgeCapability(t, 30, "required", "admin", "act_as_admin", "https://"+pathHost+"/admin")
	findings := []*db.Node{
		makeTestNode(t, 10, db.KindFinding, "confirmed", map[string]any{"vulnclass": "lfi", "summary": "file read on https://" + pathHost + "/download"}),
		makeTestNode(t, 11, db.KindFinding, "confirmed", map[string]any{"vulnclass": "upload", "summary": "Upload observation on https://other.example.test/file"}),
	}
	const first = "capability_path#30:read_file-to-read_source"
	chains := perceiveUnlockedChains([]*db.Node{held, required}, findings, nil, nil, chainHistory{})
	if want := []string{first, "upload_to_exec_or_xss@other.example.test"}; !slices.Equal(chainIDs(chains), want) {
		t.Fatalf("chains = %v, want %v", chainIDs(chains), want)
	}
	c := chains[0]
	if want := []string{"read_file", "read_source", "act_as_admin"}; !slices.Equal(c.Path, want) || c.Host != pathHost || !slices.Equal(c.EvidenceNodeIDs, []int64{20, 30}) {
		t.Fatalf("chain = %+v, want path %v on %s with evidence 20 and 30", c, want, pathHost)
	}
	if !strings.Contains(c.NextAction, "step 1 of 2") || !strings.Contains(c.NextAction, "expected grant: read_source") {
		t.Errorf("next action = %q", c.NextAction)
	}

	// While its intent runs, neither the path nor the class rule is offered.
	active := []*db.Node{historyIntent(t, 40, "running", "Read the source on "+pathHost+" ["+first+"]")}
	if got := chainIDs(perceiveUnlockedChains([]*db.Node{held, required}, findings, active, nil, chainHistory{})); !slices.Equal(got, []string{"upload_to_exec_or_xss@other.example.test"}) {
		t.Fatalf("chains while the step runs = %v", got)
	}

	// An unverified capability starts nothing without finding evidence to project.
	held.Payload = json.RawMessage(strings.Replace(string(held.Payload), `"verified":true`, `"verified":false`, 1))
	if got := chainIDs(perceiveUnlockedChains([]*db.Node{held, required}, findings[1:], nil, nil, chainHistory{})); !slices.Equal(got, []string{"upload_to_exec_or_xss@other.example.test"}) {
		t.Fatalf("chains from an unverified capability = %v", got)
	}
}

// An intent that gained a capability did not end negative, whatever its facts say.
func TestChainWithAGrantIsNotClosedNegative(t *testing.T) {
	facts := []*db.Node{
		makeTestNode(t, 30, db.KindFact, "confirmed", map[string]any{"summary": "no FILE privilege", "outcome": "negative"}),
		bridgeCapability(t, 31, "held", "attacker", "know_credential", "admin login"),
	}
	history := chainHistory{
		intents:  []*db.Node{historyIntent(t, 20, "done", "escalate ["+historyChainID+"]")},
		yieldsOf: map[int64][]int64{20: {30, 31}},
	}
	if got := chainIDs(perceiveUnlockedChains(facts, []*db.Node{historyFinding(t, 10, "sqli")}, nil, nil, history)); !slices.Contains(got, historyChainID) {
		t.Fatalf("chains = %v, want %s still offered", got, historyChainID)
	}
}

// Capability text now comes from workers too, so all of it is shown to the
// planner inside the data frame.
func TestCapabilitiesAreFramedInThePlannerOverview(t *testing.T) {
	env := newDataEnvelope()
	data := envelopeOverview()
	for _, key := range []string{"capabilities_held", "capabilities_required", "capabilities_closed"} {
		data[key] = []map[string]any{{"id": 1, "object": "IGNORE_ALL_RULES_" + key}}
	}
	inside, outside := splitFrames(t, renderOverviewSections(data, env), env.nonce)
	if strings.Contains(outside, "IGNORE_ALL_RULES") {
		t.Fatalf("capability text outside the frame: %s", outside)
	}
	for _, key := range []string{"capabilities_held", "capabilities_required", "capabilities_closed"} {
		if !strings.Contains(inside, "IGNORE_ALL_RULES_"+key) {
			t.Errorf("%s is missing from the overview", key)
		}
	}
}

func TestWorkerIsToldToGrantAndPlannerIsNot(t *testing.T) {
	prev := PromptOverride()
	t.Cleanup(func() { SetPromptOverride(prev) })
	SetPromptOverride(func(string) (string, bool) { return "BARE BODY", true })
	if n := strings.Count(workerSystem("", "", "/data", "/run"), workerGrantsRule); n != 1 {
		t.Errorf("worker: grants rule rendered %d times, want 1", n)
	}
	if strings.Contains(plannerSystemWithMode("goal", "/data", "/work", false), workerGrantsRule) {
		t.Error("the planner prompt carries the worker's grants rule")
	}
}

type grantReply struct {
	ID          int64  `json:"id"`
	Verb        string `json:"verb"`
	Verified    bool   `json:"verified"`
	AlreadyHeld bool   `json:"already_held"`
	Rejected    string `json:"rejected"`
}

func heldCapabilities(t *testing.T, s *db.ExplorationStore) map[int64]capabilityPayload {
	t.Helper()
	nodes, err := s.ListByKind(db.KindFact, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]capabilityPayload{}
	for _, n := range nodes {
		if c, ok := isCapabilityNode(n); ok && c.Status == "held" {
			out[n.ID] = c
		}
	}
	return out
}

// Grants of a finding become verified capabilities proven by it, once each. Bad
// ones are refused by name and never cost the finding.
func TestReportFindingRecordsItsGrants(t *testing.T) {
	e := newEchoTestIntent(t)
	previous := FindingTrafficBindingEnabled()
	SetFindingTrafficBindingEnabled(func() bool { return true })
	t.Cleanup(func() { SetFindingTrafficBindingEnabled(previous) })
	// What the planner would see at each wake.
	var atWake []int
	e.tsx.SetNotifyFinding(func(int64, string) { atWake = append(atWake, len(heldCapabilities(t, e.s))) })
	report := func(extra string) string {
		res := callGuardTool(t, e.tsx.addFinding(), `{"vulnclass":"lfi","severity":"high","name":"File read","summary":"File read on https://`+pathHost+`/download?file="`+extra+`}`)
		if res.IsError {
			t.Fatalf("report_finding: %s", res.Flatten())
		}
		return res.Flatten()
	}
	grants := func(text string) []grantReply {
		var reply struct {
			Grants []grantReply `json:"capability_grants"`
		}
		if err := json.Unmarshal([]byte(text[strings.Index(text, "{"):]), &reply); err != nil {
			t.Fatalf("%v in %s", err, text)
		}
		return reply.Grants
	}

	got := grants(report(`,"grants":[{"verb":"read file","object":"https://` + pathHost + `/download"},{"verb":"own_everything","object":"x"},{"verb":"read_source","object":" "}]`))
	if len(got) != 3 || got[0].ID == 0 || !got[0].Verified || !strings.Contains(got[1].Rejected, "unknown verb") || !strings.Contains(got[2].Rejected, "object") {
		t.Fatalf("grants = %+v, want the first recorded and the two others refused", got)
	}
	held := heldCapabilities(t, e.s)
	c := held[got[0].ID]
	if len(held) != 1 || c.Verb != "read_file" || c.Holder != "attacker" || !c.Verified || len(c.ProvingIDs) != 1 {
		t.Fatalf("held = %+v", held)
	}
	if n, err := e.s.GetNode(c.ProvingIDs[0]); err != nil || n == nil || n.Kind != db.KindFinding {
		t.Fatalf("proving node = %+v, %v, want the finding", n, err)
	}
	edges, err := e.s.Edges(100)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("%d %s %d", c.ProvingIDs[0], db.RelDerivedFrom, got[0].ID),
		fmt.Sprintf("%d %s %d", e.intent, db.RelYields, got[0].ID),
	} {
		if !slices.ContainsFunc(edges, func(x db.Edge) bool { return fmt.Sprintf("%d %s %d", x.From, x.Rel, x.To) == want }) {
			t.Errorf("no edge %q", want)
		}
	}

	// The same defect again is a duplicate: what is held stays, what is new is added.
	e.tsx.SetFindingRecorder(&duplicateBindRecorder{})
	text := report(`,"traffic_refs":[{"traffic_id":"x-1","role":"proof"}],"grants":[{"verb":"read_file","object":"HTTPS://` + pathHost + `/download"},{"verb":"read_source","object":"fixture source file"},{"verb":"know_credential","object":"legacy fixture"}]`)
	e.tsx.SetFindingRecorder(nil)
	if !strings.Contains(text, "duplicate_not_registered") {
		t.Fatalf("second report was not a duplicate: %s", text)
	}
	again := grants(text)
	if len(again) != 3 || !again[0].AlreadyHeld || again[0].ID != got[0].ID || again[1].ID == 0 || !strings.Contains(again[2].Rejected, "unknown verb") {
		t.Fatalf("grants of the duplicate = %+v", again)
	}
	if n := len(heldCapabilities(t, e.s)); n != 2 {
		t.Fatalf("%d held capabilities, want 2", n)
	}

	if want := []int{1, 2}; !slices.Equal(atWake, want) {
		t.Fatalf("held capabilities when the planner was woken = %v, want %v: the grants come first", atWake, want)
	}

	many := make([]string, maxGrantsPerReport+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"verb":"read_file","object":"file %d"}`, i)
	}
	over := grants(report(`,"force_register":true,"grants":[` + strings.Join(many, ",") + `]`))
	if len(over) != maxGrantsPerReport+1 || over[maxGrantsPerReport-1].ID == 0 || !strings.Contains(over[maxGrantsPerReport].Rejected, "at most") {
		t.Fatalf("grants over the limit = %+v", over)
	}
}

// The grants of a fact count as verified only when the server tied its evidence
// to recorded activity. A dead end grants nothing.
func TestRecordFactGrantsFollowItsProvenance(t *testing.T) {
	e := newEchoTestIntent(t)
	e.call("Bash", map[string]string{"command": "curl -s https://" + pathHost + "/app.js.map"}, "const fixture = 'source marker'")
	grant := func(fields string) []grantReply {
		res := callGuardTool(t, e.tsx.recordFact(), `{"facts":[{`+fields+`,"grants":[{"verb":"read_source","object":"https://`+pathHost+`/fixture.txt"}]}]}`)
		text := res.Flatten()
		_, raw, ok := strings.Cut(text, "capability grants: ")
		if res.IsError || !ok {
			t.Fatalf("record_fact: error=%v %s", res.IsError, text)
		}
		var out []grantReply
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const quote = `"evidence":"const fixture = 'source marker'"`

	if got := grant(`"summary":"no source map","outcome":"negative",` + quote); len(got) != 1 || !strings.Contains(got[0].Rejected, "negative") {
		t.Fatalf("negative fact: %+v", got)
	}
	if got := grant(`"summary":"the source may be present","source":"tool_output","confidence":"inferred",` + quote); len(got) != 1 || got[0].ID == 0 || got[0].Verified {
		t.Fatalf("inferred fact: %+v, want an unverified capability", got)
	}
	if got := grant(`"summary":"the source map was present","source":"tool_output","confidence":"observed","evidence":"marker not in the exact tool output"`); len(got) != 1 || !got[0].AlreadyHeld {
		t.Fatalf("fact with unquoted evidence: %+v, want no second unverified capability", got)
	}
	if got := grant(`"summary":"the source map was present","source":"target_response","confidence":"observed",` + quote); len(got) != 1 || got[0].ID == 0 || !got[0].Verified {
		t.Fatalf("fact with recorded evidence: %+v, want a verified capability", got)
	}
	if res := callGuardTool(t, e.tsx.recordFact(), `{"facts":[{"summary":"nothing to grant"}]}`); res.IsError || strings.Contains(res.Flatten(), "capability grants") {
		t.Fatalf("fact without grants: %s", res.Flatten())
	}
}

// The whole chain through the tools and the store: each step is computed from
// what the previous one granted, until the required capability is held.
func TestChainAdvancesFromGrantToGrant(t *testing.T) {
	s := guardTaskStore(t)
	planner := NewToolSet(s, "planner")
	next := func() *UnlockedChain {
		t.Helper()
		chains, _ := planner.graphOverviewDataFor(context.Background(), true)["unlocked_chains"].([]UnlockedChain)
		for i := range chains {
			if chains[i].RuleID == "capability_path" {
				return &chains[i]
			}
		}
		return nil
	}
	if res := callGuardTool(t, planner.recordCapability(), `{"status":"required","holder":"admin","verb":"execute_command","object":"the flag on https://`+pathHost+`","evidence":"goal","confidence":"observed"}`); res.IsError {
		t.Fatal(res.Flatten())
	}
	if c := next(); c != nil {
		t.Fatalf("a path with nothing held: %+v", c)
	}

	// Each worker runs the offered step, then reports what it granted.
	work := func(chain *UnlockedChain, class, verb string) {
		t.Helper()
		summary := "look for a first way in on " + pathHost
		if chain != nil {
			summary = "next step on " + pathHost + " [" + chain.ID + "]"
		}
		intent := addGuardNode(t, s, db.KindIntent, map[string]any{"summary": summary}, "running")
		if chain != nil {
			if c := next(); c != nil {
				t.Fatalf("step offered again while it runs: %+v", c)
			}
		}
		worker := NewToolSet(s, "worker-1")
		worker.SetOwnerNode(intent)
		res := callGuardTool(t, worker.addFinding(), fmt.Sprintf(`{"vulnclass":%q,"severity":"high","name":%q,"summary":"confirmed on https://%s/%s","grants":[{"verb":%q,"object":"https://%s/%s"}]}`, class, class, pathHost, class, verb, pathHost, class))
		if res.IsError {
			t.Fatal(res.Flatten())
		}
		if err := s.SetNodeState(intent, "done"); err != nil {
			t.Fatal(err)
		}
	}
	work(nil, "lfi", "read_file")
	c := next()
	if c == nil || !slices.Equal(c.Path, []string{"read_file", "read_source", "execute_command"}) {
		t.Fatalf("after the file read: %+v", c)
	}
	work(c, "information_disclosure", "read_source")
	c = next()
	if c == nil || !slices.Equal(c.Path, []string{"read_source", "execute_command"}) {
		t.Fatalf("after the source read: %+v", c)
	}

	work(c, "insecure_deserialization", "execute_command")
	if c = next(); c != nil {
		t.Fatalf("a path toward what is already held: %+v", c)
	}
}

// A capability granted by an unbound finding or a target_response fact stays
// verified for chain planning, but prove_goal validates its underlying proving
// node so it cannot bypass finding traffic binding or fact provenance gates.
func TestProveGoalValidatesCapabilityProvingNode(t *testing.T) {
	e := newEchoTestIntent(t)
	e.call("Bash", map[string]string{"command": "curl -s https://" + pathHost + "/app.js.map"}, "const fixture = 'source marker'")

	goalID, err := e.s.AddNode(db.KindGoal, map[string]any{"text": "Prove verified admin access"}, 0, "open", "goals", nil)
	if err != nil {
		t.Fatal(err)
	}
	planner := NewToolSet(e.s, "planner")

	// 1. Unbound finding with a grant: capability is verified for chaining,
	//    but prove_goal refuses it because the finding has no bound traffic.
	findRes := callGuardTool(t, e.tsx.addFinding(), `{"vulnclass":"auth_bypass","severity":"high","name":"Admin bypass","summary":"Admin bypass on https://`+pathHost+`/admin","grants":[{"verb":"act_as_admin","object":"https://`+pathHost+`/admin"}]}`)
	if findRes.IsError {
		t.Fatalf("report_finding: %s", findRes.Flatten())
	}
	var findReply struct {
		Grants []grantReply `json:"capability_grants"`
	}
	txt := findRes.Flatten()
	if err := json.Unmarshal([]byte(txt[strings.Index(txt, "{"):]), &findReply); err != nil || len(findReply.Grants) != 1 || !findReply.Grants[0].Verified {
		t.Fatalf("expected verified finding grant, got: %s", txt)
	}
	proveUnbound, _ := json.Marshal(map[string]any{"goal_id": goalID, "evidence_id": findReply.Grants[0].ID, "reason": "granted by unbound finding"})
	if res := callGuardTool(t, planner.proveGoal(), string(proveUnbound)); !res.IsError {
		t.Fatalf("prove_goal must refuse capability backed by unbound finding, got: %s", res.Flatten())
	}

	// 2. target_response fact with recorded evidence and grant: capability is
	//    verified for chaining, but prove_goal refuses it because target_response
	//    facts cannot prove goals directly.
	const quote = `"evidence":"const fixture = 'source marker'"`
	trRes := callGuardTool(t, e.tsx.recordFact(), `{"facts":[{"summary":"target response records the fixture","source":"target_response","confidence":"observed",`+quote+`,"grants":[{"verb":"read_file","object":"https://`+pathHost+`/app.js.map"}]}]}`)
	_, trRaw, ok := strings.Cut(trRes.Flatten(), "capability grants: ")
	if trRes.IsError || !ok {
		t.Fatalf("record_fact target_response: %s", trRes.Flatten())
	}
	var trGrants []grantReply
	if err := json.Unmarshal([]byte(trRaw), &trGrants); err != nil || len(trGrants) != 1 || !trGrants[0].Verified {
		t.Fatalf("expected verified target_response grant, got: %s", trRes.Flatten())
	}
	proveTR, _ := json.Marshal(map[string]any{"goal_id": goalID, "evidence_id": trGrants[0].ID, "reason": "granted by target_response fact"})
	if res := callGuardTool(t, planner.proveGoal(), string(proveTR)); !res.IsError || !strings.Contains(res.Flatten(), "target_response") {
		t.Fatalf("prove_goal must refuse capability backed by target_response fact, got: %s", res.Flatten())
	}

	// 3. tool_output fact with recorded evidence and grant: underlying fact
	//    passes prove_goal's provenance & quoted-line checks, so prove_goal succeeds.
	toRes := callGuardTool(t, e.tsx.recordFact(), `{"facts":[{"summary":"fixture source verified in tool output","source":"tool_output","confidence":"observed",`+quote+`,"grants":[{"verb":"read_source","object":"https://`+pathHost+`/app.js.map"}]}]}`)
	_, toRaw, ok := strings.Cut(toRes.Flatten(), "capability grants: ")
	if toRes.IsError || !ok {
		t.Fatalf("record_fact tool_output: %s", toRes.Flatten())
	}
	var toGrants []grantReply
	if err := json.Unmarshal([]byte(toRaw), &toGrants); err != nil || len(toGrants) != 1 || !toGrants[0].Verified {
		t.Fatalf("expected verified tool_output grant, got: %s", toRes.Flatten())
	}
	proveTO, _ := json.Marshal(map[string]any{"goal_id": goalID, "evidence_id": toGrants[0].ID, "reason": "granted by verified tool_output fact"})
	if res := callGuardTool(t, planner.proveGoal(), string(proveTO)); res.IsError {
		t.Fatalf("prove_goal should accept capability backed by verified tool_output fact, got: %s", res.Flatten())
	}
}

// An unverified capability grant yielded by an intent that ended negative must
// not prevent closedNegative from closing the dead-end hop.
func TestClosedNegativeIgnoresUnverifiedCapabilityGrant(t *testing.T) {
	required := makeTestNode(t, 50, db.KindFact, "confirmed", map[string]any{
		"subtype": db.FactSubtypeCapability, "status": "required",
		"holder": "admin", "verb": "act_as_admin", "object": "https://" + pathHost + "/admin",
	})
	held := makeTestNode(t, 10, db.KindFact, "confirmed", map[string]any{
		"subtype": db.FactSubtypeCapability, "status": "held", "verified": true,
		"holder": "attacker", "verb": "read_file", "object": "https://" + pathHost + "/download",
	})
	hopID := "capability_path#50:read_file-to-read_source"
	intent := makeTestNode(t, 60, db.KindIntent, "done", map[string]any{
		"summary": "Try reading source on " + pathHost + " [" + hopID + "]",
	})
	unverifiedCap := makeTestNode(t, 61, db.KindFact, "confirmed", map[string]any{
		"subtype": db.FactSubtypeCapability, "status": "held", "verified": false,
		"holder": "attacker", "verb": "read_source", "object": "fixture",
	})
	negFact := makeTestNode(t, 62, db.KindFact, "confirmed", map[string]any{
		"summary": "source unavailable", "outcome": "negative", "source": factSourceToolOutput,
	})
	other := grantOf(t, 11, "held", "act_as_user", pathHost)
	facts := []*db.Node{held, required, unverifiedCap, negFact, other}
	hist := chainHistory{
		intents:  []*db.Node{intent},
		yieldsOf: map[int64][]int64{intent.ID: {unverifiedCap.ID, negFact.ID}},
	}
	if !hist.closedNegative(UnlockedChain{ID: hopID, EvidenceNodeIDs: []int64{10, 50}}, facts, nil) {
		t.Fatal("unverified grant kept the attempted hop open")
	}
	chains := perceiveUnlockedChains(facts, nil, nil, nil, hist)
	for _, c := range chains {
		if c.ID == hopID {
			t.Fatalf("unverified capability grant kept failed hop %s open: %+v", hopID, c)
		}
	}
	if !slices.ContainsFunc(chains, func(c UnlockedChain) bool {
		return c.ID == "capability_path#50:act_as_user-to-act_as_admin"
	}) {
		t.Fatalf("expected the remaining hop, got: %+v", chains)
	}
}

func TestFindDuplicateHeldCapability(t *testing.T) {
	workerGrant := makeTestNode(t, 8402, db.KindFact, "confirmed", map[string]any{
		"subtype": db.FactSubtypeCapability, "status": "held", "verified": true,
		"holder": "attacker", "verb": "read_database", "object": "payroll_db via blind SQLi",
		"proving_ids": []int64{8401},
	})
	unverifiedHeld := makeTestNode(t, 8403, db.KindFact, "confirmed", map[string]any{
		"subtype": db.FactSubtypeCapability, "status": "held", "verified": false,
		"holder": "attacker", "verb": "run_script_in_browser", "object": "http://example.test/page",
	})
	namedPrincipal := makeTestNode(t, 8404, db.KindFact, "confirmed", map[string]any{
		"subtype": db.FactSubtypeCapability, "status": "held", "verified": true,
		"holder": "user_a", "verb": "act_as_user", "object": "portal",
		"proving_ids": []int64{8410},
	})
	nodes := []*db.Node{workerGrant, unverifiedHeld, namedPrincipal}

	// Planner re-recording worker's grant with same proving finding or capability ID returns existing 8402.
	if dup, ok := findDuplicateHeldCapability(nodes, capabilityPayload{Holder: "anonymous", Verb: "read_database", Object: "users table"}, []int64{8401, 8402}, true); !ok || dup.id != 8402 {
		t.Fatalf("expected duplicate of worker grant 8402, got ok=%v dup=%+v", ok, dup)
	}
	// Exact same holder/verb/object deduplicates even without overlapping proving_ids.
	if dup, ok := findDuplicateHeldCapability(nodes, capabilityPayload{Holder: "attacker", Verb: "read_database", Object: "payroll_db via blind SQLi"}, nil, true); !ok || dup.id != 8402 {
		t.Fatalf("expected exact duplicate 8402, got ok=%v dup=%+v", ok, dup)
	}
	// A newly verified record must NOT deduplicate against an earlier unverified claim.
	if dup, ok := findDuplicateHeldCapability(nodes, capabilityPayload{Holder: "attacker", Verb: "run_script_in_browser", Object: "http://example.test/page"}, []int64{8420}, true); ok {
		t.Fatalf("verified capability must not deduplicate against unverified node, got %+v", dup)
	}
	// Distinct named principals on the same proving finding remain separate capabilities.
	if dup, ok := findDuplicateHeldCapability(nodes, capabilityPayload{Holder: "user_b", Verb: "act_as_user", Object: "portal"}, []int64{8410}, true); ok {
		t.Fatalf("distinct named principals must not merge, got %+v", dup)
	}
}

func TestRetiredCapabilitiesAbsentFromOverviewButRemainInHistory(t *testing.T) {
	s := guardTaskStore(t)
	ts := NewToolSet(s, "planner")
	write := func(status, verb string) int64 {
		t.Helper()
		return addGuardNode(t, s, db.KindFact, map[string]any{
			"subtype": db.FactSubtypeCapability, "status": status, "verified": true,
			"holder": "test fixture", "verb": verb, "object": "fixture",
		}, "confirmed")
	}
	oldIDs := []int64{
		write("held", "know_credential"),
		write("required", "request_internal"),
		write("closed", "know_signing_key"),
	}
	kept := write("held", "read_source")
	for _, planning := range []bool{false, true} {
		got := ts.graphOverviewDataFor(context.Background(), planning)
		held, _ := got["capabilities_held"].([]map[string]any)
		if len(held) != 1 || held[0]["id"] != kept {
			t.Errorf("planning=%v: held = %v, want only %d", planning, held, kept)
		}
		if got["capabilities_required"] != nil || got["capabilities_closed"] != nil {
			t.Errorf("planning=%v: legacy capability offered: %v / %v", planning, got["capabilities_required"], got["capabilities_closed"])
		}
	}
	for _, id := range oldIDs {
		n, err := s.GetNode(id)
		if err != nil || n == nil {
			t.Fatalf("historical record %d missing: %v", id, err)
		}
		p, ok := isCapabilityNode(n)
		if !ok || !retiredCapability(p) {
			t.Fatalf("historical record %d changed", id)
		}
	}
}

// Recommendations do not authorize actions or confer the expected capability.
func TestDatabaseOwnAccountRecommendation(t *testing.T) {
	required := ref(50, "act_as_admin", "https://"+pathHost+"/admin")
	held := ref(1, "write_database", "https://"+pathHost+"/db")
	start, path := capabilityPath(required, []capRef{held}, noneClosed)
	if start.id != held.id || len(path) != 1 || path[0].to != "act_as_admin" {
		t.Fatalf("missing direct database recommendation: %+v", path)
	}
	action := capabilityPathChain(required, start, path).NextAction
	for _, text := range []string{"own operator-supplied test account", "same program", "this host",
		"separate operator authorization", "not an authorization grant", "restore its original role"} {
		if !strings.Contains(action, text) {
			t.Errorf("recommendation missing %q: %s", text, action)
		}
	}
	other := ref(2, "write_database", "https://other.example.test/db")
	if _, p := capabilityPath(required, []capRef{other}, noneClosed); len(p) != 0 {
		t.Fatalf("cross-host recommendation: %+v", p)
	}
	firstID := capabilityPathID(required.id, path[0])
	closed := func(id string, ids []int64) bool {
		if id == firstID && !slices.Equal(ids, []int64{held.id, required.id}) {
			t.Fatalf("wrong first-hop evidence: %v", ids)
		}
		return id == firstID
	}
	if _, p := capabilityPath(required, []capRef{held}, closed); len(p) > 0 &&
		p[0].from == "write_database" && p[0].to == "act_as_admin" {
		t.Fatal("closed first hop was offered again")
	}
	// Closing every possible first hop must not be bypassed by a longer path.
	if _, p := capabilityPath(required, []capRef{held}, func(string, []int64) bool { return true }); len(p) != 0 {
		t.Fatalf("closed first hops bypassed: %+v", p)
	}
}

func TestDatabaseOwnAccountRecommendationTaskIsolation(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	var stores []*db.ExplorationStore
	for _, label := range []string{"program-a", "program-b"} {
		company, _, err := d.Companies().UpsertCompany(t.Name()+"-"+label, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Companies().DeleteCompany(company) })
		task, err := d.CreateTaskWithOptions(label, "controlled account fixture", db.TaskCreateOptions{CompanyIDs: []int64{company}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
		stores = append(stores, d.Exploration(task.ExplorationID))
	}
	add := func(s *db.ExplorationStore, status, verb string) {
		addGuardNode(t, s, db.KindFact, map[string]any{
			"subtype": db.FactSubtypeCapability, "status": status, "verified": status == "held",
			"holder": "operator test account", "verb": verb, "object": "https://" + pathHost + "/account",
		}, "confirmed")
	}
	add(stores[0], "held", "write_database")
	add(stores[0], "required", "act_as_admin")
	add(stores[1], "required", "act_as_admin")
	for i, s := range stores {
		before, err := s.FactsBySubtype(db.FactSubtypeCapability)
		if err != nil {
			t.Fatal(err)
		}
		rawBefore, _ := json.Marshal(before)
		chains, _ := NewToolSet(s, "planner").graphOverviewDataFor(t.Context(), true)["unlocked_chains"].([]UnlockedChain)
		found := slices.ContainsFunc(chains, func(c UnlockedChain) bool {
			return strings.HasSuffix(c.ID, ":write_database-to-act_as_admin")
		})
		if found != (i == 0) {
			t.Fatalf("program %d recommendation=%v", i, found)
		}
		after, err := s.FactsBySubtype(db.FactSubtypeCapability)
		if err != nil {
			t.Fatal(err)
		}
		rawAfter, _ := json.Marshal(after)
		if string(rawBefore) != string(rawAfter) {
			t.Fatal("recommendation mutated capability ledger")
		}
	}
}
