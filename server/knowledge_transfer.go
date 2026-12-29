package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/sourceintel"
)

const knowledgeFileVersion = 1

type knowledgeFileError struct {
	NoteNumber int    `json:"note"` // 1-based position in the file, never a database ID.
	Message    string `json:"error"`
	Status     int    `json:"-"`
}

func (e *knowledgeFileError) Error() string { return e.Message }

// Named credentials can be too short for the general-purpose redactor.
// "Session: Review" is prose, whereas a session query parameter is not.
var noteCredential = regexp.MustCompile(`(?i)\b(?:session\s*=|(?:password|passwd|pwd|api[_-]?key|(?:client[_-]?)?secret|(?:(?:auth|access|refresh|id)[_-]?)?token|session[_-]?id|sid|authorization|cookie)["']?\s*[:=])\s*["']?[^\s"&#']`)

// The general-purpose redactor treats "Basic" followed by any long word
// as an HTTP header. A plain sentence-case Markdown heading is not a header.
var basicHeading = regexp.MustCompile(`(?m)^#{1,6}[ \t]+[Bb]asic[ \t]+([a-z]+(?:[ \t]+[a-z]+)*)[ \t]*\r?$`)

func sensitiveNoteText(text string) bool {
	if noteCredential.MatchString(text) {
		return true
	}
	if strings.Contains(text, "#") {
		text = basicHeading.ReplaceAllString(text, "$1")
	}
	return sourceintel.RedactSecrets(text) != text
}

func oversizedNote(number int) *knowledgeFileError {
	return &knowledgeFileError{number, "Note exceeds the 2 MiB limit.", http.StatusRequestEntityTooLarge}
}

// Check the editable text too: credentials can be pasted into Markdown or a
// link. Reject the entire transfer rather than silently changing the note.
func checkPortableNote(note db.KnowledgeInput, number int) *knowledgeFileError {
	if noteTextMatches(note, sensitiveNoteText) {
		return &knowledgeFileError{number, "Note may contain credentials.", http.StatusUnprocessableEntity}
	}
	return nil
}

func decodeKnowledgeImport(w http.ResponseWriter, r *http.Request) ([]db.KnowledgeInput, error) {
	var version int
	var records json.RawMessage
	if err := decodeBoundedObject(w, r, decodeMaxBytes, map[string]any{
		"version": &version, "notes": &records,
	}); err != nil {
		return nil, err
	}
	if version != knowledgeFileVersion || r.URL.RawQuery != "" {
		return nil, db.ErrPolicyInvalid
	}
	// RawMessage contains a complete JSON value. Decode one record at a
	// time rather than allocating a note for every element of an invalid array.
	dec := json.NewDecoder(bytes.NewReader(records))
	if start, err := dec.Token(); err != nil || start != json.Delim('[') {
		return nil, db.ErrPolicyInvalid
	}
	var notes []db.KnowledgeInput
	var raw json.RawMessage
	for dec.More() {
		if err := dec.Decode(&raw); err != nil {
			return nil, db.ErrPolicyInvalid
		}
		if len(raw) > maxCompanyMutationBodyBytes {
			return nil, oversizedNote(len(notes) + 1)
		}
		var note db.KnowledgeInput
		err := decodeNoteInput(&note, func(fields map[string]any) error {
			return decodeObjectFields(raw, fields)
		})
		if err != nil {
			return nil, &knowledgeFileError{len(notes) + 1, "Invalid note fields: check title, tags, content and links.", http.StatusBadRequest}
		}
		if problem := checkPortableNote(note, len(notes)+1); problem != nil {
			return nil, problem
		}
		notes = append(notes, note)
	}
	return notes, nil
}

func (s *Server) importKnowledge(w http.ResponseWriter, r *http.Request) {
	p, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	// Validate the whole file before taking locks. All inserts share the live
	// operator transaction, so a failed insert or session check rolls them back.
	notes, inputErr := decodeKnowledgeImport(w, r)
	err := s.m.pg.WithKnowledgeOperator(r.Context(), p.UserID, p.SessionID, func(store *db.KnowledgeStore) error {
		if inputErr != nil {
			return inputErr
		}
		// The catalog is newest first. Insert oldest first to preserve order.
		for i := len(notes) - 1; i >= 0; i-- {
			if _, err := store.Create(notes[i]); err != nil {
				return err
			}
		}
		return nil
	})
	var problem *knowledgeFileError
	switch {
	case errors.As(err, &problem):
		writeJSON(w, problem.Status, problem)
	case errors.Is(err, db.ErrPolicyInvalid):
		writeErr(w, http.StatusBadRequest, "Invalid knowledge JSON. Expected version 1 and a notes array.")
	case err != nil:
		writeCompanyPolicyError(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]int{"imported": len(notes)})
	}
}

func (s *Server) exportKnowledge(w http.ResponseWriter, r *http.Request) {
	p, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	// Bound the snapshot by the same encoded size that import accepts. Do not
	// start the download until the session check and all content checks pass.
	var file bytes.Buffer
	fmt.Fprintf(&file, `{"version":%d,"notes":[`, knowledgeFileVersion)
	enc := json.NewEncoder(&file)
	enc.SetEscapeHTML(false)
	var notes []db.KnowledgeInput
	err := s.m.pg.WithKnowledgeOperator(r.Context(), p.UserID, p.SessionID, func(store *db.KnowledgeStore) error {
		if r.URL.RawQuery != "" {
			return db.ErrPolicyInvalid
		}
		return store.Export(func(note db.KnowledgeInput) error {
			if len(notes) > 0 {
				file.WriteByte(',')
			}
			start := file.Len()
			if err := enc.Encode(note); err != nil {
				return err
			}
			// Encoder terminates each value with a newline; RawMessage on
			// import measures just the value, without this separator.
			if file.Len()-start-1 > maxCompanyMutationBodyBytes {
				return oversizedNote(len(notes) + 1)
			}
			if file.Len()+len("]}") > decodeMaxBytes {
				return &http.MaxBytesError{Limit: decodeMaxBytes}
			}
			notes = append(notes, note)
			return nil
		})
	})
	var limit *http.MaxBytesError
	var problem *knowledgeFileError
	switch {
	case errors.As(err, &problem):
		writeJSON(w, problem.Status, problem)
		return
	case errors.As(err, &limit):
		writeErr(w, http.StatusRequestEntityTooLarge, "Knowledge JSON exceeds the 32 MiB limit.")
		return
	case errors.Is(err, db.ErrPolicyInvalid):
		writeErr(w, http.StatusBadRequest, "Knowledge export does not accept filters.")
		return
	case err != nil:
		writeCompanyPolicyError(w, err)
		return
	}
	// Scanning a large file can outlive the session. Do not block revocation
	// during that work; recheck the operator before releasing the result.
	for i, note := range notes {
		if r.Context().Err() != nil {
			return
		}
		if problem = checkPortableNote(note, i+1); problem != nil {
			break
		}
	}
	if err := s.m.pg.WithKnowledgeOperator(r.Context(), p.UserID, p.SessionID, func(*db.KnowledgeStore) error { return nil }); err != nil {
		writeCompanyPolicyError(w, err)
		return
	}
	if problem != nil {
		writeJSON(w, problem.Status, problem)
		return
	}
	file.WriteString("]}")
	w.Header().Set("Content-Disposition", `attachment; filename="knowledge.json"`)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(file.Bytes())
}
