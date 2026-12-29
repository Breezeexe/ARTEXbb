package db

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// skillRowState reports whether an (agent, skill) row exists and whether it is
// enabled. The distinction is the whole point of this file: seedBuiltinSkillVisibility
// is insert-if-absent, so "never seeded" and "explicitly turned off" must be
// different states. If turning a skill off removes the row, the next start sees
// "never seeded" and resurrects it.
func skillRowState(t *testing.T, d *DB, agentID int64, skill string) (exists, enabled bool) {
	t.Helper()
	err := d.QueryRow(`SELECT enabled FROM agent_skill_visibility WHERE agent_id=$1 AND skill_name=$2`, agentID, skill).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false
	}
	if err != nil {
		t.Fatalf("read skill visibility row (%d, %s): %v", agentID, skill, err)
	}
	return true, enabled
}

// TestSkillVisibilityOffIsNotResurrectedBySeed pins the behaviour the seed policy
// comment already claims: a toggle-off survives the next startup.
//
// The seeded map is api-recon -> {pentest, worker}; the agents it names are
// restored in cleanup so running this suite against a live dev database leaves no
// changed tool surface behind.
func TestSkillVisibilityOffIsNotResurrectedBySeed(t *testing.T) {
	const skill = "api-recon"
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}

	// Every agent the seed touches is restored on the way out, because the skill
	// delete-path subtest below clears rows for all of them at once. The restores and
	// the Close are ONE cleanup, in that order: t.Cleanup runs last-in-first-out, so a
	// separate Close registered after these restores would shut the pool first and every
	// restore would then fail silently against a closed connection — the test would pass
	// while leaving the database changed.
	type agentState struct {
		id    int64
		names []string
	}
	var states []agentState
	for _, key := range []string{"auto", "pentest", "worker"} {
		ag, err := d.GetAgentByKey(key)
		if err != nil || ag == nil {
			t.Fatalf("agent %q missing: %v", key, err)
		}
		orig, err := d.AgentSkillNames(ag.ID)
		if err != nil {
			t.Fatalf("read original visibility for %q: %v", key, err)
		}
		states = append(states, agentState{id: ag.ID, names: orig})
	}
	t.Cleanup(func() {
		for _, st := range states {
			if err := d.SetAgentSkillVisibility(st.id, st.names); err != nil {
				t.Errorf("restore skill visibility for agent %d: %v", st.id, err)
			}
		}
		d.Close()
	})

	worker, err := d.GetAgentByKey("worker")
	if err != nil || worker == nil {
		t.Fatalf("worker agent missing: %v", err)
	}

	// Baseline: the skill is visible, and seeding again is a no-op (control).
	if err := d.ToggleSkillVisibility(worker.ID, skill, true); err != nil {
		t.Fatal(err)
	}
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if names, _ := d.AgentSkillNames(worker.ID); !slices.Contains(names, skill) {
		t.Fatalf("baseline: %s should be visible to worker after seeding, got %v", skill, names)
	}

	// Toggle-off must leave a disabled row behind...
	if err := d.ToggleSkillVisibility(worker.ID, skill, false); err != nil {
		t.Fatal(err)
	}
	if names, _ := d.AgentSkillNames(worker.ID); slices.Contains(names, skill) {
		t.Fatalf("after toggle-off %s is still visible: %v", skill, names)
	}
	exists, enabled := skillRowState(t, d, worker.ID, skill)
	if !exists {
		t.Fatalf("toggle-off deleted the %s row; an explicit off must be recorded, not erased "+
			"(otherwise the insert-if-absent seed cannot tell it apart from never-seeded)", skill)
	}
	if enabled {
		t.Fatalf("toggle-off left %s enabled=true", skill)
	}

	// ...and the next startup must respect it.
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		t.Fatalf("seed after toggle-off: %v", err)
	}
	if names, _ := d.AgentSkillNames(worker.ID); slices.Contains(names, skill) {
		t.Fatalf("seed resurrected %s for worker after an explicit toggle-off: %v", skill, names)
	}

	// Same for the bulk setter: "this agent sees no skills" is an explicit choice,
	// so clearing must survive the next seed as well.
	if err := d.ToggleSkillVisibility(worker.ID, skill, true); err != nil {
		t.Fatal(err)
	}
	if err := d.SetAgentSkillVisibility(worker.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		t.Fatalf("seed after clear: %v", err)
	}
	if names, _ := d.AgentSkillNames(worker.ID); len(names) != 0 {
		t.Fatalf("seed resurrected skills after SetAgentSkillVisibility(nil): %v", names)
	}

	// The skill-delete path is different on purpose: the skill is gone from disk, so
	// its rows go with it and a later re-install may seed it again as visible.
	if err := d.ToggleSkillVisibility(worker.ID, skill, true); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteSkillVisibility(skill); err != nil {
		t.Fatal(err)
	}
	if exists, _ := skillRowState(t, d, worker.ID, skill); exists {
		t.Fatalf("DeleteSkillVisibility left a %s row behind", skill)
	}
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		t.Fatalf("seed after skill delete: %v", err)
	}
	if names, _ := d.AgentSkillNames(worker.ID); !slices.Contains(names, skill) {
		t.Fatalf("a deleted-then-seeded %s should be visible again, got %v", skill, names)
	}
}

