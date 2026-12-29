package server

import (
	"fmt"
	"os"
	"reflect"
	"testing"
)

const (
	proposalsURL = notesURL + "/proposals"
	// Simulated AI response at the delivery boundary, not a decision.
	suggestedNote = `{"title":"Чтение","tags":["Книги"],"content":"# 日本語\r\nТекст  \n","links":[{"url":"https://example.invalid/book","description":"Книга"}]}`
)

type proposalSummary struct {
	ID     int64  `json:"id"`
	NoteID *int64 `json:"note_id"`
	Title  string `json:"title"`
}

func (p proposalSummary) path() string {
	return fmt.Sprintf("%s/%d", proposalsURL, p.ID)
}

type proposalReview struct {
	ID       int64
	Proposed noteResponse
	Current  *noteResponse
	Stale    bool
}

// Attach the timestamp from the note supplied to the model, not a fresh read
// after its response arrives.
func basedOnNote(note noteResponse, response string) string {
	return fmt.Sprintf(`{"base_updated_at":%q,%s`, note.UpdatedAt, response[1:])
}

func TestKnowledgeProposalsBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_KNOWLEDGE_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_KNOWLEDGE_BROWSER=1 after npm run build:static")
	}
	f := newPolicyHTTPFixture(t)
	const original = `{"title":"Книга","tags":[],"content":"Оригинал","links":[]}`
	n := readPolicyResponse[noteResponse](t, f.expect(t, 201, "POST", notesURL, original))
	edits := fmt.Sprintf("%s/%d/proposals", notesURL, n.ID)
	f.expect(t, 201, "POST", proposalsURL, suggestedNote)
	f.expect(t, 201, "POST", proposalsURL, `{"title":"Не добавлять","tags":[],"content":"![Image](/api/note-image)","links":[]}`)
	f.expect(t, 201, "POST", edits, basedOnNote(n, `{"title":"Не заменять","tags":[],"content":"Отклонить","links":[]}`))
	f.expect(t, 201, "POST", edits, basedOnNote(n, `{"title":"Новый заголовок","tags":[],"content":"Предложенный текст","links":[]}`))
	f.runWorkspaceBrowser(t, "scripts/knowledge-proposals-browser.mjs", knowledgePath, knowledgePath+"/")
}

func TestKnowledgeProposalOnlyExplicitDecisions(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	for _, invalid := range []string{
		`{"title":"Draft","tags":[],"content":"","links":[],"accepted":true}`,
		`{"title":"Draft","tags":[],"content":"Authorization: Bearer synthetic-123-fixture","links":[]}`,
		`{"title":"Draft","tags":[],"content":"","links":[{"url":"https://example.invalid/?access_%74oken=synthetic-123-fixture","description":"Example"}]}`,
		`{"title":"Draft","tags":[],"content":"","links":[{"url":"javascript:void(0)","description":"Example"}]}`,
	} {
		f.expect(t, 400, "POST", proposalsURL, invalid)
	}
	p := readPolicyResponse[proposalSummary](t, f.expect(t, 201, "POST", proposalsURL, suggestedNote))
	for _, path := range []string{proposalsURL, p.path()} {
		assertPolicyResponse(t, f.request("GET", path, "", "", nil), 401)
	}
	for _, action := range []string{"/accept", "/reject"} {
		path := p.path() + action
		assertPolicyResponse(t, f.request("POST", path, "", "{}", nil), 401)
		f.expect(t, 400, "POST", path, `{"content":"not reviewed"}`)
		f.expect(t, 400, "POST", path, "")
	}
	f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	f.expect(t, 401, "POST", p.path()+"/accept", "{}")
	f.expect(t, 401, "POST", p.path()+"/reject", "{}")
	f.token = f.login(t, artexUsername)
	queue := readPolicyResponse[[]proposalSummary](t, f.expect(t, 200, "GET", proposalsURL, ""))
	list := readPolicyResponse[struct{ Notes []noteResponse }](t, f.expect(t, 200, "GET", notesURL, ""))
	if !reflect.DeepEqual(queue, []proposalSummary{p}) || len(list.Notes) != 0 {
		t.Fatal("invalid submission or decision changed the queue or notes")
	}
}

