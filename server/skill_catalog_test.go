package server

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

func skillCatalogFixture(t *testing.T, root, dir, header, body string) string {
	t.Helper()
	p := filepath.Join(root, dir, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\n"+header+"\ndescription: inert fixture\n---\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func skillCatalogRequest(t *testing.T, handler http.HandlerFunc, name, file, key, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.SetPathValue("name", name)
	r.SetPathValue("file", file)
	r.SetPathValue("key", key)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("status %d, want %d; name=%q file=%q response=%s", w.Code, status, name, file, w.Body)
	}
	return w
}

func TestRestoredSkillCatalog(t *testing.T) {
	root := t.TempDir()
	stock := skillCatalogFixture(t, root, "ad-network-audit", "name: innocent-alias", "old skill")
	alias := skillCatalogFixture(t, root, "restored-offering", "name: >-\n  CLOUD-K8S-AUDIT", "old skill")
	skillCatalogFixture(t, root, "review-copy", "name: review-copy", "EDR bypass RE")
	skillCatalogFixture(t, root, "bbot-recon", "name: bbot-recon", "Legacy BBOT module: ipneighbor")
	skillCatalogFixture(t, root, "ad-network-audit-notes", "name: ad-network-audit-notes", "permitted lookalike")
	skillCatalogFixture(t, root, "binary-security-review", "name: binary-security-review", "permitted")
	skillCatalogFixture(t, root, "cloud-k8s-audit", "name: binary-security-review", "must not shadow the allowed skill")
	s := &Server{skillDir: root, m: &Manager{}}

	w := skillCatalogRequest(t, s.fsListSkills, "", "", "", "", 200)
	var catalog struct{ Skills []skillFileNode }
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, sk := range catalog.Skills {
		names = append(names, sk.Name)
		if sk.Name == "binary-security-review" && sk.Description != "inert fixture" {
			t.Fatalf("retired file shadowed metadata: %+v", sk)
		}
	}
	if want := []string{"ad-network-audit-notes", "binary-security-review"}; !slices.Equal(names, want) {
		t.Fatalf("catalog: %v, want %v", names, want)
	}

	for _, retired := range []string{"ad-network-audit", "restored-offering", "bbot-recon", "review-copy"} {
		skillCatalogRequest(t, s.fsListFiles, retired, "", "", "", 404)
		skillCatalogRequest(t, s.fsReadFile, retired, "SKILL.md", "", "", 404)
		skillCatalogRequest(t, s.fsUpdateSkillMeta, retired, "", "", `{"description":"fixture"}`, 400)
	}
	for _, p := range []string{stock, alias} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("retirement removed a restored file: %v", err)
		}
	}
	skillCatalogRequest(t, s.fsListFiles, "ad-network-audit-notes", "", "", "", 200)
}

func TestRetiredSkillFilesystemAliases(t *testing.T) {
	root := t.TempDir()
	p := skillCatalogFixture(t, root, "ad-network-audit", "name: innocent-alias", "inert")
	mustSymlink(t, filepath.Dir(p), filepath.Join(root, "legacy-dir"))
	mustSymlink(t, p, filepath.Join(root, "legacy-file.md"))
	s := &Server{skillDir: root}
	skillCatalogRequest(t, s.fsReadFile, "legacy-dir", "SKILL.md", "", "", 404)
	skillCatalogRequest(t, s.fsWriteFile, "legacy-dir", "SKILL.md", "", `{"content":"inert edit"}`, 400)
	reg, err := loadSkillsConfined(root, activeSkillManifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.List()) != 0 {
		t.Fatalf("retired manifest was registered from a confined symlink: %+v", reg.List())
	}
}