func TestBuiltinSkillVisibilityIncludesAndroidSurface(t *testing.T) {
	agents, ok := builtinSkillVisibility["android-surface"]
	if !ok {
		t.Fatalf("builtinSkillVisibility missing android-surface: %v", builtinSkillVisibility)
	}
	for _, want := range []string{"pentest", "worker"} {
		if !slices.Contains(agents, want) {
			t.Fatalf("builtinSkillVisibility[android-surface] = %v, want %q", agents, want)
		}
	}
}

// The device playbook is the second half of the Android workflow: a worker that
// sees android-surface must see android-device too, or the hand-off between the
// two skills names a skill it cannot load.
func TestBuiltinSkillVisibilityIncludesAndroidDevice(t *testing.T) {
	agents, ok := builtinSkillVisibility["android-device"]
	if !ok {
		t.Fatalf("builtinSkillVisibility missing android-device: %v", builtinSkillVisibility)
	}
	for _, want := range []string{"pentest", "worker"} {
		if !slices.Contains(agents, want) {
			t.Fatalf("builtinSkillVisibility[android-device] = %v, want %q", agents, want)
		}
	}
	if !slices.Equal(agents, builtinSkillVisibility["android-surface"]) {
		t.Fatalf("android-device is visible to %v, android-surface to %v: the two must match",
			agents, builtinSkillVisibility["android-surface"])
	}
}

func TestAndroidSurfaceSkillVisibilitySeedAndToggleOff(t *testing.T) {
	testSkillVisibilitySeedAndToggleOff(t, "android-surface")
}

func TestAndroidDeviceSkillVisibilitySeedAndToggleOff(t *testing.T) {
	testSkillVisibilitySeedAndToggleOff(t, "android-device")
}

func TestBuiltinSkillVisibilityIncludesGreyboxSource(t *testing.T) {
	agents, ok := builtinSkillVisibility["greybox-source"]
	if !ok {
		t.Fatalf("builtinSkillVisibility missing greybox-source: %v", builtinSkillVisibility)
	}
	for _, want := range []string{"pentest", "worker"} {
		if !slices.Contains(agents, want) {
			t.Fatalf("builtinSkillVisibility[greybox-source] = %v, want %q", agents, want)
		}
	}
}

func TestGreyboxSourceSkillVisibilitySeedAndToggleOff(t *testing.T) {
	testSkillVisibilitySeedAndToggleOff(t, "greybox-source")
}

// The retained additions to the skill library with the usual {pentest, worker}
// binding. Skills with a different default are tested separately below.
var recentlyAddedPentestWorkerSkills = []string{
	"ai-app-security",
	"api-security",
	"bbot-recon",
	"binary-security-review",
	"codeaudit",
	"ghidra",
	"gsc-sast",
	"nuclei-scan",
	"patch-diff",
	"rea",
	"third-party-code-review",
}

// TestNewlySeededSkillsAppearInVisibilityTable verifies both default bindings.
func TestNewlySeededSkillsAppearInVisibilityTable(t *testing.T) {
	for _, skill := range recentlyAddedPentestWorkerSkills {
		t.Run(skill, func(t *testing.T) {
			testSkillVisibilitySeedAndToggleOff(t, skill)
		})
	}
}

// TestBuiltinSkillVisibilityIncludesNewSkills pins the map entries directly
// (not just the seeded DB rows), so default-binding regressions also fail
// without a database.
func TestBuiltinSkillVisibilityIncludesNewSkills(t *testing.T) {
	for _, skill := range recentlyAddedPentestWorkerSkills {
		agents, ok := builtinSkillVisibility[skill]
		if !ok {
			t.Errorf("builtinSkillVisibility missing %s: %v", skill, builtinSkillVisibility)
			continue
		}
		for _, want := range []string{"pentest", "worker"} {
			if !slices.Contains(agents, want) {
				t.Errorf("builtinSkillVisibility[%s] = %v, want %q", skill, agents, want)
			}
		}
	}
}

