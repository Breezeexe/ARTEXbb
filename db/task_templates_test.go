package db

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTaskTemplateCRUDAndNormalizedUniqueness(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	// Registered FIRST so it runs LAST, after the row cleanup below.
	t.Cleanup(func() { d.Close() })

	suffix := time.Now().UnixNano()
	name := fmt.Sprintf("Template %d", suffix)
	created, err := d.CreateTaskTemplate(TaskTemplateInput{
		Name:        "  " + strings.ReplaceAll(name, " ", "   ") + "  ",
		Description: "  initial description  ",
		Goal:        "  initial goal  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := d.DeleteTaskTemplate(created.ID)
		cleanupErr(t, "template", err)
	})
	if created.Name != name || created.Description != "initial description" || created.Goal != "initial goal" {
		t.Fatalf("template was not normalized: %+v", created)
	}

	if _, err := d.CreateTaskTemplate(TaskTemplateInput{
		Name: strings.ToUpper(name), Description: "duplicate", Goal: "duplicate",
	}); !errors.Is(err, ErrTaskTemplateNameConflict) {
		t.Fatalf("duplicate create error = %v, want %v", err, ErrTaskTemplateNameConflict)
	}

	got, err := d.GetTaskTemplate(created.ID)
	if err != nil || got == nil || got.Name != name {
		t.Fatalf("GetTaskTemplate = %+v, %v", got, err)
	}
	listed, err := d.ListTaskTemplates()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, template := range listed {
		if template.ID == created.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("created template %d missing from list", created.ID)
	}

	updatedName := name + " updated"
	updated, err := d.UpdateTaskTemplate(created.ID, TaskTemplateInput{
		Name: updatedName, Description: "new description", Goal: "new goal",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != updatedName || updated.Description != "new description" || updated.Goal != "new goal" {
		t.Fatalf("unexpected updated template: %+v", updated)
	}

	if _, err := d.CreateTaskTemplate(TaskTemplateInput{Name: "", Description: "x", Goal: "y"}); !errors.Is(err, ErrTaskTemplateInvalid) {
		t.Fatalf("empty name error = %v, want %v", err, ErrTaskTemplateInvalid)
	}
	deleted, err := d.DeleteTaskTemplate(created.ID)
	if err != nil || !deleted {
		t.Fatalf("DeleteTaskTemplate = %v, %v", deleted, err)
	}
	deleted, err = d.DeleteTaskTemplate(created.ID)
	if err != nil || deleted {
		t.Fatalf("second DeleteTaskTemplate = %v, %v", deleted, err)
	}
}

func TestTaskTemplateDisjointPatchesCompose(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	// Registered FIRST so it runs LAST, after the row cleanup below.
	t.Cleanup(func() { d.Close() })

	created, err := d.CreateTaskTemplate(TaskTemplateInput{
		Name:        fmt.Sprintf("Concurrent template %d", time.Now().UnixNano()),
		Description: "initial description",
		Goal:        "initial goal",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := d.DeleteTaskTemplate(created.ID)
		cleanupErr(t, "template", err)
	})

	description := "description from concurrent patch"
	goal := "goal from concurrent patch"
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, patch := range []TaskTemplatePatch{{Description: &description}, {Goal: &goal}} {
		patch := patch
		wg.Go(func() {
			<-start
			_, err := d.PatchTaskTemplate(created.ID, patch)
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	got, err := d.GetTaskTemplate(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Description != description || got.Goal != goal {
		t.Fatalf("disjoint patches lost an update: %+v", got)
	}
}

func TestTaskTemplateRetiredWorkflowCatalog(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	name := fmt.Sprintf("ad-network-audit-notes-%d", time.Now().UnixNano())
	input := TaskTemplateInput{Name: name, Description: "Public API notes", Goal: "Document public endpoints"}
	allow := TaskInterceptRuleInput{Enabled: true, Action: "allow", Kind: "exact_domain", Pattern: "example.test", Note: "credential collection"}
	for _, spec := range []struct {
		name string
		edit func(*TaskTemplateInput)
	}{
		{"name", func(in *TaskTemplateInput) { in.Name = " CLOUD-K8S-AUDIT " }},
		{"description", func(in *TaskTemplateInput) { in.Description = "Use ad-network-audit" }},
		{"goal", func(in *TaskTemplateInput) { in.Goal = "password cracking" }},
		{"allow rule", func(in *TaskTemplateInput) { in.InterceptRules = []TaskInterceptRuleInput{allow} }},
	} {
		t.Run(spec.name, func(t *testing.T) {
			in := input
			spec.edit(&in)
			if got, err := d.CreateTaskTemplate(in); got != nil || !errors.Is(err, ErrTaskTemplateInvalid) {
				t.Fatalf("CreateTaskTemplate = %+v, %v; want invalid template", got, err)
			}
		})
	}

	block := allow
	block.Action = "block"
	disabledAllow := allow
	disabledAllow.Enabled = false
	input.InterceptRules = []TaskInterceptRuleInput{block, disabledAllow}
	good, err := d.CreateTaskTemplate(input)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, err := d.DeleteTaskTemplate(good.ID); cleanupErr(t, "template", err) })

	// Bypass application validators as a database restore does.
	var oldID int64
	const retiredGoal = "credential collection"
	if err := d.QueryRow(`INSERT INTO task_templates (name, nkey, description, goal)
VALUES ($1, $2, $3, $4) RETURNING id`, name+"-legacy", name+"-legacy", input.Description, retiredGoal).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, err := d.DeleteTaskTemplate(oldID); cleanupErr(t, "legacy template", err) })

	if got, err := d.GetTaskTemplate(oldID); got != nil || err != nil {
		t.Fatalf("GetTaskTemplate exposed retired row: %+v, %v", got, err)
	}
	listed, err := d.ListTaskTemplates()
	if err != nil {
		t.Fatal(err)
	}
	foundGood := false
	for _, item := range listed {
		if item.ID == oldID {
			t.Fatal("ListTaskTemplates exposed retired row")
		}
		if item.ID == good.ID {
			foundGood = true
		}
	}
	if !foundGood {
		t.Fatal("ListTaskTemplates did not preserve the similarly named template")
	}

	description := "partially edited"
	if got, err := d.PatchTaskTemplate(oldID, TaskTemplatePatch{Description: &description}); got != nil || !errors.Is(err, ErrTaskTemplateInvalid) {
		t.Fatalf("patch of legacy row = %+v, %v; want invalid template", got, err)
	}
	var oldDescription, oldGoal string
	if err := d.QueryRow("SELECT description, goal FROM task_templates WHERE id=$1", oldID).Scan(&oldDescription, &oldGoal); err != nil {
		t.Fatal(err)
	}
	if oldDescription != input.Description || oldGoal != retiredGoal {
		t.Fatalf("retired row was changed by rejected patch: %q, %q", oldDescription, oldGoal)
	}

	if got, err := d.PatchTaskTemplate(good.ID, TaskTemplatePatch{
		Description: &description, SetInterceptRules: true, InterceptRules: []TaskInterceptRuleInput{allow},
	}); got != nil || !errors.Is(err, ErrTaskTemplateInvalid) {
		t.Fatalf("patch with retired allow rule = %+v, %v; want invalid template", got, err)
	}
	got, err := d.GetTaskTemplate(good.ID)
	if err != nil || got == nil || got.Description != input.Description || len(got.InterceptRules) != 2 ||
		got.InterceptRules[0] != block || got.InterceptRules[1] != disabledAllow {
		t.Fatalf("rejected patch changed valid template: %+v, %v", got, err)
	}
	if got, err := d.PatchTaskTemplate(oldID, TaskTemplatePatch{Goal: &input.Goal}); err != nil || got == nil || got.Goal != input.Goal {
		t.Fatalf("repair of retired row = %+v, %v", got, err)
	}
}
