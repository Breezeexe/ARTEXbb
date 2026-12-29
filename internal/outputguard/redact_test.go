package outputguard

import (
	"strings"
	"testing"
)

func TestRedactLeavesPublicTextIntact(t *testing.T) {
	for _, text := range []string{
		"## Session: Review\n# Basic instructions\nSee https://example.invalid/a%20b",
		"action=download program=17 reason=wrong_owner",
		"https://example.invalid/?format=json&credential_id=517",
		"https://example.invalid/#lists",
		"No password was supplied.",
	} {
		if Redact(text) != text || SensitiveRecord(text) {
			t.Errorf("public content changed: %q", text)
		}
	}
}

func TestRedactExplicitCredentials(t *testing.T) {
	for i, text := range []string{
		"password=#short",
		"90% done https://example.invalid/?p%61ssword=short",
		"device_code = 'short'",
		"Authorization: Custom short",
		`{"password":"short","note":"summary"}`,
		"Cookie: a=1; b=short",
		"Authorization=Bearer short",
		"session=short",
	} {
		got := Redact(text)
		if strings.Contains(got, "short") || !SensitiveRecord(text) {
			t.Errorf("credential %d was disclosed", i)
		}
		if got != Redact(got) {
			t.Errorf("redaction %d not stable", i)
		}
	}
}

func TestRecordWithPrivateField(t *testing.T) {
	for i, raw := range []string{
		`{"key":"{\"password\":\"abcd\"}"}`,
		`{"nested":{"api\u005fkey":"abcd"}}`,
		`data: {"text":"{\"device_code\":\"abcd\"}"}`,
		`{"task_credentials":[{"username":"private"}]}`,
	} {
		if !SensitiveRecord(raw) {
			t.Errorf("private record %d visible", i)
		}
	}
}