// TestBuiltinSkillVisibilityOmitsGatedInfraSkills pins that playwright-cli and
// scopesentry stay out of the default map on purpose: both gate on
// infrastructure that ships disabled/unconfigured (the browser MCP is seeded
// with enabled=false; scopesentry needs an operator-configured external
// ScopeSentry deployment before its MCP can even be enabled), so making the
// skill visible by default would be a dead end with nothing behind it. This is
// the pre-existing documented behavior (see the builtinSkillVisibility comment,
// present since the initial commit) — not something this fix changes.
func TestBuiltinSkillVisibilityOmitsGatedInfraSkills(t *testing.T) {
	for _, skill := range []string{"playwright-cli", "scopesentry"} {
		if agents, ok := builtinSkillVisibility[skill]; ok {
			t.Errorf("builtinSkillVisibility[%s] = %v, want it absent (ships invisible by default)", skill, agents)
		}
	}
}

// TestFindingEvidenceSkillVisibilityIncludesPlannerAndMainagent proves the fix
// for the second half of the stale-map bug: planner and mainagent previously had
// ZERO rows in agent_skill_visibility for any skill, so server/assembly.go's
// AgentSkillNames(a.ID) returned empty and the whole Skill-tool-wiring block
// (wireAgentAugment, db/db.go:56-74) never ran for either agent's turns. Adding
// finding-evidence to their builtinSkillVisibility entry is a one-line map
// change — no change to server/assembly.go's wiring logic is needed, because
// that logic already handles a non-empty AgentSkillNames correctly for any
// agent key; it only ever saw planner/mainagent as empty because no builtin
// skill named them.
func TestFindingEvidenceSkillVisibilityIncludesPlannerAndMainagent(t *testing.T) {
	const skill = "finding-evidence"
	wantAgents := []string{"pentest", "worker", "planner", "mainagent"}

	// Pin the map directly first.
	agents, ok := builtinSkillVisibility[skill]
	if !ok {
		t.Fatalf("builtinSkillVisibility missing %s: %v", skill, builtinSkillVisibility)
	}
	for _, want := range wantAgents {
		if !slices.Contains(agents, want) {
			t.Fatalf("builtinSkillVisibility[%s] = %v, want %q", skill, agents, want)
		}
	}

	// Then prove the seeded DB rows actually land for every one of those agents,
	// including planner and mainagent, which previously had no visibility rows
	// at all for any skill.
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	type agentState struct {
		id    int64
		names []string
	}
	var states []agentState
	for _, key := range wantAgents {
		ag, err := d.GetAgentByKey(key)
		if err != nil || ag == nil {
			t.Fatalf("agent %q missing: %v", key, err)
		}
		orig, err := d.AgentSkillNames(ag.ID)
		if err != nil {
			t.Fatalf("read original visibility for %q: %v", key, err)
		}
		states = append(states, agentState{id: ag.ID, names: orig})
	}
	t.Cleanup(func() {
		for _, st := range states {
			if err := d.SetAgentSkillVisibility(st.id, st.names); err != nil {
				t.Errorf("restore skill visibility for agent %d: %v", st.id, err)
			}
		}
		d.Close()
	})

	// Simulate an upgraded DB that never saw this skill: delete any existing
	// rows, then seed from scratch.
	if err := d.DeleteSkillVisibility(skill); err != nil {
		t.Fatal(err)
	}
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		t.Fatalf("seedBuiltinSkillVisibility: %v", err)
	}
	for _, key := range wantAgents {
		ag, err := d.GetAgentByKey(key)
		if err != nil || ag == nil {
			t.Fatalf("agent %q missing: %v", key, err)
		}
		names, err := d.AgentSkillNames(ag.ID)
		if err != nil {
			t.Fatalf("AgentSkillNames(%q): %v", key, err)
		}
		if !slices.Contains(names, skill) {
			t.Fatalf("agent %q missing %s after seed: %v (planner/mainagent must get a non-empty "+
				"skill set so server/assembly.go's Skill-tool-wiring block runs for their turns)",
				key, skill, names)
		}
	}
}

