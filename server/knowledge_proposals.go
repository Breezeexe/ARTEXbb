package server

import (
	"net/http"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/outputguard"
	"github.com/Autumn-27/artex/server/perm"
)

const (
	knowledgeProposals = knowledgePath + "/proposals"
	knowledgeProposal  = knowledgeProposals + "/{proposalID}"
	proposeNoteEdit    = "POST " + knowledgeItem + "/proposals"
	acceptNoteProposal = "POST " + knowledgeProposal + "/accept"
	rejectNoteProposal = "POST " + knowledgeProposal + "/reject"
)

func (s *Server) registerKnowledgeProposals(mux *apiMux) {
	for _, pattern := range []string{
		"POST " + knowledgeProposals, proposeNoteEdit, "GET " + knowledgeProposals,
		"GET " + knowledgeProposal, acceptNoteProposal, rejectNoteProposal,
	} {
		s.handle(mux, pattern, perm.Authenticated, s.knowledgeProposal)
	}
}

func (s *Server) knowledgeProposal(w http.ResponseWriter, r *http.Request) {
	p, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	// Read inputs before locking the operator. Run exactly the action bound
	// to this route, and send the response only after the transaction ends.
	run := func(status int, inputErr error, op func(*db.KnowledgeStore) (any, error)) {
		var result any
		err := s.m.pg.WithKnowledgeOperator(r.Context(), p.UserID, p.SessionID, func(store *db.KnowledgeStore) error {
			if inputErr != nil {
				return inputErr
			}
			if r.URL.RawQuery != "" {
				return db.ErrPolicyInvalid
			}
			var err error
			result, err = op(store)
			return err
		})
		if !rejectSensitiveContent(w, r, 0, err) {
			writeKnowledgeResult(w, status, result, err)
		}
	}

	switch r.Pattern {
	case "POST " + knowledgeProposals, proposeNoteEdit:
		var input db.KnowledgeInput
		var noteID *int64
		var base time.Time
		err := decodeNoteInput(&input, func(fields map[string]any) error {
			if r.Pattern == proposeNoteEdit {
				id, valid := pathInt(r, "noteID")
				if !valid || id <= 0 {
					return db.ErrPolicyInvalid
				}
				noteID = &id
				fields["base_updated_at"] = &base
			}
			return decodePolicyObject(w, r, fields)
		})
		if err == nil && noteContainsSecrets(input) {
			err = outputguard.ErrSensitive
		}
		run(http.StatusCreated, err, func(store *db.KnowledgeStore) (any, error) {
			return store.Propose(noteID, base, input)
		})
		return
	case "GET " + knowledgeProposals:
		run(http.StatusOK, nil, func(store *db.KnowledgeStore) (any, error) {
			return store.Proposals()
		})
		return
	}

	// A decision names the immutable proposal, never a new note payload.
	id, valid := pathInt(r, "proposalID")
	if !valid || id <= 0 {
		writeKnowledgeResult(w, 0, nil, db.ErrPolicyInvalid)
		return
	}
	switch r.Pattern {
	case "GET " + knowledgeProposal:
		run(http.StatusOK, nil, func(store *db.KnowledgeStore) (any, error) {
			return store.Proposal(id)
		})
	case acceptNoteProposal:
		var expected time.Time
		err := decodePolicyObject(w, r, map[string]any{"expected_updated_at": &expected})
		run(http.StatusOK, err, func(store *db.KnowledgeStore) (any, error) {
			return store.AcceptProposal(id, expected)
		})
	case rejectNoteProposal:
		err := decodePolicyObject(w, r, nil)
		run(http.StatusNoContent, err, func(store *db.KnowledgeStore) (any, error) {
			return nil, store.RemoveProposal(id)
		})
	default:
		writeKnowledgeResult(w, 0, nil, db.ErrPolicyInvalid)
	}
}
