package server

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/server/perm"
	"github.com/Autumn-27/artex/sourceintel"
)

const (
	knowledgePath = "/api/knowledge"
	knowledgeItem = knowledgePath + "/{noteID}"
)

func (s *Server) registerKnowledge(mux *apiMux) {
	s.handle(mux, "GET "+knowledgePath+"/export", perm.Authenticated, s.exportKnowledge)
	s.handle(mux, "POST "+knowledgePath+"/import", perm.Authenticated, s.importKnowledge)
	for _, pattern := range []string{
		"GET " + knowledgePath, "POST " + knowledgePath,
		"GET " + knowledgeItem, "PUT " + knowledgeItem, "DELETE " + knowledgeItem,
	} {
		s.handle(mux, pattern, perm.Authenticated, s.knowledge)
	}
	s.registerKnowledgeProposals(mux)
}

func decodeNote(w http.ResponseWriter, r *http.Request, input *db.KnowledgeInput, expected *time.Time) error {
	return decodeNoteInput(input, func(fields map[string]any) error {
		if r.Method == http.MethodPut {
			fields["expected_updated_at"] = expected
		}
		return decodePolicyObject(w, r, fields)
	})
}

type noteLinkInput struct {
	URL, Description db.PolicyText
}

// Named credentials and session parameters are sensitive even when their
// values are too short for the general-purpose redactor to recognize.
var noteCredential = regexp.MustCompile(`(?i)\b(?:password|passwd|pwd|api[_-]?key|(?:client[_-]?)?secret|(?:(?:auth|access|refresh|id)[_-]?)?token|session(?:[_-]?id)?|sid|authorization|cookie)["']?\s*[:=]\s*["']?[^\s"&#']`)

func noteContainsSecrets(note db.KnowledgeInput) bool {
	sensitive := func(text string) bool {
		return noteCredential.MatchString(text) || sourceintel.RedactSecrets(text) != text
	}
	return sensitive(note.Title) || sensitive(note.Content) || slices.ContainsFunc(note.Tags, sensitive) ||
		slices.ContainsFunc(note.Links, func(link db.KnowledgeLink) bool {
			// Inspect escaped query names too, without changing the saved URL.
			decoded, err := url.QueryUnescape(link.URL)
			return err != nil || sensitive(link.URL) || (decoded != link.URL && sensitive(decoded)) || sensitive(link.Description)
		})
}

func (link *noteLinkInput) UnmarshalJSON(raw []byte) error {
	return decodeObjectFields(raw, map[string]any{"url": &link.URL, "description": &link.Description})
}

// Use the same required fields and validation for single notes and imports.
// A link is data only. Parse the address locally; never resolve or preview it.
func decodeNoteInput(input *db.KnowledgeInput, decode func(map[string]any) error) error {
	var title, content *db.PolicyText
	var tags []db.PolicyText
	var links []noteLinkInput
	fields := map[string]any{"title": &title, "tags": &tags, "content": &content, "links": &links}
	if err := decode(fields); err != nil {
		return err
	}
	if title == nil || content == nil || tags == nil || links == nil || strings.TrimSpace(string(*title)) == "" {
		return db.ErrPolicyInvalid
	}
	input.Title, input.Content = string(*title), string(*content)
	input.Tags = make([]string, 0, len(tags))
	seen := make(map[string]bool)
	for _, raw := range tags {
		tag := strings.TrimSpace(string(raw))
		if tag == "" || strings.ContainsAny(tag, ",\r\n") || seen[tag] {
			return db.ErrPolicyInvalid
		}
		seen[tag] = true
		input.Tags = append(input.Tags, tag)
	}
	input.Links = make([]db.KnowledgeLink, 0, len(links))
	for _, link := range links {
		address, description := string(link.URL), string(link.Description)
		u, err := url.Parse(address)
		if strings.TrimSpace(description) == "" || err != nil || u.Hostname() == "" ||
			(u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
			return db.ErrPolicyInvalid
		}
		if port := u.Port(); port != "" {
			if _, err := strconv.ParseUint(port, 10, 16); err != nil {
				return db.ErrPolicyInvalid
			}
		}
		input.Links = append(input.Links, db.KnowledgeLink{URL: address, Description: description})
	}
	return nil
}

func (s *Server) knowledge(w http.ResponseWriter, r *http.Request) {
	p, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	// Read request bodies before taking operator or note locks.
	var input db.KnowledgeInput
	var expected time.Time
	var inputErr error
	switch r.Method {
	case http.MethodPost, http.MethodPut:
		inputErr = decodeNote(w, r, &input, &expected)
	case http.MethodDelete:
		inputErr = decodePolicyObject(w, r, map[string]any{"expected_updated_at": &expected})
	}
	status := http.StatusOK
	var result any
	err := s.m.pg.WithKnowledgeOperator(r.Context(), p.UserID, p.SessionID, func(store *db.KnowledgeStore) error {
		if inputErr != nil {
			return inputErr
		}
		if r.Pattern == "GET "+knowledgePath {
			query, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				return db.ErrPolicyInvalid
			}
			for key, values := range query {
				if (key != "q" && key != "tag") || len(values) != 1 {
					return db.ErrPolicyInvalid
				}
			}
			result, err = store.List(strings.TrimSpace(query.Get("q")), query.Get("tag"))
			return err
		}
		if r.URL.RawQuery != "" {
			return db.ErrPolicyInvalid
		}
		var err error
		if r.Pattern == "POST "+knowledgePath {
			status = http.StatusCreated
			result, err = store.Create(input)
			return err
		}
		id, valid := pathInt(r, "noteID")
		if !valid || id <= 0 || (r.Pattern != "GET "+knowledgeItem && expected.IsZero()) {
			return db.ErrPolicyInvalid
		}
		switch r.Pattern {
		case "GET " + knowledgeItem:
			result, err = store.Get(id)
		case "PUT " + knowledgeItem:
			result, err = store.Update(id, expected, input)
		case "DELETE " + knowledgeItem:
			status = http.StatusNoContent
			return store.Delete(id, expected)
		default:
			return db.ErrPolicyInvalid
		}
		return err
	})
	writeKnowledgeResult(w, status, result, err)
}

func writeKnowledgeResult(w http.ResponseWriter, status int, result any, err error) {
	switch {
	case errors.Is(err, db.ErrPolicyInvalid):
		writeErr(w, http.StatusBadRequest, "Invalid note request")
	case errors.Is(err, db.ErrPolicyNotFound):
		writeErr(w, http.StatusNotFound, "Note not found")
	case errors.Is(err, db.ErrPolicyConflict):
		writeErr(w, http.StatusConflict, "Note has changed")
	case err != nil:
		writeCompanyPolicyError(w, err)
	case status == http.StatusNoContent:
		w.WriteHeader(status)
	default:
		writeJSON(w, status, result)
	}
}