// testSkillVisibilitySeedAndToggleOff checks, for one built-in skill, that
// startup seeding binds it to pentest and worker and that an explicit
// toggle-off survives the next seed.
func testSkillVisibilitySeedAndToggleOff(t *testing.T, skill string) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	// Save every existing agent_skill_visibility row for this skill so any
	// configured grants on non-default agents are preserved intact on cleanup.
	type savedSkillRow struct {
		agentID int64
		enabled bool
	}
	rows, err := d.Query(`SELECT agent_id, enabled FROM agent_skill_visibility WHERE skill_name=$1`, skill)
	if err != nil {
		d.Close()
		t.Fatalf("read original visibility rows for %q: %v", skill, err)
	}
	var saved []savedSkillRow
	for rows.Next() {
		var r savedSkillRow
		if err := rows.Scan(&r.agentID, &r.enabled); err != nil {
			rows.Close()
			d.Close()
			t.Fatalf("scan original visibility row for %q: %v", skill, err)
		}
		saved = append(saved, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		d.Close()
		t.Fatalf("iterate original visibility rows for %q: %v", skill, err)
	}
	rows.Close()
	t.Cleanup(func() {
		if err := d.DeleteSkillVisibility(skill); err != nil {
			t.Errorf("clear skill visibility for %q: %v", skill, err)
		}
		for _, r := range saved {
			if err := d.ToggleSkillVisibility(r.agentID, skill, r.enabled); err != nil {
				t.Errorf("restore skill visibility (%d, %s, %v): %v", r.agentID, skill, r.enabled, err)
			}
		}
		d.Close()
	})

	// Simulate an existing DB upgraded to a release that ships the skill as
	// visible by default: deleting rows leaves "never seeded", and startup
	// seeding must bind both pentest and worker.
	if err := d.DeleteSkillVisibility(skill); err != nil {
		t.Fatal(err)
	}
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		t.Fatalf("seedBuiltinSkillVisibility: %v", err)
	}
	for _, key := range []string{"pentest", "worker"} {
		ag, err := d.GetAgentByKey(key)
		if err != nil || ag == nil {
			t.Fatalf("agent %q missing: %v", key, err)
		}
		names, err := d.AgentSkillNames(ag.ID)
		if err != nil {
			t.Fatalf("AgentSkillNames(%q): %v", key, err)
		}
		if !slices.Contains(names, skill) {
			t.Fatalf("agent %q missing %s after seed: %v", key, skill, names)
		}
	}

	// Explicit toggle-off must still be respected across restarts.
	worker, err := d.GetAgentByKey("worker")
	if err != nil || worker == nil {
		t.Fatalf("worker agent missing: %v", err)
	}
	if err := d.ToggleSkillVisibility(worker.ID, skill, false); err != nil {
		t.Fatal(err)
	}
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		t.Fatalf("seed after toggle-off: %v", err)
	}
	if names, _ := d.AgentSkillNames(worker.ID); slices.Contains(names, skill) {
		t.Fatalf("seed resurrected %s for worker after toggle-off: %v", skill, names)
	}
}

// Keep this fixture independent of the runtime retirement list: dropping a name
// from that list must not make these tests stop checking it.
var retiredSkillFixtures = []string{"ad-network-audit", "cloud-k8s-audit", "edr-bypass-re"}

func TestRetiredBuiltinSkillDirectories(t *testing.T) {
	root := filepath.Join("..", "skills")
	for _, name := range retiredSkillFixtures {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("retired skill %q directory must be absent: %v", name, err)
		}
		if agents, exists := builtinSkillVisibility[name]; exists {
			t.Errorf("retired skill %q has builtin bindings: %v", name, agents)
		}
	}
	// Positive control: the test is looking in the right tree and the retained
	// audit skill still ships.
	if info, err := os.Stat(filepath.Join(root, "binary-security-review", "SKILL.md")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("retained builtin should be present: %v", err)
	}
}