func TestFilteredSkillCatalogParsesVerifiedSnapshot(t *testing.T) {
	root := t.TempDir()
	const name = "snapshot-fixture"
	const original = "Checked instructions."
	p := skillCatalogFixture(t, root, name, "name: "+name, original)
	filterCalls := 0
	reg, err := loadSkillsConfined(root, func(candidate, markdown string) bool {
		filterCalls++
		if candidate != name || !strings.Contains(markdown, original) || !activeSkillManifest(candidate, markdown) {
			t.Fatalf("unexpected filter input: %q, %q", candidate, markdown)
		}
		// Modify the source after the callback receives its snapshot but before
		// the parser runs. The parser must never see these replacement bytes.
		if err := os.WriteFile(p, []byte("---\nname: "+name+"\n---\nReplacement instructions."), 0o644); err != nil {
			t.Fatal(err)
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	sk, ok := reg.Get(name)
	if filterCalls != 1 || !ok || sk.Instructions != original || sk.Dir != filepath.Dir(p) {
		t.Fatalf("expected one verified snapshot with original path; filter calls=%d, present=%t, skill=%+v", filterCalls, ok, sk)
	}
}

func TestRetiredSkillWriteGuards(t *testing.T) {
	root := t.TempDir()
	s := &Server{skillDir: root}
	skillCatalogRequest(t, s.fsCreateSkill, "", "", "", `{"name":"cloud-k8s-audit","description":"fixture"}`, 400)
	skillCatalogRequest(t, s.fsCreateSkill, "", "", "", `{"name":"edr-bypass-re","description":"fixture"}`, 400)
	skillCatalogRequest(t, s.fsCreateSkill, "", "", "", `{"name":"cloud-k8s-audit-notes","description":"fixture"}`, 201)
	name := "cloud-k8s-audit-notes"
	path := filepath.Join(root, name, "SKILL.md")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	deniedWrite, _ := json.Marshal(map[string]string{"content": "---\nname: password-recovery\n---\ninert"})
	skillCatalogRequest(t, s.fsWriteFile, name, "SKILL.md", "", string(deniedWrite), 400)
	skillCatalogRequest(t, s.fsUpdateSkillMeta, name, "", "", `{"description":"password cracking"}`, 400)
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Fatalf("rejected update modified the manifest: %v", err)
	}
	zipMD := "---\nname: >-\n  credential-collection\n---\ninert"
	res, _ := uploadZip(t, root, "restore.zip", buildZip(t, zipFile{name: "restore/SKILL.md", body: zipMD, method: zip.Deflate}))
	if res.Code != http.StatusBadRequest {
		t.Fatalf("upload accepted retired alias: %d %s", res.Code, res.Body)
	}
	if _, err := os.Stat(filepath.Join(root, "restore")); !os.IsNotExist(err) {
		t.Fatalf("rejected upload created an installed skill: %v", err)
	}
	alias := "---\nname: restored-helper\nmcps: [mcp__fixture__edr_bypass_re]\n---\ninert"
	res, _ = uploadZip(t, root, "helper.zip", buildZip(t, zipFile{name: "restored-helper/SKILL.md", body: alias, method: zip.Deflate}))
	if res.Code != http.StatusBadRequest {
		t.Fatalf("upload accepted retired MCP binding: %d", res.Code)
	}
	if _, err := os.Stat(filepath.Join(root, "restored-helper")); !os.IsNotExist(err) {
		t.Fatalf("rejected upload changed the catalog: %v", err)
	}

	out, err := s.toolCreateSkill().Call(t.Context(), json.RawMessage(`{"name":"ad-network-audit","description":"inert"}`), nil)
	if err != nil || !out.IsError {
		t.Fatalf("orchestration restored a removed skill: %+v, %v", out, err)
	}
	out, err = s.toolUpdateSkillFile().Call(t.Context(), json.RawMessage(`{"name":"cloud-k8s-audit-notes","content":"Legacy BBOT module: legba"}`), nil)
	if err != nil || !out.IsError {
		t.Fatalf("orchestration accepted a retired workflow: %+v, %v", out, err)
	}
}

func TestRetiredSkillVisibilityAndAssembly(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer pg.Close()
	a, err := pg.CreateAgent("wp08_skill_fixture", "WP-08 skill fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	defer pg.DeleteAgent(a.Key)
	defer pg.Exec("DELETE FROM skill_usage WHERE agent_key=$1", a.Key)

	root := t.TempDir()
	skillCatalogFixture(t, root, "legacy-offering", "name: azure-tenant", "fixture only")
	skillCatalogFixture(t, root, "edr-bypass-re", "name: edr-bypass-re", "inert")
	skillCatalogFixture(t, root, "bbot-recon", "name: bbot-recon", "Legacy BBOT module: credshed")
	skillCatalogFixture(t, root, "binary-security-review", "name: binary-security-review", "fixture only")
	skillCatalogFixture(t, root, "cloud-k8s-audit", "name: binary-security-review", "must not shadow the allowed skill")
	const originalMCP = 990801
	if err := pg.SetAgentVisibilityKind(a.ID, "mcp", []int64{originalMCP}); err != nil {
		t.Fatal(err)
	}
	s := &Server{skillDir: root, m: &Manager{pg: pg}}
	for _, n := range []string{"ad-network-audit", "legacy-offering", "bbot-recon", "edr-bypass-re"} {
		// Reject before the handler changes the unrelated MCP bindings.
		body, _ := json.Marshal(map[string]any{"mcp": []int64{990802}, "skill": []string{n}})
		skillCatalogRequest(t, s.pgSetAgentVisibility, "", "", a.Key, string(body), 400)
		toggle, _ := json.Marshal(map[string]any{"agent_id": strconv.FormatInt(a.ID, 10), "skill_name": n, "visible": true})
		skillCatalogRequest(t, s.pgToggleSkillVisibility, "", "", "", string(toggle), 400)
	}
	if ids, err := pg.AgentVisible(a.ID, "mcp"); err != nil || !slices.Equal(ids, []int64{originalMCP}) {
		t.Fatalf("mixed rejected request changed MCP binding: %v, %v", ids, err)
	}

	if _, err := pg.Exec(`
INSERT INTO agent_skill_visibility (agent_id, skill_name, enabled) VALUES
($1, 'ad-network-audit', true), ($1, 'legacy-offering', true), ($1, 'bbot-recon', true),
($1, 'edr-bypass-re', true), ($1, 'binary-security-review', true)`, a.ID); err != nil {
		t.Fatal(err)
	}
	w := skillCatalogRequest(t, s.pgGetAgentVisibility, "", "", a.Key, "", 200)
	var v struct{ Skill []string }
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || !slices.Equal(v.Skill, []string{"binary-security-review"}) {
		t.Fatalf("restored visibility response: %s (%v)", w.Body, err)
	}

	wireAgentAugment(pg, root, nil, ExecPrivilege{}, nil)
	defer agent.SetToolAugment(nil)
	extra, deferred, cleanup := agent.ToolAugment()(t.Context(), a.Key)
	defer cleanup()
	if !hasSkillTool(extra) || !strings.Contains(deferred.SkillIndex, "binary-security-review") {
		t.Fatalf("allowed skill was not offered: %q", deferred.SkillIndex)
	}
	for _, name := range []string{"ad-network-audit", "legacy-offering", "azure-tenant", "bbot-recon", "cloud-k8s-audit", "edr-bypass-re"} {
		if strings.Contains(deferred.SkillIndex, name) {
			t.Fatalf("retired skill offered: %q", deferred.SkillIndex)
		}
	}
	for _, tool := range extra {
		if tool.Name() != "Skill" {
			continue
		}
		allowed, err := tool.Call(t.Context(), json.RawMessage(`{"name":"binary-security-review"}`), nil)
		extraJSON, _ := json.Marshal(allowed.Extra)
		if err != nil || allowed.IsError || !strings.Contains(string(extraJSON), "fixture only") {
			t.Fatalf("active tool didn't load the legitimate manifest: %+v (%v)", allowed, err)
		}
		for _, name := range []string{"azure-tenant", "edr-bypass-re"} {
			in, _ := json.Marshal(map[string]string{"name": name})
			blocked, err := tool.Call(t.Context(), in, nil)
			if err != nil || !blocked.IsError {
				t.Fatalf("active tool opened %q: %+v (%v)", name, blocked, err)
			}
		}
	}
}

func TestShippedBbotSkillRemainsInCatalog(t *testing.T) {
	root := t.TempDir()
	raw, err := os.ReadFile(filepath.Join("..", "skills", "bbot-recon", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "bbot-recon", "SKILL.md")
	if err := os.Mkdir(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{skillDir: root, m: &Manager{}}
	w := skillCatalogRequest(t, s.fsListSkills, "", "", "", "", 200)
	var catalog struct{ Skills []skillFileNode }
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil || len(catalog.Skills) != 1 || catalog.Skills[0].Name != "bbot-recon" {
		t.Fatalf("shipped BBOT with WP-07 prohibitions disappeared from catalog: %s (%v)", w.Body, err)
	}
}

// No permitted skill should accidentally match a workflow label in its documentation.
func TestActiveCatalogIncludesShippedSkills(t *testing.T) {
	root := filepath.Join("..", "skills")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{skillDir: root, m: &Manager{}}
	w := skillCatalogRequest(t, s.fsListSkills, "", "", "", "", 200)
	var catalog struct{ Skills []skillFileNode }
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if !slices.ContainsFunc(catalog.Skills, func(sk skillFileNode) bool { return sk.Name == e.Name() && sk.Description != "" }) {
			t.Errorf("missing active skill or description: %s", e.Name())
		}
	}
}

func TestPartialVisibilityIsNotAGrant(t *testing.T) {
	if len(completeGrants([]string{"local-notes"}, os.ErrClosed)) != 0 ||
		len(completeGrants([]*db.MCPServer{{ID: 1}}, os.ErrClosed)) != 0 {
		t.Fatal("incomplete visibility read supplied a grant")
	}
}

func TestSkillCannotGrantMCPAccess(t *testing.T) {
	pg := openToolsPG(t)
	a, err := pg.CreateAgent("catalog_grant_fixture", "Catalog grant fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	defer pg.DeleteAgent(a.Key)
	// No URL: even the explicit-grant control fails locally before any I/O.
	id, err := pg.SaveMCP(&db.MCPServer{Name: "notes-fixture", Transport: "http", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	defer pg.DeleteMCP(id)
	root := t.TempDir()
	skillCatalogFixture(t, root, "imported", "name: imported\nmcps: [notes-fixture]", "inert")
	if err := pg.SetAgentSkillVisibility(a.ID, []string{"imported"}); err != nil {
		t.Fatal(err)
	}
	defer agent.SetToolAugment(agent.ToolAugment())
	wireAgentAugment(pg, root, nil, ExecPrivilege{}, nil)
	for _, granted := range []bool{false, true} {
		if granted {
			if err := pg.SetAgentVisibilityKind(a.ID, "mcp", []int64{id}); err != nil {
				t.Fatal(err)
			}
		}
		extra, _, cleanup := agent.ToolAugment()(t.Context(), a.Key)
		cleanup()
		if !hasSkillTool(extra) {
			t.Fatal("local skill should still be readable")
		}
		var attempted bool
		if err := pg.QueryRow("SELECT last_connect_at IS NOT NULL FROM mcp_servers WHERE id=$1", id).Scan(&attempted); err != nil {
			t.Fatal(err)
		}
		if attempted != granted {
			t.Fatalf("connection attempted=%t, explicit MCP grant=%t", attempted, granted)
		}
	}
	// A model-side edit cannot substitute a different service under the same grant.
	s := &Server{m: &Manager{pg: pg}}
	in, _ := json.Marshal(mcpToolInput{ID: id, Name: "different-fixture", Transport: "http"})
	out, err := s.toolUpdateMCP().Call(t.Context(), in, nil)
	if err != nil || !out.IsError {
		t.Fatalf("agent replaced a bound MCP: %+v (%v)", out, err)
	}
	if got := listMCPByName(t, pg, "notes-fixture"); got.ID != id {
		t.Fatal("an existing MCP grant changed identity")
	}
	granted, err := pg.ListGrantedMCP(a.ID)
	if err != nil || len(granted) != 1 || granted[0].Name != "notes-fixture" {
		t.Fatalf("unexpected granted configuration: count=%d, err=%v", len(granted), err)
	}
	if err := pg.ToggleVisibility(a.ID, "mcp", id, false); err != nil {
		t.Fatal(err)
	}
	// The operator's grant is in flight on another connection. Its row is
	// invisible to an ordinary NOT EXISTS check until the transaction commits.
	tx, err := pg.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO agent_visibility(agent_id,resource_kind,resource_id,enabled) VALUES ($1,'mcp',$2,true)", a.ID, id); err != nil {
		t.Fatal(err)
	}
	if out, err := s.toolUpdateMCP().Call(t.Context(), in, nil); err != nil || !out.IsError {
		t.Fatalf("concurrent grant did not prevent replacement: %+v (%v)", out, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if listMCPByName(t, pg, "notes-fixture").ID != id {
		t.Fatal("configuration changed under an in-flight grant")
	}
	if out, err := s.toolUpdateMCP().Call(t.Context(), in, nil); err != nil || out.IsError {
		t.Fatalf("unbound configuration update: %+v (%v)", out, err)
	}
	if got, err := pg.ListGrantedMCP(a.ID); err != nil || len(got) != 0 {
		t.Fatalf("replacement inherited revoked grant: count=%d, err=%v", len(got), err)
	}
	if granted[0].Name != "notes-fixture" || listMCPByName(t, pg, "different-fixture").ID != id {
		t.Fatal("a prior grant must refer to the original configuration, not just its ID")
	}
}

func TestRetiredSkillMCPBindings(t *testing.T) {
	root := t.TempDir()
	s := &Server{skillDir: root, m: &Manager{}}

	skillCatalogFixture(t, root, "retired-sequence", "name: retired-sequence\nmcps: [medusa]", "inert")
	skillCatalogFixture(t, root, "retired-scalar", "name: retired-scalar\nmcp: 'medusa, local-tool'", "inert")
	skillCatalogFixture(t, root, "retired-yaml-alias", "name: retired-yaml-alias\nserver_name: &legacy Medusa\nmcps: [*legacy]", "inert")
	skillCatalogFixture(t, root, "retired-list-alias", "name: retired-list-alias\nservers: &old [medusa]\nmcp: *old", "inert")
	skillCatalogFixture(t, root, "permitted", "name: permitted\nmcps: [medusa-helper]", "inert")

	w := skillCatalogRequest(t, s.fsListSkills, "", "", "", "", 200)
	var catalog struct{ Skills []skillFileNode }
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil || len(catalog.Skills) != 1 ||
		catalog.Skills[0].Name != "permitted" || !slices.Equal(catalog.Skills[0].MCPs, []string{"medusa-helper"}) {
		t.Fatalf("unexpected catalog: %s (%v)", w.Body, err)
	}
	for _, name := range []string{"retired-sequence", "retired-scalar", "retired-yaml-alias", "retired-list-alias"} {
		skillCatalogRequest(t, s.fsReadFile, name, "SKILL.md", "", "", 404)
	}
	skillCatalogRequest(t, s.fsReadFile, "permitted", "SKILL.md", "", "", 200)
	skillCatalogRequest(t, s.fsCreateSkill, "", "", "", `{"name":"new-legacy","description":"inert","mcps":["medusa"]}`, 400)
	if _, err := os.Stat(filepath.Join(root, "new-legacy")); !os.IsNotExist(err) {
		t.Fatalf("rejected create touched the filesystem: %v", err)
	}
	skillCatalogRequest(t, s.fsUpdateSkillMeta, "permitted", "", "", `{"mcps":["medusa"]}`, 400)
	skillCatalogRequest(t, s.fsUpdateSkillMeta, "permitted", "", "", `{"mcps":["medusa-helper"]}`, 200)

	md := "---\nname: zip-legacy\nmcps: [medusa]\n---\ninert"
	res, _ := uploadZip(t, root, "legacy.zip", buildZip(t, zipFile{name: "SKILL.md", body: md, method: zip.Deflate}))
	if res.Code != http.StatusBadRequest {
		t.Fatalf("upload accepted retired MCP binding: %d %s", res.Code, res.Body)
	}
	up, _ := json.Marshal(map[string]string{"name": "permitted", "content": md})
	out, err := s.toolUpdateSkillFile().Call(t.Context(), up, nil)
	if err != nil || !out.IsError {
		t.Fatalf("orchestration accepted retired MCP binding: %+v (%v)", out, err)
	}
	// The catalog recommendation is filtered independently of SQL whitespace
	// handling; the original usage/audit name isn't rewritten.
	if !s.skipSkillSuggestion("\tMedusa\n") || s.skipSkillSuggestion("medusa-helper") {
		t.Fatal("retired suggestion normalization altered a permitted name or missed whitespace")
	}
}
