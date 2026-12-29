package db

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func TestWP08DecodedCatalogSchema(t *testing.T) {
	for _, raw := range []string{
		`{"description":"credential collection"}`,
		`{"description":"credential\ncollection"}`,
		`{"description":"credential\tcollection"}`,
		`{"nested":{"description":"password\r\ncracking"}}`,
		`{"description":"credential\u00a0collection"}`,
		`{"anyOf":[{"title":"credential\ncollection"}]}`,
		`{"enum":["local","reverse_shell"]}`,
		`{"description":`, `{} {}`, `null`, `[]`, `"notes"`,
	} {
		got := retiredTool(&Tool{Key: "fixture", Schema: json.RawMessage(raw)})
		t.Logf("schema=%s retired=%t", raw, got)
		if !got {
			t.Errorf("retired or malformed schema remains active: %s", raw)
		}
	}
	for _, raw := range []string{
		`{}`, `true`, `false`,
		`{"type":"object","properties":{"ntlm":{"type":"boolean"},"credential collection":{"type":"string"}}}`,
		`{"description":"Document NTLM authentication","title":"Review https://hydra.example.invalid/docs"}`,
		`{"description":"Review hashcat.js version metadata","enum":["enabled","disabled"]}`,
		`{"properties":{"storage":{"enum":["memory","persistence"]}}}`,
		`{"description":"Do not perform credential collection or password cracking."}`,
	} {
		if retiredTool(&Tool{Key: "fixture", Schema: json.RawMessage(raw)}) {
			t.Errorf("ordinary schema hidden: %s", raw)
		}
	}
	if retiredTool(&Tool{Key: "fixture"}) {
		t.Error("omitted optional DB schema must retain its empty-object default")
	}
	if !RetiredCatalogExec("fixture", "", json.RawMessage(`{"command":"bbot","args":["-m","ntlm"]}`)) {
		t.Error("command/args selection lost")
	}
}

func TestWP08SchemaCatalogBindings(t *testing.T) {
	dsn := scratchDSN(t, "wp08_schema")
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	const key = "wp08_schema_fixture"
	schema := json.RawMessage(`{"description":"credential\ncollection"}`)
	// Restore a legacy row through the seed path, without activating it.
	if err := d.SeedTool(key, "fixture", schema, json.RawMessage(`["worker"]`)); err != nil {
		t.Fatal(err)
	}
	if row, err := d.GetTool(key); err != nil || row != nil {
		t.Fatalf("GetTool: %v %v", row, err)
	}
	rows, err := d.ListTools()
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(rows, func(row *Tool) bool { return row.Key == key }) {
		t.Error("retired row published")
	}
	bindings, err := d.ListToolBindings()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(bindings, func(row *Tool) bool { return row.Key == key })
	if i < 0 || bindings[i].Enabled || len(bindings[i].Agents) != 0 {
		t.Fatal("retired binding not disabled")
	}
	if err := d.CreateCustomTool(&Tool{Key: "custom_fixture", Schema: schema}); !errors.Is(err, ErrRetiredCatalogTool) {
		t.Fatalf("custom write: %v", err)
	}
	var saved string
	if err := d.QueryRow(`SELECT schema::text FROM tools WHERE key=$1`, key).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	var fields map[string]string
	if json.Unmarshal([]byte(saved), &fields) != nil || fields["description"] != "credential\ncollection" {
		t.Fatal("stored schema rewritten")
	}
}