func TestRetiredBuiltinSkillVisibility(t *testing.T) {
	// Unlike the default test DSN, every Open of this scratch DB runs the real
	// schema/migration/seed path.
	dsn := scratchDSN(t, "retired_skills")
	open := func() *DB {
		t.Helper()
		d, err := Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Close() })
		return d
	}
	d := open()
	agentID := func(key string) int64 {
		t.Helper()
		a, err := d.GetAgentByKey(key)
		if err != nil || a == nil {
			t.Fatalf("agent %q: %v", key, err)
		}
		return a.ID
	}
	worker, pentest := agentID("worker"), agentID("pentest")
	const retained = "binary-security-review"
	assertNoRetiredRows := func() {
		t.Helper()
		for _, name := range retiredSkillFixtures {
			var count int
			if err := d.QueryRow(`SELECT count(*) FROM agent_skill_visibility WHERE skill_name=$1`, name).Scan(&count); err != nil || count != 0 {
				t.Fatalf("retired skill %q has %d rows: %v", name, count, err)
			}
		}
	}
	assertNoRetiredRows()
	for _, id := range []int64{worker, pentest} {
		if exists, enabled := skillRowState(t, d, id, retained); !exists || !enabled {
			t.Fatalf("fresh DB lost %q default for agent %d", retained, id)
		}
	}

	custom, err := d.CreateAgent("wp06fixture", "Visibility fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	// Similar names must not be affected, nor should explicit off rows be erased.
	other := retiredSkillFixtures[0] + "-custom"
	if err := d.ToggleSkillVisibility(custom.ID, other, true); err != nil {
		t.Fatal(err)
	}
	if err := d.ToggleSkillVisibility(worker, retained, false); err != nil {
		t.Fatal(err)
	}
	expectedNames := make(map[int64][]string)
	for _, id := range []int64{worker, pentest, custom.ID} {
		names, err := d.AgentSkillNames(id)
		if err != nil {
			t.Fatal(err)
		}
		expectedNames[id] = names
	}

	desc := "Archived task mentioning " + strings.Join(retiredSkillFixtures, ", ")
	task, err := d.CreateTaskWithOptions(desc, "Historical skill fixture", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	restoreRows := func() {
		t.Helper()
		for _, name := range retiredSkillFixtures {
			// A DB restore bypasses the visibility setters. Include enabled
			// defaults, custom grants, and an explicitly disabled old row.
			if _, err := d.Exec(`INSERT INTO agent_skill_visibility(agent_id,skill_name,enabled)
VALUES ($1,$4,true),($2,$4,false),($3,$4,true)`, worker, pentest, custom.ID, name); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range retiredSkillFixtures {
		if err := d.InsertSkillUsage(&SkillUsage{Skill: name, AgentKey: "worker", TaskID: task.ID, Found: true}); err != nil {
			t.Fatal(err)
		}
	}
	restoreRows()
	assertVisibleContract := func() {
		t.Helper()
		_, counts, _, err := d.AgentBindingCounts()
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range expectedNames {
			got, err := d.AgentSkillNames(id)
			if err != nil || !slices.Equal(got, want) || counts[id] != len(want) {
				t.Fatalf("agent %d: names=%v, count=%d, err=%v; want %v", id, got, counts[id], err, want)
			}
		}
		for _, name := range retiredSkillFixtures {
			ids, err := d.SkillAgents(name)
			if err != nil || len(ids) != 0 {
				t.Fatalf("retired skill %q visible to %v: %v", name, ids, err)
			}
		}
	}
	assertVisibleContract()
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	d = open()
	assertNoRetiredRows()
	assertVisibleContract()
	for _, name := range retiredSkillFixtures {
		if err := d.ToggleSkillVisibility(custom.ID, name, true); err == nil {
			t.Fatalf("toggle enabled retired skill %q", name)
		}
		if err := d.SetAgentSkillVisibility(custom.ID, []string{retained, name}); err == nil {
			t.Fatalf("bulk update accepted retired skill %q", name)
		}
	}
	assertNoRetiredRows()
	assertVisibleContract()

	// A subsequent restore must not grant even transient visibility, and
	// reopening removes the stale rows again.
	restoreRows()
	assertVisibleContract()
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d = open()
	assertNoRetiredRows()
	assertVisibleContract()
	if exists, enabled := skillRowState(t, d, worker, retained); !exists || enabled {
		t.Fatal("explicit opt-out for retained builtin did not survive")
	}

	stored, err := d.GetTask(task.ID)
	if err != nil || stored == nil || stored.Description != desc {
		t.Fatalf("historical task changed: %+v, %v", stored, err)
	}
	calls, err := d.SkillCallsByTask(task.ID)
	if err != nil || len(calls) != len(retiredSkillFixtures) {
		t.Fatalf("historical skill calls: %+v, %v", calls, err)
	}
	for i, name := range retiredSkillFixtures {
		if calls[i].Skill != name || calls[i].Calls != 1 {
			t.Fatalf("historical skill call changed: %+v", calls[i])
		}
	}
}
