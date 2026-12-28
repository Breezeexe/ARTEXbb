package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

type DocumentSummary struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	Title     string `json:"title"`
	Revision  int64  `json:"revision"`
}

type ProgramDocument struct {
	DocumentSummary
	Markdown string `json:"markdown"`
}

// DocumentStore is bound to a single existing owner and the transaction
// checking the operator session. It exposes no policy decision methods.
type DocumentStore struct {
	ctx       context.Context
	query     policyQueryer
	companyID int64
}

func (d *DB) WithDocumentOperator(ctx context.Context, userID int64, sessionID string, companyID int64, op func(*DocumentStore) error) error {
	return d.WithPolicyOperator(ctx, userID, sessionID, func(s *PolicyStore) error {
		if companyID <= 0 {
			return ErrPolicyInvalid
		}
		if err := s.LockCompany(companyID); err != nil {
			return err
		}
		return op(&DocumentStore{ctx: ctx, query: s.query, companyID: companyID})
	})
}

const documentHead = `
FROM public.program_documents d
JOIN public.program_document_revisions r ON r.document_id OPERATOR(pg_catalog.=) d.id
    AND r.revision OPERATOR(pg_catalog.=) d.revision
WHERE d.company_id OPERATOR(pg_catalog.=) $1`

func (s *DocumentStore) List() ([]DocumentSummary, error) {
	rows, err := s.query.QueryContext(s.ctx,
		`SELECT d.id, d.company_id, r.title, d.revision `+documentHead+` ORDER BY r.saved_at DESC, d.id DESC`, s.companyID)
	if err != nil {
		return nil, errPolicyStorage
	}
	defer rows.Close()
	docs := []DocumentSummary{}
	for rows.Next() {
		var row DocumentSummary
		if err := rows.Scan(&row.ID, &row.CompanyID, &row.Title, &row.Revision); err != nil {
			return nil, errPolicyStorage
		}
		docs = append(docs, row)
	}
	if rows.Err() != nil {
		return nil, errPolicyStorage
	}
	return docs, nil
}

func (s *DocumentStore) Get(id int64) (*ProgramDocument, error) {
	var doc ProgramDocument
	err := s.query.QueryRowContext(s.ctx,
		`SELECT d.id, d.company_id, r.title, d.revision, r.markdown `+documentHead+` AND d.id OPERATOR(pg_catalog.=) $2`, s.companyID, id).
		Scan(&doc.ID, &doc.CompanyID, &doc.Title, &doc.Revision, &doc.Markdown)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, errPolicyStorage
	}
	return &doc, nil
}

// The identity and first revision must either both commit or both roll back.
func (s *DocumentStore) Create(title, markdown string) (*ProgramDocument, error) {
	var id int64
	if err := s.query.QueryRowContext(s.ctx,
		`INSERT INTO public.program_documents (company_id) VALUES ($1) RETURNING id`, s.companyID).Scan(&id); err != nil {
		return nil, errPolicyStorage
	}
	return s.appendRevision(id, 1, title, markdown)
}

// A stale tab must never replace a newer save. Check the owner before
// distinguishing a stale head from a document that does not exist here.
func (s *DocumentStore) Update(id, expected int64, title, markdown string) (*ProgramDocument, error) {
	var revision int64
	err := s.query.QueryRowContext(s.ctx, `
SELECT revision FROM public.program_documents
WHERE company_id OPERATOR(pg_catalog.=) $1 AND id OPERATOR(pg_catalog.=) $2 FOR UPDATE`, s.companyID, id).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, errPolicyStorage
	}
	if revision != expected {
		return nil, ErrPolicyConflict
	}
	err = s.query.QueryRowContext(s.ctx, `
UPDATE public.program_documents SET revision = revision OPERATOR(pg_catalog.+) 1
WHERE company_id OPERATOR(pg_catalog.=) $1 AND id OPERATOR(pg_catalog.=) $2
RETURNING revision`, s.companyID, id).Scan(&revision)
	if err != nil {
		return nil, errPolicyStorage
	}
	return s.appendRevision(id, revision, title, markdown)
}

func (s *DocumentStore) appendRevision(id, revision int64, title, markdown string) (*ProgramDocument, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 255 || !validPolicyText(title, markdown) || strings.ContainsAny(title, "\r\n") {
		return nil, ErrPolicyInvalid
	}
	doc := &ProgramDocument{DocumentSummary: DocumentSummary{ID: id, CompanyID: s.companyID, Revision: revision}}
	err := s.query.QueryRowContext(s.ctx, `
INSERT INTO public.program_document_revisions(document_id, revision, title, markdown)
VALUES ($1, $2, $3, $4) RETURNING title, markdown`, id, revision, title, markdown).Scan(&doc.Title, &doc.Markdown)
	if err != nil {
		return nil, errPolicyStorage
	}
	return doc, nil
}
