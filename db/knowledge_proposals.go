package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Autumn-27/artex/internal/outputguard"
)

type KnowledgeProposalSummary struct {
	ID     int64  `json:"id"`
	NoteID *int64 `json:"note_id"`
	Title  string `json:"title"`
}

type KnowledgeProposal struct {
	ID       int64          `json:"id"`
	Proposed KnowledgeInput `json:"proposed"`
	Current  *KnowledgeNote `json:"current"`
	Stale    bool           `json:"stale"`
}

func (s *KnowledgeStore) Propose(noteID *int64, base time.Time, input KnowledgeInput) (*KnowledgeProposalSummary, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, ErrPolicyInvalid
	}
	p := KnowledgeProposalSummary{Title: input.Title, NoteID: noteID}
	if noteID == nil {
		err = s.query.QueryRowContext(s.ctx, `
INSERT INTO public.knowledge_proposals (proposed) VALUES ($1) RETURNING id`, raw).Scan(&p.ID)
	} else {
		// A manual save during generation must already be visible as a
		// conflict on the very first comparison, not just after delivery.
		if base.IsZero() {
			return nil, ErrPolicyInvalid
		}
		err = s.query.QueryRowContext(s.ctx, `
INSERT INTO public.knowledge_proposals (note_id, base_updated_at, proposed)
SELECT id, $2, $3 FROM public.knowledge_notes WHERE id=$1 RETURNING id`, *noteID, base, raw).Scan(&p.ID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, errPolicyStorage
	}
	return &p, nil
}

func (s *KnowledgeStore) Proposals() ([]KnowledgeProposalSummary, error) {
	rows, err := s.query.QueryContext(s.ctx, `
SELECT id, note_id, proposed->>'title' FROM public.knowledge_proposals ORDER BY id DESC`)
	if err != nil {
		return nil, errPolicyStorage
	}
	defer rows.Close()
	out := []KnowledgeProposalSummary{}
	for rows.Next() {
		var p KnowledgeProposalSummary
		if err := rows.Scan(&p.ID, &p.NoteID, &p.Title); err != nil {
			return nil, errPolicyStorage
		}
		p.Title = outputguard.Redact(p.Title)
		out = append(out, p)
	}
	if rows.Err() != nil {
		return nil, errPolicyStorage
	}
	return out, nil
}

func (s *KnowledgeStore) Proposal(id int64) (*KnowledgeProposal, error) {
	p := KnowledgeProposal{ID: id}
	var raw []byte
	var noteID *int64
	var base *time.Time
	err := s.query.QueryRowContext(s.ctx, `
SELECT proposed, note_id, base_updated_at FROM public.knowledge_proposals WHERE id=$1`, id).Scan(&raw, &noteID, &base)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil || json.Unmarshal(raw, &p.Proposed) != nil {
		return nil, errPolicyStorage
	}
	p.Proposed.redact()
	if noteID != nil {
		p.Current, err = s.Get(*noteID)
		if err != nil {
			return nil, err
		}
		p.Stale = !p.Current.UpdatedAt.Equal(*base)
	}
	return &p, nil
}

func (s *KnowledgeStore) RemoveProposal(id int64) error {
	err := s.query.QueryRowContext(s.ctx,
		"DELETE FROM public.knowledge_proposals WHERE id=$1 RETURNING id", id).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPolicyNotFound
	}
	if err != nil {
		return errPolicyStorage
	}
	return nil
}

func (s *KnowledgeStore) AcceptProposal(id int64, expected time.Time) (*KnowledgeNote, error) {
	p, err := s.Proposal(id)
	if err != nil {
		return nil, err
	}
	if (p.Current == nil) != expected.IsZero() {
		return nil, ErrPolicyInvalid
	}
	// Lock an existing note before consuming its proposal, in the same
	// order as ON DELETE CASCADE. A lost decision race rolls back the edit.
	if p.Current != nil {
		note, err := s.Update(p.Current.ID, expected, p.Proposed)
		if err != nil {
			return nil, err
		}
		return note, s.RemoveProposal(id)
	}
	if err := s.RemoveProposal(id); err != nil {
		return nil, err
	}
	return s.Create(p.Proposed)
}
