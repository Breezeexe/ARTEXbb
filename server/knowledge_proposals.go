package server

import (
	"net/http"
	"time"

	"github.com/Autumn-27/artex/db"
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
	// Delivery accepts only note fields. A separate operator decision names
	// the immutable proposal, never a replacement payload from the client.
	var input db.KnowledgeInput
	var expected time.Time
	var inputErr error
	switch r.Pattern {
	case "POST " + knowledgeProposals, proposeNoteEdit:
		inputErr = decodeNote(w, r, &input, nil)
		if inputErr == nil && noteContainsSecrets(input) {
			inputErr = db.ErrPolicyInvalid
		}
	case acceptNoteProposal:
		inputErr = decodePolicyObject(w, r, map[string]any{"expected_updated_at": &expected})
	case rejectNoteProposal:
		inputErr = decodePolicyObject(w, r, nil)
	}
	status := http.StatusOK
	var result any
	err := s.m.pg.WithKnowledgeOperator(r.Context(), p.UserID, p.SessionID, func(store *db.KnowledgeStore) error {
		if inputErr != nil {
			return inputErr
		}
		if r.URL.RawQuery != "" {
			return db.ErrPolicyInvalid
		}
		var err error
		switch r.Pattern {
		case "POST " + knowledgeProposals, proposeNoteEdit:
			var noteID *int64
			if r.Pattern == proposeNoteEdit {
				id, valid := pathInt(r, "noteID")
				if !valid || id <= 0 {
					return db.ErrPolicyInvalid
				}
				noteID = &id
			}
			status = http.StatusCreated
			result, err = store.Propose(noteID, input)
		case "GET " + knowledgeProposals:
			result, err = store.Proposals()
		default:
			id, valid := pathInt(r, "proposalID")
			if !valid || id <= 0 {
				return db.ErrPolicyInvalid
			}
			switch r.Pattern {
			case "GET " + knowledgeProposal:
				result, err = store.Proposal(id)
			case acceptNoteProposal:
				result, err = store.AcceptProposal(id, expected)
			case rejectNoteProposal:
				status = http.StatusNoContent
				return store.RemoveProposal(id)
			default:
				return db.ErrPolicyInvalid
			}
		}
		return err
	})
	writeKnowledgeResult(w, status, result, err)
}
