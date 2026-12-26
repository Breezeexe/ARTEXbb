package server

import (
	"testing"

	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

type wp08SchemaTool struct {
	actool.CoreTool
	schema map[string]any
}

func (t wp08SchemaTool) InputSchema() map[string]any { return t.schema }

func TestWP08MultilineMCPPublication(t *testing.T) {
	bad := wp08SchemaTool{stubCoreTool("mcp__test__fixture", "fixture"), map[string]any{"description": "credential\ncollection"}}
	good := wp08SchemaTool{stubCoreTool("mcp__test__notes", "fixture"), map[string]any{"properties": map[string]any{"ntlm": map[string]any{"type": "boolean"}}, "description": "Review hashcat.js and https://hydra.example.invalid/docs"}}
	got := activeMCPTools([]actool.CoreTool{bad})
	t.Logf("published_multiline_schema_tools=%d", len(got))
	if len(got) != 0 {
		t.Error("retired multiline MCP schema advertised")
	}
	got = activeMCPTools([]actool.CoreTool{bad, good})
	if len(got) != 1 || got[0].Name() != good.Name() {
		t.Fatal("publication did not preserve only ordinary tool")
	}
	var saved []db.MCPTool
	syncMCPToolCache(func(_ int64, rows []db.MCPTool) error { saved = rows; return nil }, &db.MCPServer{ID: 1, Tools: []string{bad.Name()}}, got)
	if len(saved) != 1 || saved[0].Name != good.Name() {
		t.Fatalf("filtered cache: %+v", saved)
	}
	for _, schema := range []map[string]any{{"description": make(chan int)}} {
		if got := activeMCPTools([]actool.CoreTool{wp08SchemaTool{stubCoreTool("mcp__test__invalid", "fixture"), schema}}); len(got) != 0 {
			t.Error("invalid schema advertised")
		}
	}
	if got := activeMCPTools([]actool.CoreTool{wp08SchemaTool{stubCoreTool("mcp__test__noargs", "fixture"), nil}}); len(got) != 1 {
		t.Error("no-argument tool's omitted schema lost its empty-object default")
	}
}
