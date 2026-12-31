package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

type triageCodexFixture struct {
	llm.Provider
	calls   int
	request llm.CompletionRequest
}

func (p *triageCodexFixture) Complete(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	p.request = req
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(`{"answers":{"duplicate_of":{"type":"choice","choice":"98","confidence":0.9}}}`)}}, "end_turn", llm.Usage{}, nil
}
func TestCodexTriageUsesSharedAccountAndFindingIDs(t *testing.T) {
	p := &triageCodexFixture{}
	c := &CodexTriageClient{Provider: p}
	existing := []TriageCandidate{{FindingID: 98, NodeID: 777, Name: "prior", Summary: "same issue"}}
	result, err := c.Duplicate(t.Context(), TriageCandidate{Name: "candidate", Summary: "same issue"}, existing)
	if err != nil || result.DuplicateOf != 98 || p.calls != 1 || !strings.Contains(p.request.Messages[0].Text(), "candidate") {
		t.Fatalf("Codex triage: %+v %v calls=%d", result, err, p.calls)
	}
	if _, err := c.Duplicate(t.Context(), TriageCandidate{Summary: "test"}, nil); err != nil || p.calls != 1 {
		t.Fatal("empty comparison made a request")
	}
}
