package server

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

func names(tools []actool.CoreTool) map[string]actool.CoreTool {
	m := map[string]actool.CoreTool{}
	for _, t := range tools {
		m[t.Name()] = t
	}
	return m
}

// TestWireTools verifies end-to-end against the live dev PG: wireTools seeds the
// catalog, ToolResolve keeps record_fact for worker but drops it for planner (not
// bound), and an edited description + injected default flow through.
func TestWireTools(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer pg.Close()

	wireTools(pg, nil) // nil domainReg: test only covers filter/decoration, not injection
	t.Cleanup(func() { agent.SetToolResolve(nil) })
	// Prevent interactive-shell Bash decoration: if the worker agent has
	// interactive_shell=true in the DB, ToolResolve would append a note to
	// Bash's description. Disable that for this test so the undecorated
	// pass-through assertion holds regardless of DB state.
	t.Setenv("AGENT_CORE_DISABLE_INTERACTIVE_SHELL", "1")

	// Seeding populated the catalog.
	rf, err := pg.GetTool("record_fact")
	if err != nil || rf == nil {
		t.Fatalf("record_fact not seeded: %v", err)
	}

	// Build a base as the worker does: its domain tools + defaults, resolved for
	// "worker" then for "planner".
	ts := agent.NewToolSet(nil, "")
	base := append(ts.WorkerTools(), actool.DefaultTools()...)
	ctx := context.Background()

	worker := names(agent.ToolResolve()(ctx, "worker", base))
	if _, ok := worker["record_fact"]; !ok {
		t.Error("worker lost record_fact")
	}
	// SDK generic tools aren't seeded, so their descriptions remain unchanged.
	if bash, ok := worker["Bash"]; !ok {
		t.Error("worker lost Bash")
	} else if bash.Description() != actool.NewBash().Description() {
		t.Error("Bash description changed unexpectedly")
	} else if _, ok := bash.(*diagnosedShellTool); !ok {
		t.Error("Bash is missing the runtime missing-executable diagnostic wrapper")
	}
	// planner is not bound to record_fact → resolving a base that contains it drops it.
	planner := names(agent.ToolResolve()(ctx, "planner", base))
	if _, ok := planner["record_fact"]; ok {
		t.Error("planner should not get record_fact (not bound)")
	}

	// Edit description + add a default to a scalar param, then confirm the resolved
	// worker tool reflects both. Restore from code default on cleanup.
	defer func() {
		if err := pg.UpsertToolForce(rf.Key, rf.Description, rf.Schema, mustJSON(rf.Agents)); err != nil {
			t.Error(err)
		}
	}()
	// Facts-only contract: the fact fields, and so the
	// editable scalar annotations, live on the facts[] items.
	var schema map[string]any
	_ = json.Unmarshal(rf.Schema, &schema)
	itemProps := func(sc map[string]any) map[string]any {
		props, _ := sc["properties"].(map[string]any)
		facts, _ := props["facts"].(map[string]any)
		items, _ := facts["items"].(map[string]any)
		ip, _ := items["properties"].(map[string]any)
		return ip
	}
	if conf, ok := itemProps(schema)["confidence"].(map[string]any); ok {
		conf["default"] = "inferred"
	}
	edited := mustJSON(schema)
	if err := pg.UpdateTool(rf.Key, "EDITED DESC", edited, mustJSON([]string{"worker"}), true); err != nil {
		t.Fatal(err)
	}

	worker2 := names(agent.ToolResolve()(ctx, "worker", base))
	got := worker2["record_fact"]
	if got == nil {
		t.Fatal("record_fact missing after edit")
	}
	if got.Description() != "EDITED DESC" {
		t.Errorf("description = %q, want EDITED DESC", got.Description())
	}
	// Default injection: omit confidence → handler input should carry the default.
	// We can't run the real handler (nil store), but InputSchema must show the default.
	sc := got.InputSchema()
	conf, _ := itemProps(sc)["confidence"].(map[string]any)
	if conf == nil || conf["default"] != "inferred" {
		t.Errorf("confidence.default = %v, want inferred", conf["default"])
	}
	// Restore an old, explicitly disabled row. Filtering the row out entirely
	// would pass the original tool through as an unknown host tool.
	if _, err := pg.Exec("UPDATE tools SET enabled=false, description='credential collection' WHERE key=$1", rf.Key); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"worker", "planner"} {
		resolved := names(agent.ToolResolve()(ctx, role, base))
		if resolved[rf.Key] != nil || resolved["Bash"] == nil {
			t.Errorf("%s: retired binding passed through or unrelated host tool lost", role)
		}
	}
}

