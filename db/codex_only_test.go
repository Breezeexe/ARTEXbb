package db

import (
	"context"
	"io/fs"
	"testing"
)

func TestCodexUpgradeRetiresOnlyAIConnections(t *testing.T) {
	d, err := Open(scratchDSN(t, "codex_only"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	company, err := d.Companies().UpsertByName("preserved program")
	if err != nil {
		t.Fatal(err)
	}
	docs := &DocumentStore{ctx: context.Background(), query: d, companyID: company}
	doc, err := docs.Create("Local document", "preserved markdown")
	if err != nil {
		t.Fatal(err)
	}
	id, err := d.SaveProfile(&LLMProfile{Name: "legacy", Format: "openai", Model: "retired", APIKey: "legacy-secret", Proxy: "http://proxy.invalid", IsDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	conv, err := d.CreateConversation("mainagent", "preserved conversation", &id)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetSetting("ui_theme", "preserved"); err != nil {
		t.Fatal(err)
	}
	migration, err := fs.ReadFile(migrationsFS(), "0073_codex_account_only.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := d.Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
	}
	p, err := d.ProfileByID(id)
	if err != nil || p == nil || p.IsDefault || p.APIKey != "" || p.APIKeyHint != "" || p.Proxy != "" || p.CustomHeaders != "" {
		t.Fatalf("legacy connection not retired: %v", err)
	}
	got, err := docs.Get(doc.ID)
	if err != nil || got.Markdown != "preserved markdown" {
		t.Fatal("document lost", err)
	}
	history, err := docs.GetRevision(doc.ID, 1)
	if err != nil || history.Title != "Local document" {
		t.Fatal("revision lost", err)
	}
	c, err := d.GetConversation(conv.ID)
	if err != nil || c.Title != "preserved conversation" || c.LLMProfileID != nil {
		t.Fatal("conversation lost or still bound", err)
	}
	value, ok, err := d.GetSetting("ui_theme")
	if err != nil || !ok || value != "preserved" {
		t.Fatal("non-AI setting lost", err)
	}
}
