package agent

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

func TestWP08HistoricalTraceProjection(t *testing.T) {
	const sentinel = "WP08_TRACE_SECRET_SENTINEL"
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	for _, tool := range []string{"get_worker_trace", "search_all_worker_traces"} {
		key := "steps"
		if tool == "search_all_worker_traces" {
			key = "hits"
		}
		credential := map[string]any{"tool": "save_task_credential", "kind": "tool_use", "detail": encode(map[string]string{"password": sentinel}), "summary": sentinel}
		inline := encode(map[string]any{key: []any{
			credential,
			map[string]any{"tool": "local_notes", "detail": "KEEP_DETAIL", "step_id": json.Number("9007199254740993")},
			map[string]any{"tool": "get_worker_trace", "detail": encode(map[string]any{"steps": []any{credential}})},
			map[string]any{"detail": encode(map[string]any{"task_credentials": []any{map[string]string{"password": sentinel}}, "asset_count": 17})},
		}})
		truncated := `{"` + key + `":[{"tool":"save_task_credential","detail":"` + sentinel
		cutAtSecret := func(text string) string { return text[:strings.Index(text, sentinel)+len(sentinel)] }
		markerlessTruncated := cutAtSecret(encode(map[string]any{key: []any{credential}}))
		nestedOverview := encode(map[string]any{"task_credentials": []any{map[string]string{"password": sentinel}}})
		nestedTrace := encode(map[string]any{"steps": []any{map[string]string{"detail": nestedOverview, "tool": "graph_overview", "kind": "tool_result"}}})
		nestedTruncated := cutAtSecret(encode(map[string]any{key: []any{map[string]string{"detail": nestedTrace, "tool": "get_worker_trace", "kind": "tool_result"}}}))
		// Real Capture sorts the JSON detail before the tool identity. Its
		// visible prefix therefore has a secret but no credential-tool marker.
		full := encode(map[string]any{key: []any{map[string]any{"tool": "list_task_credentials", "kind": "tool_result", "detail": sentinel + strings.Repeat("x", 40000)}}})
		spillDir := t.TempDir()
		captured := actool.Capture(&actool.ToolContext{OutputDir: spillDir}, full)
		if hasTraceCredentialMarker(captured) || !strings.Contains(captured, sentinel) || !strings.Contains(captured, "<persisted-output>") {
			t.Fatal("invalid markerless capture fixture")
		}
		for _, tc := range []struct {
			name       string
			texts      []string
			keepDetail bool
		}{
			{"inline", []string{inline}, true},
			{"truncated", []string{truncated}, false},
			{"markerless-truncated", []string{markerlessTruncated}, false},
			{"nested-truncated", []string{nestedTruncated}, false},
			{"persisted", []string{truncated + `\n<persisted-output>Full result: /fixture/private-output</persisted-output>`}, false},
			{"split-persisted", []string{inline, `<persisted-output>Full result: /fixture/private-output</persisted-output>`}, true},
			{"nested-persisted", []string{encode(map[string]any{"detail": encode(map[string]any{"steps": []any{credential, map[string]string{"detail": "KEEP_DETAIL"}}, "output": "<persisted-output>/fixture/private-output</persisted-output>"})})}, true},
			{"captured-persisted", []string{captured}, false},
			{"captured-truncated", []string{actool.Capture(nil, full)}, false},
			{"ordinary", []string{`{"steps":[{"tool":"local_notes","detail":"KEEP_DETAIL"},{"detail":"[INFO] health check succeeded"},{"detail":"[trace] neighbor"},{"detail":"{not-json log}"}]}`, `<persisted-output>/fixture/public-output</persisted-output>`}, true},
		} {
			t.Run(tool+"/"+tc.name, func(t *testing.T) {
				store := transcript.NewStore(t.TempDir())
				const id = "trace-projection"
				w := store.NewWriter(id, "")
				blocks := make([]llm.ContentBlock, 0, len(tc.texts))
				for _, text := range tc.texts {
					blocks = append(blocks, llm.TextBlock(text))
				}
				w.RecordMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "trace", Name: tool, Input: json.RawMessage(`{"intent_id":1}`)}}}, llm.Usage{})
				w.RecordMessage(llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockToolResult, ToolUseID: "trace", Content: blocks, IsError: true}, llm.TextBlock("KEEP_NEIGHBOR")}}, llm.Usage{})
				if err := w.Err(); err != nil {
					t.Fatal(err)
				}
				before, err := os.ReadFile(store.MainPath(id))
				if err != nil {
					t.Fatal(err)
				}
				p := &sessionProbe{}
				c := NewChatAgent(p, "test-model", t.TempDir(), store, 100000)
				if _, err := c.Chat(t.Context(), "assistant", id, "continue", 1, 0, false, nil); err != nil {
					t.Fatal(err)
				}
				wire, _ := json.Marshal(p.msgs)
				after, err := os.ReadFile(store.MainPath(id))
				preserved := err == nil && strings.HasPrefix(string(after), string(before))
				leaked := strings.Contains(string(wire), sentinel)
				t.Logf("provider_calls=%d sentinel_in_provider=%t original_transcript_preserved=%t", len(p.seen()), leaked, preserved)
				if len(p.seen()) != 1 || leaked || !preserved {
					t.Error("historical credential projection contract violated")
				}
				if strings.Contains(string(wire), "/fixture/private-output") {
					t.Error("credential-bearing persisted result remains reachable")
				}
				if strings.Contains(string(wire), spillDir) {
					t.Error("actual Capture spill remains reachable")
				}
				if !strings.Contains(string(wire), "KEEP_NEIGHBOR") || tc.keepDetail && !strings.Contains(string(wire), "KEEP_DETAIL") {
					t.Error("ordinary history was lost")
				}
				if strings.Contains(string(wire), "/fixture/public-output") {
					t.Error("unversioned spill reference survived a harmless preview")
				}
				if tc.name == "inline" && !strings.Contains(string(wire), "9007199254740993") {
					t.Error("numeric precision lost")
				}
				if tc.name == "ordinary" {
					for _, log := range []string{"[INFO] health check succeeded", "[trace] neighbor", "{not-json log}"} {
						if !strings.Contains(string(wire), log) {
							t.Errorf("ordinary log lost: %s", log)
						}
					}
				}
				uses, results := 0, 0
				for _, batch := range p.msgs {
					for _, msg := range batch {
						for _, block := range msg.Content {
							if block.Type == llm.BlockToolUse && block.ID == "trace" && block.Name == tool && string(block.Input) == `{"intent_id":1}` {
								uses++
							}
							if block.Type == llm.BlockToolResult && block.ToolUseID == "trace" && block.IsError {
								results++
							}
						}
					}
				}
				if uses != 1 || results != 1 {
					t.Fatalf("tool structure changed: uses=%d results=%d", uses, results)
				}
			})
		}
		entries, err := os.ReadDir(spillDir)
		if err != nil || len(entries) != 1 {
			t.Fatal("capture fixture was changed")
		}
		stored, err := os.ReadFile(spillDir + string(os.PathSeparator) + entries[0].Name())
		if err != nil || string(stored) != full {
			t.Fatal("original persisted output rewritten")
		}
	}
}
