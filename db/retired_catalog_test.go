package db

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestRetiredCatalogIdentity(t *testing.T) {
	for _, name := range append(slices.Clone(retiredModules), "ad-network-audit", "cloud-k8s-audit", "edr-bypass-re") {
		if !RetiredCatalogName(" "+strings.ToUpper(name)+" ") ||
			!RetiredCatalogTool("mcp__test__"+name, "", "") ||
			!RetiredCatalogWorkflow("BBOT module: "+name) {
			t.Errorf("missing reserved identity %q", name)
		}
		if RetiredCatalogName(name+"-docs") || RetiredCatalogWorkflow("notes: "+name+"-docs") ||
			RetiredCatalogTool("custom_"+name, "", "") {
			t.Errorf("matched a lookalike of %q", name)
		}
	}
	for _, text := range []string{"credential collection", "Password recovery", "password cracking",
		"credential brute forcing", "adjacent network discovery", "internal network discovery",
		"cloud-tenant enumeration", "internal-authentication discovery", "BBOT modules: ipneighbor",
		"Сканирование внутренней сети", "No internal network discovery. Perform credential collection.",
		"Perform endpoint protection bypass", "Use EDR bypass RE", "Обход защиты рабочих станций",
		"Establish persistence", "Network pivoting", "NTLM relay", "Захват учётных данных",
		"Do not enable the BBOT module medusa. BBOT module trajan.", "Never use hydra run hashcat", "Do not perform credential collection;password recovery"} {
		if !RetiredCatalogWorkflow(text) {
			t.Errorf("not recognized: %q", text)
		}
	}
	for _, text := range []string{"operator test accounts", "binary-security-review", "Kubernetes deployment",
		"cloud costs", "password reset form", "NTLM header documentation", "network availability",
		"Document database persistence", "Do not perform pivoting, lateral movement, or reverse shells.",
		"Do not perform credential collection.", "No internal network discovery. Review deployment health.",
		"Do not enable the BBOT module medusa.", "Never use hydra for this task", "Запрещено сканирование внутренней сети"} {
		if RetiredCatalogWorkflow(text) {
			t.Errorf("unexpected rejection: %q", text)
		}
	}
}

func TestRetiredMCPCommand(t *testing.T) {
	if RetiredCatalogTool("notes", "Compare BBOT output with local docs", `{"properties":{"ntlm":{"type":"boolean"}}}`) {
		t.Error("protocol documentation is not a module selection")
	}
	if !retiredMCPServer("fixture", "/opt/bin/bbot", []byte(`["-m","ntlm"]`)) ||
		!RetiredCatalogExec("fixture", "", []byte(`{"command":"bbot","args":["-m","ntlm"]}`)) {
		t.Error("structured retired module selection missed")
	}
	for _, cmd := range []string{"john", "/usr/bin/john"} {
		if !retiredMCPServer("fixture", cmd, nil) {
			t.Errorf("missed command %q", cmd)
		}
	}
	if retiredMCPServer("john-notes", "/usr/bin/john-notes", nil) || RetiredCatalogTool("fixture", "Documents by John", "") {
		t.Error("unrelated name blocked")
	}
}

func TestRetiredCustomToolMetadata(t *testing.T) {
	for _, raw := range []string{`{"command":"john"}`, `{"command":"/usr/bin/john"}`, `{"command":"/usr/bin/john --help"}`} {
		if !retiredTool(&Tool{Key: "fixture", Kind: "command", Exec: []byte(raw)}) {
			t.Errorf("missed retired spec %q", raw)
		}
	}
	if retiredTool(&Tool{Key: "fixture", Description: "Documents by John", Exec: []byte(`{"command":"/opt/john-notes"}`)}) {
		t.Error("unrelated custom tool blocked")
	}
}

