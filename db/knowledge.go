package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Autumn-27/artex/internal/outputguard"
)

type KnowledgeLink struct {
	URL         string `json:"url"`
	Description string `json:"description"`
}

type KnowledgeInput struct {
	Title   string          `json:"title"`
	Tags    []string        `json:"tags"`
	Content string          `json:"content"`
	Links   []KnowledgeLink `json:"links"`
}

// Redact legacy notes on display only. Export must inspect the original
// fields so it can reject the whole transfer instead of altering the file.
func (n *KnowledgeInput) redact() {
	n.Title, n.Content = outputguard.Redact(n.Title), outputguard.Redact(n.Content)
	for i, t := range n.Tags {
		n.Tags[i] = outputguard.Redact(t)
	}
	for i := range n.Links {
		link := &n.Links[i]
		link.URL, link.Description = outputguard.Redact(link.URL), outputguard.Redact(link.Description)
	}
}

type KnowledgeNote struct {
	ID int64 `json:"id"`
	KnowledgeInput
	UpdatedAt time.Time `json:"updated_at"`
}

// Only the operator session scopes this store. Selecting or deleting a
// program has no effect on a note.
type KnowledgeStore struct {
	ctx   context.Context
	query policyQueryer
}

func (d *DB) WithKnowledgeOperator(ctx context.Context, userID int64, sessionID string, op func(*KnowledgeStore) error) error {
	return d.WithPolicyOperator(ctx, userID, sessionID, func(s *PolicyStore) error {
		return op(&KnowledgeStore{ctx: ctx, query: s.query})
	})
}

const noteColumns = "id, title, pg_catalog.to_json(tags), content, links, updated_at"

func scanNote(row interface{ Scan(...any) error }) (*KnowledgeNote, error) {
	var note KnowledgeNote
	var tags, links []byte
	err := row.Scan(&note.ID, &note.Title, &tags, &note.Content, &links, &note.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil || json.Unmarshal(tags, &note.Tags) != nil || json.Unmarshal(links, &note.Links) != nil {
		return nil, errPolicyStorage
	}
	return &note, nil
}

// Export reads the current notes in catalog order from a single snapshot.
// Only their editable fields are portable, never local IDs or edit timestamps.
func (s *KnowledgeStore) Export(visit func(KnowledgeInput) error) error {
	rows, err := s.query.QueryContext(s.ctx, "SELECT "+noteColumns+`
FROM public.knowledge_notes ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return errPolicyStorage
	}
	defer rows.Close()
	for rows.Next() {
		note, err := scanNote(rows)
		if err != nil {
			return err
		}
		if err := visit(note.KnowledgeInput); err != nil {
			return err
		}
	}
	if rows.Err() != nil {
		return errPolicyStorage
	}
	return nil
}

func (s *KnowledgeStore) Get(id int64) (*KnowledgeNote, error) {
	note, err := scanNote(s.query.QueryRowContext(s.ctx, "SELECT "+noteColumns+`
FROM public.knowledge_notes WHERE id = $1`, id))
	if err == nil {
		note.redact()
	}
	return note, err
}

func (s *KnowledgeStore) Create(input KnowledgeInput) (*KnowledgeNote, error) {
	links, err := json.Marshal(input.Links)
	if err != nil {
		return nil, ErrPolicyInvalid
	}
	return scanNote(s.query.QueryRowContext(s.ctx, `
INSERT INTO public.knowledge_notes (title, tags, content, links)
VALUES ($1, $2, $3, $4) RETURNING `+noteColumns, input.Title, input.Tags, input.Content, links))
}

// Compare the last read timestamp under the row lock. A stale tab cannot
// discard another tab's work, and no previous copy of the note is kept.
func (s *KnowledgeStore) lockCurrent(id int64, expected time.Time) error {
	var updated time.Time
	err := s.query.QueryRowContext(s.ctx,
		"SELECT updated_at FROM public.knowledge_notes WHERE id = $1 FOR UPDATE", id).Scan(&updated)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrPolicyNotFound
	case err != nil:
		return errPolicyStorage
	case !updated.Equal(expected):
		return ErrPolicyConflict
	}
	return nil
}

func (s *KnowledgeStore) Update(id int64, expected time.Time, input KnowledgeInput) (*KnowledgeNote, error) {
	if err := s.lockCurrent(id, expected); err != nil {
		return nil, err
	}
	links, err := json.Marshal(input.Links)
	if err != nil {
		return nil, ErrPolicyInvalid
	}
	return scanNote(s.query.QueryRowContext(s.ctx, `
UPDATE public.knowledge_notes SET title = $2, tags = $3, content = $4, links = $5,
       updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE id = $1 RETURNING `+noteColumns, id, input.Title, input.Tags, input.Content, links))
}

func (s *KnowledgeStore) Delete(id int64, expected time.Time) error {
	if err := s.lockCurrent(id, expected); err != nil {
		return err
	}
	if err := s.query.QueryRowContext(s.ctx, "DELETE FROM public.knowledge_notes WHERE id = $1 RETURNING id", id).Scan(&id); err != nil {
		return errPolicyStorage
	}
	return nil
}

type KnowledgeSummary struct {
	ID    int64    `json:"id"`
	Title string   `json:"title"`
	Tags  []string `json:"tags"`
}

type KnowledgeCatalog struct {
	Notes []KnowledgeSummary `json:"notes"`
	Tags  []string           `json:"tags"`
}

// Compute matches and all tag choices from the same snapshot. Only return
// metadata to the caller, even when the match was in the Markdown or a link.
func (s *KnowledgeStore) List(q, tag string) (*KnowledgeCatalog, error) {
	if !validPolicyText(q, tag) {
		return nil, ErrPolicyInvalid
	}
	rows, err := s.query.QueryContext(s.ctx, `
SELECT id, title, pg_catalog.to_json(tags),
       ($2 = '' OR $2 = ANY(tags)) AND (
           $1 = '' OR strpos(lower(title), lower($1)) > 0
           OR strpos(lower(content), lower($1)) > 0
           OR EXISTS (SELECT FROM unnest(tags) t WHERE strpos(lower(t), lower($1)) > 0)
           OR EXISTS (SELECT FROM jsonb_to_recordset(links) AS l(url text, description text)
                      WHERE strpos(lower(l.url), lower($1)) > 0 OR strpos(lower(l.description), lower($1)) > 0)
       ) AS matches
FROM public.knowledge_notes ORDER BY updated_at DESC, id DESC`, q, tag)
	if err != nil {
		return nil, errPolicyStorage
	}
	defer rows.Close()
	catalog := &KnowledgeCatalog{Notes: []KnowledgeSummary{}, Tags: []string{}}
	seen := make(map[string]bool)
	for rows.Next() {
		var note KnowledgeSummary
		var tags []byte
		var matches bool
		if err := rows.Scan(&note.ID, &note.Title, &tags, &matches); err != nil || json.Unmarshal(tags, &note.Tags) != nil {
			return nil, errPolicyStorage
		}
		note.Title = outputguard.Redact(note.Title)
		for i, t := range note.Tags {
			note.Tags[i] = outputguard.Redact(t)
		}
		if matches {
			catalog.Notes = append(catalog.Notes, note)
		}
		for _, t := range note.Tags {
			if !seen[t] {
				seen[t] = true
				catalog.Tags = append(catalog.Tags, t)
			}
		}
	}
	if rows.Err() != nil {
		return nil, errPolicyStorage
	}
	slices.Sort(catalog.Tags)
	return catalog, nil
}
