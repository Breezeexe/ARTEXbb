package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestSkillGapsReport(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	task, err := m.CreateTask("skill gaps", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)
	defer func() { _ = m.pg.DeleteTask(taskID) }()
	defer func() { _, _ = m.pg.Exec(`DELETE FROM skill_usage WHERE task_id=$1`, taskID) }()

	if _, err := m.pg.Exec(`
INSERT INTO skill_usage(skill,agent_key,task_id,found) VALUES
 ('rsi-test-graphql','worker',$1,false),
 ('rsi-test-graphql','worker',$1,false),
 ('rsi-test-graphql','worker',$1,true),
 ('rsi-test-cloud','worker',$1,false),
 ('rsi-test-known','worker',$1,true),
 ('ad-network-audit','worker',$1,false),
 ('ad-network-audit','worker',$1,false),
 ('ad-network-audit','worker',$1,false),
 ('ad-network-audit','worker',$1,true),
 ('rsi-test-restored','worker',$1,false)`, taskID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	root := t.TempDir()
	skillCatalogFixture(t, root, "rsi-test-restored", "name: cloud-k8s-audit", "inert")
	s := New(ctx, m, root, t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	rec := get("/api/skill-gaps")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Gaps []struct {
			Skill    string `json:"skill"`
			AgentKey string `json:"agent_key"`
			Misses   int    `json:"misses"`
			Hits     int    `json:"hits"`
		} `json:"gaps"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	bySkill := map[string]struct {
		misses, hits int
		agent        string
	}{}
	for _, g := range out.Gaps {
		bySkill[g.Skill] = struct {
			misses, hits int
			agent        string
		}{g.Misses, g.Hits, g.AgentKey}
	}
	if got := bySkill["rsi-test-graphql"]; got.misses != 2 || got.hits != 1 || got.agent != "worker" {
		t.Fatalf("graphql gap=%+v want misses=2 hits=1 agent=worker", got)
	}
	if got := bySkill["rsi-test-cloud"]; got.misses != 1 {
		t.Fatalf("cloud gap=%+v want misses=1", got)
	}
	if _, ok := bySkill["rsi-test-known"]; ok {
		t.Fatal("a hit-only skill must not appear in the miss report")
	}
	for _, retired := range []string{"ad-network-audit", "rsi-test-restored"} {
		if _, ok := bySkill[retired]; ok {
			t.Fatalf("retired skill %q became a suggestion", retired)
		}
	}
	missing := get("/api/skills/missing")
	if missing.Code != http.StatusOK {
		t.Fatalf("missing skills: status=%d body=%s", missing.Code, missing.Body)
	}
	var misses struct{ Missing []db.SkillStat }
	if err := json.Unmarshal(missing.Body.Bytes(), &misses); err != nil {
		t.Fatal(err)
	}
	havePermitted := false
	for _, stat := range misses.Missing {
		switch stat.Skill {
		case "ad-network-audit", "rsi-test-restored":
			t.Fatalf("retired skill became a missing-skill suggestion: %+v", stat)
		case "rsi-test-graphql":
			havePermitted = true
		}
	}
	if !havePermitted {
		t.Fatalf("missing-skill API lost the legitimate suggestion: %+v", misses)
	}
	history := get("/api/skills/ad-network-audit/usage")
	var calls struct{ Calls []db.SkillCall }
	if history.Code != http.StatusOK {
		t.Fatalf("history status=%d body=%s", history.Code, history.Body)
	}
	if err := json.Unmarshal(history.Body.Bytes(), &calls); err != nil || len(calls.Calls) != 1 || calls.Calls[0].TaskID != taskID {
		t.Fatalf("retired skill's history lost: %+v (%v)", calls, err)
	}

	first := out.Gaps[0].Skill
	if first != "rsi-test-graphql" {
		t.Fatalf("ordering: first=%q want rsi-test-graphql (highest misses)", first)
	}

	rec = get("/api/skill-gaps?limit=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("limit status=%d body=%s", rec.Code, rec.Body.String())
	}
	var limited struct {
		Gaps []struct {
			Skill string `json:"skill"`
		} `json:"gaps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &limited); err != nil {
		t.Fatal(err)
	}
	if len(limited.Gaps) != 1 || limited.Gaps[0].Skill != "rsi-test-graphql" {
		t.Fatalf("limit=1 returned %+v", limited.Gaps)
	}
	if rec := get("/api/skill-gaps?limit=abc"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad limit status=%d want 400", rec.Code)
	}
}