func TestKnowledgeProposalEdit(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const original = `{"title":"Статья","content":"Оригинал","tags":["Автор"],"links":[]}`
	note := readPolicyResponse[noteResponse](t, f.expect(t, 201, "POST", notesURL, original))
	path := fmt.Sprintf("%s/%d", notesURL, note.ID)
	reopen := func() noteResponse {
		return readPolicyResponse[noteResponse](t, f.expect(t, 200, "GET", path, ""))
	}
	for _, decision := range []string{"reject", "accept"} {
		p := readPolicyResponse[proposalSummary](t, f.expect(t, 201, "POST", path+"/proposals", basedOnNote(note, suggestedNote)))
		if p.NoteID == nil || *p.NoteID != note.ID {
			t.Fatalf("edit not linked to the requested note: %+v", p)
		}
		view := readPolicyResponse[proposalReview](t, f.expect(t, 200, "GET", p.path(), ""))
		if view.Stale || !reflect.DeepEqual(view.Current, &note) || view.Proposed.Title != "Чтение" || !reflect.DeepEqual(reopen(), note) {
			t.Fatalf("wrong comparison or premature write: %+v", view)
		}
		if decision == "reject" {
			f.expect(t, 204, "POST", p.path()+"/reject", "{}")
			if !reflect.DeepEqual(reopen(), note) {
				t.Fatal("reject changed the note or its timestamp")
			}
		} else {
			f.expect(t, 400, "POST", p.path()+"/accept", "{}")
			body := fmt.Sprintf(`{"expected_updated_at":%q}`, note.UpdatedAt)
			saved := readPolicyResponse[noteResponse](t, f.expect(t, 200, "POST", p.path()+"/accept", body))
			want := view.Proposed
			want.ID, want.UpdatedAt = note.ID, saved.UpdatedAt
			if saved.UpdatedAt == note.UpdatedAt || !reflect.DeepEqual(saved, want) || !reflect.DeepEqual(reopen(), want) {
				t.Fatal("accepted edit did not replace exactly the reviewed note")
			}
		}
		list := readPolicyResponse[struct{ Notes []noteResponse }](t, f.expect(t, 200, "GET", notesURL, ""))
		if len(list.Notes) != 1 || list.Notes[0].ID != note.ID || list.Notes[0].Title != reopen().Title {
			t.Fatalf("edit changed the catalog incorrectly: %+v", list)
		}
		if got := readPolicyResponse[[]proposalSummary](t, f.expect(t, 200, "GET", proposalsURL, "")); len(got) != 0 {
			t.Fatalf("decided edit still visible: %+v", got)
		}
	}
}

func TestKnowledgeProposalRequiresLatestComparison(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const original = `{"title":"Статья","content":"Оригинал","tags":[],"links":[]}`
	n := readPolicyResponse[noteResponse](t, f.expect(t, 201, "POST", notesURL, original))
	path := fmt.Sprintf("%s/%d", notesURL, n.ID)
	propose := func() proposalSummary {
		return readPolicyResponse[proposalSummary](t, f.expect(t, 201, "POST", path+"/proposals", basedOnNote(n, suggestedNote)))
	}
	p := propose()
	compare := func() proposalReview {
		return readPolicyResponse[proposalReview](t, f.expect(t, 200, "GET", p.path(), ""))
	}
	before := compare()
	edit := fmt.Sprintf(`{"title":"Статья","content":"Вручную","tags":[],"links":[],"expected_updated_at":%q}`, n.UpdatedAt)
	manual := readPolicyResponse[noteResponse](t, f.expect(t, 200, "PUT", path, edit))
	late := propose()
	lateReview := readPolicyResponse[proposalReview](t, f.expect(t, 200, "GET", late.path(), ""))
	if !lateReview.Stale || !reflect.DeepEqual(lateReview.Current, &manual) {
		t.Fatal("late model response was presented as based on the fresh manual edit")
	}
	f.expect(t, 204, "POST", late.path()+"/reject", "{}")
	f.expect(t, 400, "POST", path+"/proposals", suggestedNote)
	version := func(note *noteResponse) string {
		return fmt.Sprintf(`{"expected_updated_at":%q}`, note.UpdatedAt)
	}
	f.expect(t, 409, "POST", p.path()+"/accept", version(before.Current))
	after := compare()
	if !after.Stale || !reflect.DeepEqual(after.Current, &manual) || !reflect.DeepEqual(after.Proposed, before.Proposed) {
		t.Fatal("stale acceptance lost the manual edit or the proposal")
	}
	saved := readPolicyResponse[noteResponse](t, f.expect(t, 200, "POST", p.path()+"/accept", version(after.Current)))
	if saved.ID != n.ID || saved.Content != before.Proposed.Content {
		t.Fatal("the latest comparison could not be accepted")
	}
	orphan := propose()
	f.expect(t, 204, "DELETE", path, version(&saved))
	f.expect(t, 404, "POST", orphan.path()+"/accept", "{}")
	f.expect(t, 404, "POST", path+"/proposals", basedOnNote(saved, suggestedNote))
	if got := readPolicyResponse[[]proposalSummary](t, f.expect(t, 200, "GET", proposalsURL, "")); len(got) != 0 {
		t.Fatal("deleting the original left an orphan proposal")
	}
}