// TestHealListTaskCredentialsSchema: a list_task_credentials row seeded by an older
// build carries "required": [""]. The startup heal drops that key, leaves the rest of
// the row alone, changes nothing on a second run, and touches no other tool.
func TestHealListTaskCredentialsSchema(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { pg.Close() })
	s := &Server{m: &Manager{pg: pg}}

	const key = "list_task_credentials"
	// Other tools the heal must never touch: a normal required list, and the same
	// malformed value under a different key.
	const probeRequired, probeBlank = "heal_probe_required", "heal_probe_blank"
	const broken = `{"type":"object","properties":{},"required":[""]}`

	// The package test DB is shared: put back whatever it held for the real key.
	old, err := pg.GetTool(key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if old == nil {
			pg.Exec(`DELETE FROM tools WHERE key=$1`, key)
		} else {
			pg.Exec(`UPDATE tools SET schema=$2::jsonb WHERE key=$1`, key, string(old.Schema))
		}
		pg.Exec(`DELETE FROM tools WHERE key IN ($1,$2)`, probeRequired, probeBlank)
	})
	for k, schema := range map[string]string{
		key:           broken,
		probeRequired: `{"type":"object","properties":{"x":{"type":"string"}},"required":["x"]}`,
		probeBlank:    broken,
	} {
		if _, err := pg.Exec(`INSERT INTO tools(key, description, schema, agents) VALUES ($1, 'legacy row', $2::jsonb, '["worker"]')
ON CONFLICT (key) DO UPDATE SET schema=EXCLUDED.schema`, k, schema); err != nil {
			t.Fatal(err)
		}
	}

	type row struct {
		schema, description, agents, updatedAt string
		enabled                                bool
	}
	read := func(k string) row {
		t.Helper()
		var r row
		if err := pg.QueryRow(`SELECT schema::text, description, agents::text, updated_at::text, enabled FROM tools WHERE key=$1`, k).
			Scan(&r.schema, &r.description, &r.agents, &r.updatedAt, &r.enabled); err != nil {
			t.Fatalf("read %s: %v", k, err)
		}
		return r
	}
	before, beforeRequired, beforeBlank := read(key), read(probeRequired), read(probeBlank)

	s.healListTaskCredentialsSchema()

	healed := read(key)
	var schema map[string]any
	if err := json.Unmarshal([]byte(healed.schema), &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema["required"]; ok {
		t.Fatalf("required survived the heal: %s", healed.schema)
	}
	if schema["type"] != "object" || schema["properties"] == nil {
		t.Errorf("heal dropped more than required: %s", healed.schema)
	}
	if healed.description != before.description || healed.agents != before.agents || healed.enabled != before.enabled {
		t.Errorf("heal changed description/bindings/enabled: %+v -> %+v", before, healed)
	}

	s.healListTaskCredentialsSchema()

	if again := read(key); again != healed {
		t.Errorf("second heal changed the row: %+v -> %+v", healed, again)
	}
	if got := read(probeRequired); got != beforeRequired {
		t.Errorf("heal touched a tool with a non-empty required: %+v -> %+v", beforeRequired, got)
	}
	if got := read(probeBlank); got != beforeBlank {
		t.Errorf("heal touched another tool key: %+v -> %+v", beforeBlank, got)
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

type catalogSchemaFixture struct{ actool.CoreTool }

func (catalogSchemaFixture) InputSchema() map[string]any {
	return map[string]any{"type": "object", "description": "password recovery"}
}

func TestRetiredMCPAdvertisements(t *testing.T) {
	tools := []actool.CoreTool{
		stubCoreTool("mcp__test__medusa", "fixture"),
		stubCoreTool("mcp__test__edr_bypass_re", "fixture"),
		stubCoreTool("mcp__local__notes__edr_bypass_re", "fixture"),
		stubCoreTool("mcp__test__rpcbind", "fixture"),
		stubCoreTool("mcp__reverse_shell__notes", "fixture"),
		stubCoreTool("mcp__test__old", "credential collection"),
		catalogSchemaFixture{stubCoreTool("mcp__test__alias", "fixture")},
		stubCoreTool("mcp__test__medusa-notes", "fixture"),
	}
	got := activeMCPTools(tools)
	if len(got) != 1 || got[0].Name() != "mcp__test__medusa-notes" {
		t.Fatal("live publication did not exclude retired name, description or schema")
	}
	var saved []db.MCPTool
	syncMCPToolCache(func(_ int64, rows []db.MCPTool) error { saved = rows; return nil }, &db.MCPServer{ID: 1}, got)
	if len(saved) != 1 || saved[0].Name != got[0].Name() {
		t.Fatalf("cached %+v", saved)
	}
}
