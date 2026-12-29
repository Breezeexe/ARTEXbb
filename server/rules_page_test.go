package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/internal/rulereview"
)

const askRules = `{"url":"https://publisher.invalid/rules"}`

func TestRulesPageReviewOperatorOnly(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	first := createTestHTTPPolicy(t, f)
	base := policyPath(f.company, "")
	f.expect(t, 200, "POST", base+policySuffix(first.PolicyVersionID)+"/approve", policyApproveBody)
	original := f.expect(t, 200, "GET", base, "").Body.String()
	f.expect(t, 503, "POST", base+"/rules-review", askRules)
	mock := *f
	mux := newAPIMux()
	calls := 0
	f.s.registerRulesPageRoutes(mux, func(ctx context.Context, url string) (agent.RulesReview, error) {
		calls++
		if url != "https://publisher.invalid/rules" {
			t.Fatal("unexpected page")
		}
		return agent.RulesReview{SourceDocument: "Catalogue\nCheck first?", Items: []rulereview.Item{
			{Line: 1, Kind: "scope", Text: "Catalogue"}, {Line: 2, Kind: "clarification", Text: "Check first?"},
		}}, nil
	})
	mock.h = f.s.handlerFor(mux)
	for _, path := range []string{"/api/programs/rules-review", base + "/rules-review"} {
		assertPolicyResponse(t, mock.request("POST", path, "expired", askRules, nil), 401)
		mock.expect(t, 400, "POST", path, `{"url":"https://publisher.invalid/rules","status":"approved"}`)
		mock.expect(t, 400, "POST", path, `{}`)
	}
	if calls != 0 {
		t.Fatal("invalid request reached the agent")
	}
	var newReview rulereview.Review
	for _, owner := range []int64{0, f.company} {
		path := "/api/programs/rules-review"
		if owner != 0 {
			path = base + "/rules-review"
		}
		w := mock.expect(t, 200, "POST", path, askRules)
		if strings.Contains(w.Body.String(), "publisher.invalid") {
			t.Fatal("page URL was returned as policy data")
		}
		got := readPolicyResponse[struct {
			Source string `json:"source_document"`
			rulereview.Proposal
		}](t, w)
		if got.Source != "Catalogue\nCheck first?" || len(got.Review.Items) != 2 || got.Review.CompanyID != owner || len(got.Review.SourceHash) != 64 ||
			len(got.Issues) != 2 || got.Issues[0].Line != 1 || got.Issues[0].Code != "unclear" {
			t.Fatalf("invalid review: %+v", got)
		}
		if owner == 0 {
			newReview = got.Review
		} else if got.Review.BaseID != first.PolicyVersionID {
			t.Fatal("proposal belongs to a different revision")
		}
	}
	if calls != 2 || f.expect(t, 200, "GET", base, "").Body.String() != original {
		t.Fatal("review must not save or approve anything")
	}
	for _, foreign := range []rulereview.Review{
		{CompanyID: f.company, SourceHash: newReview.SourceHash, Items: newReview.Items},
		{BaseID: first.PolicyVersionID, SourceHash: newReview.SourceHash, Items: newReview.Items},
		{SourceHash: strings.Repeat("a", 64), Items: newReview.Items},
	} {
		data, _ := json.Marshal(map[string]any{"name": "From page", "source_document": "Catalogue\nCheck first?", "normalized_policy": map[string]any{"rules_review": foreign}})
		f.expect(t, 409, "POST", "/api/programs", string(data))
	}
	newReview.Items[0].Text = "Edited catalogue"
	data, _ := json.Marshal(map[string]any{"name": "From page", "source_document": "Catalogue\nCheck first?", "normalized_policy": map[string]any{"rules_review": newReview}})
	created := readPolicyResponse[policyMetadata](t, f.expect(t, 201, "POST", "/api/programs", string(data)))
	path := policyPath(created.CompanyID, policySuffix(created.PolicyVersionID))
	saved := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", path, ""))
	var normalized struct {
		Review rulereview.Review `json:"rules_review"`
	}
	if json.Unmarshal(saved.NormalizedPolicy, &normalized) != nil || normalized.Review.CompanyID != created.CompanyID || normalized.Review.Items[0].Text != "Edited catalogue" || saved.Status != "draft" || len(saved.Decisions) != 0 || string(saved.Ambiguities) == "[]" || saved.SourceURL != "" {
		t.Fatal("first draft must bind reviewed items to the new program without approvals")
	}
}

func TestRulesPageDropsLateRevision(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	mock := *f
	mux := newAPIMux()
	f.s.registerRulesPageRoutes(mux, func(ctx context.Context, url string) (agent.RulesReview, error) {
		createTestHTTPPolicy(t, f)
		return agent.RulesReview{SourceDocument: "Previous revision"}, nil
	})
	mock.h = f.s.handlerFor(mux)
	w := mock.expect(t, 409, "POST", policyPath(f.company, "/rules-review"), askRules)
	if strings.Contains(w.Body.String(), "Previous revision") {
		t.Fatal("stale suggestion returned")
	}
}

func TestRulesPageReaderHonorsAccessBeforeCompletion(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const host = "publisher.example.test"
	page, _ := url.Parse("https://" + host + "/rules")
	gate := intercept.New(f.pg)
	gate.SetDerivedExemptions(func() []string { return nil })
	fx := newHTTPPolicyFixture(t)
	gate.SetResolver(fx)
	provider := &reviewCaptureProvider{}
	f.s.llmOn, f.s.llmProv = true, provider
	f.s.m.interceptor = gate
	dials := make(chan string, 8)
	gate.SetBaseDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials <- addr
		if end, ok := ctx.Deadline(); !ok || time.Until(end) > 20*time.Second {
			t.Error("page connection is not bounded by the document timeout")
		}
		return nil, errors.New("stop at fixture")
	})
	const body = `{"url":"https://publisher.example.test/rules"}`
	const path = "/api/programs/rules-review"
	fx.answers[host] = []string{"127.0.0.1"}
	f.expect(t, 403, "POST", path, body)
	fx.answers[host] = []string{"93.184.216.34"}
	f.s.m.globalProxy = "http://proxy.invalid"
	f.expect(t, 403, "POST", path, body)
	f.s.m.globalProxy = ""
	if _, err := gate.DialRulesPage(t.Context(), page, "tcp", "another.example.test:443"); err == nil {
		t.Fatal("accepted a different destination")
	}
	if len(dials) != 0 {
		t.Fatal("attempted a connection before access was granted")
	}
	// The only allowed connection ends at our fake dialer, never a socket.
	f.expect(t, 502, "POST", path, body)
	if len(dials) != 1 || <-dials != "93.184.216.34:443" {
		t.Fatal("the checked address did not reach the fixture")
	}
	if _, err := f.pg.CreateAssetInterceptRule("exact_url", page.String(), "", true); err != nil {
		t.Fatal(err)
	}
	f.expect(t, 403, "POST", path, body)
	if len(dials) != 0 || len(provider.request.Messages) != 0 {
		t.Fatal("a denied page reached the network or model")
	}
}