func TestKnowledgeProposalConcurrentAccept(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	p := readPolicyResponse[proposalSummary](t, f.expect(t, 201, "POST", proposalsURL, suggestedNote))
	status := make(chan int, 2)
	for range 2 {
		go func() {
			status <- f.request("POST", p.path()+"/accept", f.token, "{}", nil).Code
		}()
	}
	first, second := <-status, <-status
	if min(first, second) != 200 || max(first, second) != 404 {
		t.Fatalf("concurrent decisions: got %d and %d, want one success", first, second)
	}
	list := readPolicyResponse[struct{ Notes []noteResponse }](t, f.expect(t, 200, "GET", notesURL, ""))
	if len(list.Notes) != 1 || list.Notes[0].Title != "Чтение" {
		t.Fatal("concurrent acceptance must create just one note")
	}
}

func TestKnowledgeProposalNewNote(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	queue := func() []proposalSummary {
		return readPolicyResponse[[]proposalSummary](t, f.expect(t, 200, "GET", proposalsURL, ""))
	}
	catalog := func() struct{ Notes, Tags []any } {
		return readPolicyResponse[struct{ Notes, Tags []any }](t, f.expect(t, 200, "GET", notesURL, ""))
	}
	for _, decision := range []string{"reject", "accept"} {
		p := readPolicyResponse[proposalSummary](t, f.expect(t, 201, "POST", proposalsURL, suggestedNote))
		if p.ID <= 0 || p.NoteID != nil || p.Title != "Чтение" || !reflect.DeepEqual(queue(), []proposalSummary{p}) {
			t.Fatalf("new proposal missing from queue: %+v", p)
		}
		view := readPolicyResponse[proposalReview](t, f.expect(t, 200, "GET", p.path(), ""))
		if view.ID != p.ID || view.Current != nil || view.Stale || view.Proposed.Title != p.Title ||
			view.Proposed.Content != "# 日本語\r\nТекст  \n" || !reflect.DeepEqual(view.Proposed.Tags, []string{"Книги"}) ||
			len(view.Proposed.Links) != 1 || view.Proposed.Links[0].URL != "https://example.invalid/book" ||
			view.Proposed.Links[0].Description != "Книга" {
			t.Fatalf("incomplete proposal: %+v", view)
		}
		if got := catalog(); len(got.Notes)+len(got.Tags) != 0 {
			t.Fatal("the pending note or its tags leaked into the catalog")
		}
		if decision == "reject" {
			f.expect(t, 204, "POST", p.path()+"/reject", "{}")
			if got := catalog(); len(got.Notes)+len(got.Tags) != 0 {
				t.Fatal("reject created a note")
			}
		} else {
			saved := readPolicyResponse[noteResponse](t, f.expect(t, 200, "POST", p.path()+"/accept", "{}"))
			reopened := readPolicyResponse[noteResponse](t, f.expect(t, 200, "GET", fmt.Sprintf("%s/%d", notesURL, saved.ID), ""))
			want := view.Proposed
			want.ID, want.UpdatedAt = saved.ID, saved.UpdatedAt
			if saved.ID <= 0 || saved.UpdatedAt == "" || !reflect.DeepEqual(saved, want) || !reflect.DeepEqual(reopened, want) {
				t.Fatalf("accepted note: %+v, reopened: %+v", saved, reopened)
			}
		}
		f.expect(t, 404, "POST", p.path()+"/accept", "{}")
		f.expect(t, 404, "GET", p.path(), "")
		if got := queue(); got == nil || len(got) != 0 {
			t.Fatalf("decided proposal still visible: %+v", got)
		}
	}
	if got := catalog(); len(got.Notes) != 1 || len(got.Tags) != 1 {
		t.Fatal("acceptance or its retry created an unexpected number of notes")
	}
}
