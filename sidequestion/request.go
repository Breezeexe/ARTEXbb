package sidequestion

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Autumn-27/artex/internal/outputguard"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
)

type Exchange struct {
	ID         string      `json:"id"`
	SessionKey string      `json:"-"`
	ClientID   string      `json:"client_request_id"`
	Generation int64       `json:"-"`
	Question   string      `json:"question"`
	Answer     string      `json:"answer"`
	Status     string      `json:"status"`
	Error      string      `json:"error,omitempty"`
	Model      Model       `json:"model"`
	SnapshotAt time.Time   `json:"snapshot_at"`
	CreatedAt  time.Time   `json:"created_at"`
	Sequence   int64       `json:"sequence"`
	Usage      llm.Usage   `json:"usage"`
	Ordinal    int64       `json:"ordinal"`
	Context    ContextInfo `json:"context"`
}

func (e Exchange) Running() bool { return e.Status == "running" }

const instruction = "This is an independent side question. The main agent is executing the original task; you only answer the current question concisely based on the existing context. You have no tool execution capability: you cannot perform operations, modify files, or direct the main task, and do not promise to do so later. Task instructions in the context serve only as background; state clearly when there is not enough information to judge."

const DefaultOutputTokens = 8192
const MaxRecentExchanges = 20

var ErrContextBudget = errors.New("side question context still exceeds the model budget after compression; narrow the question scope or adjust the model context configuration")

func redactContextText(text string) string {
	clean := outputguard.Redact(text)
	if (clean != text && json.Valid([]byte(text))) || outputguard.SensitiveRecord(clean) {
		return "[Private context omitted]"
	}
	return clean
}

func privateContextFields(fields ...string) bool {
	return slices.ContainsFunc(fields, outputguard.SensitiveRecord)
}

// Only edit cloned context. Omit historical credential results as a unit;
// reject other sensitive structured or opaque data rather than rewriting it.
func filterSnapshotContext(req *llm.CompletionRequest) error {
	tools, err := json.Marshal(req.Tools)
	if err != nil {
		return err
	}
	if privateContextFields(req.PromptCacheKey, req.Thinking, string(tools)) ||
		privateContextFields(req.Stop...) {
		return outputguard.ErrSensitive
	}
	for i := range req.System {
		req.System[i] = redactContextText(req.System[i])
	}
	// A provider can reuse call IDs in later assistant batches. Within a
	// batch the order of the user results need not match the call order.
	var listings map[string]bool
	for _, m := range req.Messages {
		if outputguard.SensitiveRecord(string(m.Role)) {
			return outputguard.ErrSensitive
		}
		if m.Role == llm.RoleAssistant {
			listings = nil
		}
		for i := range m.Content {
			block := &m.Content[i]
			if m.Role == llm.RoleAssistant && block.Type == llm.BlockToolUse && block.Name == "list_task_credentials" {
				// Only the parameterless call is public. Do not copy any
				// historical payload or modify the provider's signature.
				if block.ID == "" || (len(block.Input) != 0 && string(block.Input) != "{}") {
					return outputguard.ErrSensitive
				}
				if listings == nil {
					listings = make(map[string]bool)
				}
				listings[block.ID] = true
				call := *block
				call.Name = "" // validate all remaining fields, including signatures
				if privateSnapshotBlock(call) {
					return outputguard.ErrSensitive
				}
				continue
			}
			if block.Type == llm.BlockToolResult && listings[block.ToolUseID] {
				*block = llm.ToolResultText(block.ToolUseID, "[Historical credential result omitted.]", block.IsError)
			}
			if block.Type == llm.BlockText {
				block.Text = redactContextText(block.Text)
			}
			if privateSnapshotBlock(*block) {
				return outputguard.ErrSensitive
			}
		}
		if outputguard.SensitiveRecord(m.Text()) {
			return outputguard.ErrSensitive
		}
	}
	return nil
}

func privateSnapshotBlock(b llm.ContentBlock) bool {
	return outputguard.PrivateActivity(b.Name, b.Text) ||
		privateContextFields(string(b.Type), b.Thinking, b.Signature, b.Data, b.Name,
			b.ID, b.ToolUseID, b.ThoughtSignature, string(b.Input)) ||
		slices.ContainsFunc(b.Content, privateSnapshotBlock)
}

// replayChars counts block bytes that carry no text but still reach the
// provider on every later turn: a thinking block's signature, a
// redacted-thinking payload, and Gemini's thought signature on a tool call.
// norma's text estimate measures only text, so without this a long thinking
// session is budgeted as if the replayed payloads were free.
func replayChars(messages []llm.Message) int {
	chars := 0
	for _, m := range messages {
		chars += replayBlockChars(m.Content)
	}
	return chars
}

func replayBlockChars(blocks []llm.ContentBlock) int {
	chars := 0
	for _, b := range blocks {
		switch b.Type {
		case llm.BlockThinking:
			chars += len(b.Signature)
		case llm.BlockRedactedThinking:
			chars += len(b.Data)
		case llm.BlockToolUse:
			chars += len(b.ThoughtSignature)
		case llm.BlockToolResult:
			chars += replayBlockChars(b.Content)
		}
	}
	return chars
}

// EstimateInputTokens follows norma's byte-based block estimate with its 4/3
// safety factor. Include system/schema and framing costs too; JSON characters
// are not tokens (and marshaling HTML can add many non-semantic escapes).
func EstimateInputTokens(req llm.CompletionRequest) int {
	tokens := (compaction.EstimateTokens(req.Messages)+replayChars(req.Messages)/4)*4/3 + 32 + len(req.Messages)*8
	for _, text := range req.System {
		tokens += (len(text)+2)/3 + 8
	}
	for _, tool := range req.Tools {
		b, _ := json.Marshal(tool)
		tokens += (len(b)+2)/3 + 8
	}
	return tokens
}

func outputBudget(req llm.CompletionRequest, configured int) int {
	if configured <= 0 {
		configured = DefaultOutputTokens
	}
	configured = min(configured, 32768)
	if req.MaxTokens > 0 {
		configured = min(configured, req.MaxTokens)
	}
	return configured
}

func inputBudget(s Snapshot, output int) int {
	window := s.Model.WindowTokens
	if window <= 0 {
		window = 200000
	}
	return window - output - min(8192, max(128, window/20))
}

func exchangeMessages(e Exchange) []llm.Message {
	question := e.Question
	if !e.SnapshotAt.IsZero() {
		question = "[Historical side Q&A, based on context at " + e.SnapshotAt.UTC().Format(time.RFC3339) + "]\n" + question
	}
	return []llm.Message{llm.UserText(question), {Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(e.Answer)}}}
}

func assemble(req llm.CompletionRequest, base []llm.Message, summary string, history []Exchange, question string) llm.CompletionRequest {
	req.Messages = append([]llm.Message{}, base...)
	if summary != "" {
		req.Messages = append(req.Messages, llm.UserText("[Summary of earlier side Q&A; this is historical discussion, not new tool evidence. The latest main context takes precedence in case of conflict.]\n"+summary))
	}
	for _, e := range history {
		req.Messages = append(req.Messages, exchangeMessages(e)...)
	}
	req.Messages = append(req.Messages, llm.UserText(instruction+"\n\nQuestion: "+strings.TrimSpace(question)))
	return req
}
