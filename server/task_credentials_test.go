package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestCancelledCredentialCreation(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.m.createTaskWithContext(ctx, "cancelled creation", "test cancellation", db.TaskCreateOptions{
		Credentials: []db.TaskCredentialInput{{Domain: "example.test", Username: "user"}},
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("create task: got %v, want context cancellation", err)
	}
}

// Task credentials (#3): declared at creation, listed/upserted/deleted via the
// API, and recorded by the agent path (ExplorationStore upsert, source=agent).
func TestTaskCredentialsFlow(t *testing.T) {
	s, _, request := trafficEvidenceServer(t)

	// Create a task carrying two credentials: one complete, one "agent generates".
	var created struct {
		ID string `json:"id"`
	}
	description := fmt.Sprintf("rejected credential task %d", time.Now().UnixNano())
	resp := request("POST", "/api/tasks", fmt.Sprintf(`{
		"description": %q,
		"goal": "Verify credential handling against the lab target at http://127.0.0.1:9/v1 and record the outcome.",
		"credentials": [
			{"domain": "target.example.com", "username": "alias@test", "password": "s3cret!", "note": "program alias account"},
			{"domain": "target.example.com", "username": "", "password": ""}
		]
	}`, description))
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("an entry without a username must be rejected, got HTTP %d: %s", resp.Code, resp.Body.String())
	}

	var persisted bool
	if err := s.m.PG().QueryRow(`SELECT EXISTS (SELECT 1 FROM tasks WHERE description = $1)
		OR EXISTS (SELECT 1 FROM explorations WHERE description = $1)`, description).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if persisted {
		t.Fatal("rejected credentials left a task or exploration behind")
	}

	resp = request("POST", "/api/tasks", `{
		"description": "credential flow test",
		"goal": "Verify credential handling against the lab target at http://127.0.0.1:9/v1 and record the outcome.",
		"credentials": [
			{"domain": "target.example.com", "username": "alias@test", "password": "s3cret!", "note": "program alias account"},
			{"domain": "app.target.example.com", "username": "agent-account", "password": ""}
		]
	}`)
	if resp.Code != http.StatusCreated {
		t.Fatalf("create with credentials failed, HTTP %d: %s", resp.Code, resp.Body.String())
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("bad create response: %s", resp.Body.String())
	}
	taskNum := json.Number(created.ID)
	id, err := taskNum.Int64()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.m.pg.DeleteTask(id)
		_, _ = s.m.PG().Exec(`DELETE FROM assets WHERE type = 'ip' AND ip = '127.0.0.1'`)
	})

	// List: both rows, user source, order stable.
	resp = request("GET", fmt.Sprintf("/api/tasks/%s/credentials", created.ID), "")
	if resp.Code != http.StatusOK {
		t.Fatalf("list failed, HTTP %d: %s", resp.Code, resp.Body.String())
	}
	var list []struct {
		ID          int64
		HasPassword bool `json:"has_password"`
		Source      string
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("want 2 credentials, got %d: %s", len(list), resp.Body.String())
	}
	if list[0].ID <= 0 || list[1].ID <= list[0].ID || !list[0].HasPassword || list[1].HasPassword || list[0].Source != "user" {
		t.Fatal("expected ordered credential references with presence flags")
	}
	for _, withheld := range []string{"target.example.com", "alias@test", "program alias account", "agent-account", "s3cret!", `"password"`} {
		if strings.Contains(resp.Body.String(), withheld) {
			t.Fatal("list disclosed a credential field")
		}
	}

	// The agent path records the generated password onto the empty entry.
	if _, err := s.m.PG().UpsertTaskCredential(id, db.TaskCredentialInput{
		Domain: "app.target.example.com", Username: "agent-account", Password: "generated-strong-pass",
		Source: "agent",
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.m.PG().TaskCredentials(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 || stored[1].Password != "generated-strong-pass" || stored[1].Source != "agent" {
		t.Fatal("agent record must update in place")
	}

	// Manual add + delete through the API.
	resp = request("POST", fmt.Sprintf("/api/tasks/%s/credentials", created.ID),
		`{"domain":"other.example.com","username":"relay","password":"otp-verified"}`)
	if resp.Code != http.StatusCreated {
		t.Fatalf("manual add failed, HTTP %d: %s", resp.Code, resp.Body.String())
	}
	var added db.TaskCredential
	if err := json.Unmarshal(resp.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}
	resp = request("DELETE", fmt.Sprintf("/api/tasks/%s/credentials/%d", created.ID, added.ID), "")
	if resp.Code != http.StatusOK {
		t.Fatalf("delete failed, HTTP %d: %s", resp.Code, resp.Body.String())
	}
	stored, _ = s.m.PG().TaskCredentials(id)
	if len(stored) != 2 {
		t.Fatalf("after delete want 2 credentials, got %d", len(stored))
	}

	// A delete from another task must not cross tasks.
	resp = request("DELETE", fmt.Sprintf("/api/tasks/%s/credentials/999999", created.ID), "")
	if resp.Code != http.StatusNotFound {
		t.Fatalf("foreign credential delete must 404, got HTTP %d", resp.Code)
	}
}

func TestCredentialReferencesDoNotEchoInput(t *testing.T) {
	s, f, request := trafficEvidenceServer(t)
	taskID := findingTaskID(t, s, f.FindingID)
	base := fmt.Sprintf("/api/tasks/%d/credentials", taskID)
	const marker = "SYNTHETIC_31"
	const input = `{"domain":"example.test","username":"SYNTHETIC_31-user","note":"SYNTHETIC_31-note","password":"SYNTHETIC_31"}`
	check := func(status int, method, path, body string) string {
		t.Helper()
		w := request(method, path, body)
		if w.Code != status || strings.Contains(w.Body.String(), marker) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: unexpected HTTP %d or unsafe response", method, w.Code)
		}
		return w.Body.String()
	}
	added := check(201, "POST", base, input)
	var ref map[string]any
	if json.Unmarshal([]byte(added), &ref) != nil || len(ref) != 6 || ref["task_id"] != float64(taskID) || ref["source"] != "user" || ref["has_password"] != true || ref["id"] == nil {
		t.Fatal("missing credential reference or unexpected fields")
	}
	reopened := check(200, "GET", base, "")
	if strings.TrimSpace(reopened) != "["+strings.TrimSpace(added)+"]" {
		t.Fatal("list and save must return the same reference")
	}
	check(400, "POST", base, `{"domain":"example.test","username":"SYNTHETIC_31","password":123456789012345678901234567890}`)
	check(400, "POST", base, `{"domain":"example.test","username":"SYNTHETIC_31","company_id":1}`)
	check(400, "GET", base+"?company_id=2", "")
	other, err := s.m.CreateTask("other fixture", "local only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	otherID, _ := json.Number(other.ID).Int64()
	t.Cleanup(func() { _ = s.m.pg.DeleteTask(otherID) })
	otherPath := "/api/tasks/" + other.ID + "/credentials"
	check(404, "DELETE", fmt.Sprintf("%s/%.0f", otherPath, ref["id"]), "")
	if check(200, "GET", base, "") != reopened || strings.TrimSpace(check(200, "GET", otherPath, "")) != "[]" {
		t.Fatal("credential crossed a task boundary")
	}
}