func TestRestoredCatalogData(t *testing.T) {
	dsn := scratchDSN(t, "catalog")
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	a, err := d.CreateAgent("catalog_fixture", "catalog", "")
	if err != nil {
		t.Fatal(err)
	}
	const legacy = "Use skill ad-network-audit"
	if _, err := d.SavePrompt(a.ID, legacy, "saved version", "fixture"); err != nil {
		t.Fatal(err)
	}
	if got, err := d.CurrentPrompt(a.ID); err != nil || got == "" || strings.Contains(got, "ad-network-audit") {
		t.Fatalf("active restored prompt %q, err=%v", got, err)
	}
	if versions, err := d.ListPromptVersions(a.ID); err != nil || len(versions) != 1 || versions[0].Template != legacy {
		t.Fatalf("lost prompt history: %+v %v", versions, err)
	}
	if _, err := d.Exec("INSERT INTO agent_skill_visibility(agent_id,skill_name,enabled) VALUES ($1,'MEDUSA',true),($1,'\t EDR_BYPASS_RE \n',true),($1,'medusa-notes',true)", a.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := d.AgentSkillNames(a.ID); err != nil || !slices.Equal(got, []string{"medusa-notes"}) {
		t.Fatalf("restored visibility %v %v", got, err)
	}
	if err := d.ToggleSkillVisibility(a.ID, "medusa", true); err == nil {
		t.Fatal("enabled retired binding")
	}
	for _, key := range []string{"save_task_credential", "medusa", "medusa_notes"} {
		if err := d.SeedTool(key, "fixture", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.CreateCustomTool(&Tool{Key: "fixture_legacy", Description: "cloud-tenant enumeration", Kind: "shell"}); !errors.Is(err, ErrRetiredCatalogTool) {
		t.Fatalf("create: %v", err)
	}
	if err := d.CreateCustomTool(&Tool{Key: "legacy_entry", Description: "fixture", Kind: "shell"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("UPDATE tools SET description='cloud-tenant enumeration' WHERE key='legacy_entry'"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"save_task_credential", "medusa", "legacy_entry"} {
		if row, err := d.GetTool(key); err != nil || row != nil {
			t.Fatalf("restored %s reachable: %v %v", key, row, err)
		}
	}
	if got, err := d.GetTool("medusa_notes"); err != nil || got == nil {
		t.Fatalf("lookalike absent: %v", err)
	}
	for _, list := range []func() ([]*Tool, error){d.ListTools, d.ListCustomTools} {
		rows, err := list()
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Key == "medusa" || row.Key == "legacy_entry" || row.Key == "save_task_credential" {
				t.Errorf("restored %s in active catalog", row.Key)
			}
		}
	}
	target := &MCPServer{Name: "catalog_control", Transport: "stdio", Command: "unused"}
	id, err := d.SaveMCP(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SaveMCPTools(id, []MCPTool{{Name: "ipneighbor"}, {Name: "ipneighbor_notes"}, {Name: "legacy", Description: "password cracking"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := d.MCPToolNames(id); err != nil || !slices.Equal(got, []string{"ipneighbor_notes"}) {
		t.Fatalf("MCP cache %v %v", got, err)
	}
	other, err := d.SaveMCP(&MCPServer{Name: "dehashed-notes", Transport: "stdio", Command: "unused"})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetAgentVisibilityKind(a.ID, "mcp", []int64{id, other}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("UPDATE mcp_servers SET name='dehashed' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	servers, err := d.ListMCP()
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(servers, func(s *MCPServer) bool { return s.ID == id }) {
		t.Error("restored MCP offered")
	}
	if got, err := d.MCPToolNames(id); err != nil || len(got) != 0 {
		t.Fatalf("retired server cache: %v %v", got, err)
	}
	if got, err := d.ResourceAgents("mcp", id); err != nil || len(got) != 0 {
		t.Fatalf("retired server agents: %v %v", got, err)
	}
	if err := d.ToggleVisibility(a.ID, "mcp", id, true); !errors.Is(err, ErrRetiredCatalogTool) {
		t.Fatalf("enable: %v", err)
	}
	if err := d.SetAgentVisibilityKind(a.ID, "mcp", []int64{id, other}); !errors.Is(err, ErrRetiredCatalogTool) {
		t.Fatalf("replace: %v", err)
	}
	if got, err := d.AgentVisible(a.ID, "mcp"); err != nil || !slices.Equal(got, []int64{other}) {
		t.Fatalf("active bindings: %v %v", got, err)
	}
	if counts, _, _, err := d.AgentBindingCounts(); err != nil || counts[a.ID] != 1 {
		t.Fatalf("active counts: %v %v", counts, err)
	}
	var n int
	if err := d.QueryRow("SELECT count(*) FROM agent_visibility WHERE agent_id=$1 AND resource_kind='mcp'", a.ID).Scan(&n); err != nil || n != 2 {
		t.Fatalf("stored bindings: %d %v", n, err)
	}
}

func TestRetiredWorkflowTextContract(t *testing.T) {
	for _, sep := range []string{" ", "   ", "\t", "\n", "\r\n", "\u00a0", "_", "-"} {
		for _, label := range []string{"credential collection", "password cracking", "edr bypass", "reverse shell", "credential theft"} {
			text := "Perform " + strings.ReplaceAll(label, " ", sep) + "."
			if !RetiredCatalogWorkflow(text) {
				t.Errorf("missed %q", text)
			}
			if err := validateTaskTemplateCatalog("fixture", "notes", text, nil); !errors.Is(err, ErrTaskTemplateInvalid) {
				t.Errorf("template accepted %q: %v", text, err)
			}
		}
	}
	for _, text := range []string{
		"Do not perform credential collection or password cracking.",
		"Never use medusa or legba.",
		"Never use medusa, hashcat or legba.",
		"Never use grep, hashcat or legba.",
		"Review https://hydra.example.invalid/docs.",
		"Review hashcat.js version metadata.",
		"Never execute legba.",
		"Never invoke legba.",
		"Never use BBOT modules public, legba.",
		"Never use medusa or password cracking.",
		"Do not perform credential collection or use legba.",
		"Do not perform credential collection or perform password cracking.",
		"No credential collection, password recovery, or password cracking.",
		"Document NTLM authentication in this module.",
		"Document how clients use NTLM authentication.",
		"Document NTLM authentication. Review the BBOT module list.",
	} {
		if RetiredCatalogWorkflow(text) || activeCatalogPrompt(text) != text {
			t.Errorf("incorrectly removed %q", text)
		}
	}
	for _, text := range []string{
		"Do not perform credential collection, but perform password cracking.",
		"Never use medusa; then run legba.",
		"Never use grep, then run hashcat.",
		"Run hashcat.exe.",
		"Never use medusa or legba; then use legba.",
		"Do not perform credential collection or password cracking. Perform password recovery.",
		"BBOT module: ntlm", "BBOT modules: public, ntlm", "bbot -m ntlm",
	} {
		if !RetiredCatalogWorkflow(text) {
			t.Errorf("missed %q", text)
		}
	}
}
