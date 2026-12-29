package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/internal/outputguard"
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
	redacted bool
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

const documentRevisions = `
FROM public.program_documents d
JOIN public.program_document_revisions r ON r.document_id OPERATOR(pg_catalog.=) d.id
WHERE d.company_id OPERATOR(pg_catalog.=) $1`

const documentHead = documentRevisions + ` AND r.revision OPERATOR(pg_catalog.=) d.revision`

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
		row.Title = outputguard.Redact(row.Title)
		docs = append(docs, row)
	}
	if rows.Err() != nil {
		return nil, errPolicyStorage
	}
	return docs, nil
}

func (s *DocumentStore) Get(id int64) (*ProgramDocument, error) {
	return scanDocument(s.query.QueryRowContext(s.ctx,
		`SELECT d.id, d.company_id, r.title, d.revision, r.markdown `+documentHead+` AND d.id OPERATOR(pg_catalog.=) $2`, s.companyID, id))
}

func (s *DocumentStore) GetRevision(id, revision int64) (*ProgramDocument, error) {
	return scanDocument(s.query.QueryRowContext(s.ctx,
		`SELECT d.id, d.company_id, r.title, r.revision, r.markdown `+documentRevisions+`
AND d.id OPERATOR(pg_catalog.=) $2 AND r.revision OPERATOR(pg_catalog.=) $3`, s.companyID, id, revision))
}

func scanDocument(row *sql.Row) (*ProgramDocument, error) {
	var doc ProgramDocument
	err := row.Scan(&doc.ID, &doc.CompanyID, &doc.Title, &doc.Revision, &doc.Markdown)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, errPolicyStorage
	}
	title, markdown := outputguard.Redact(doc.Title), outputguard.Redact(doc.Markdown)
	doc.redacted = title != doc.Title || markdown != doc.Markdown
	doc.Title, doc.Markdown = title, markdown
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

func (s *DocumentStore) Update(id, expected int64, title, markdown string) (*ProgramDocument, error) {
	if err := s.lockExpectedHead(id, expected); err != nil {
		return nil, err
	}
	var revision int64
	err := s.query.QueryRowContext(s.ctx, `
UPDATE public.program_documents SET revision = revision OPERATOR(pg_catalog.+) 1
WHERE company_id OPERATOR(pg_catalog.=) $1 AND id OPERATOR(pg_catalog.=) $2
RETURNING revision`, s.companyID, id).Scan(&revision)
	if err != nil {
		return nil, errPolicyStorage
	}
	return s.appendRevision(id, revision, title, markdown)
}

// A stale tab must never replace a newer save. Check the owner before
// distinguishing a stale head from a document that does not exist here.
func (s *DocumentStore) lockExpectedHead(id, expected int64) error {
	var revision int64
	err := s.query.QueryRowContext(s.ctx, `
SELECT revision FROM public.program_documents
WHERE company_id OPERATOR(pg_catalog.=) $1 AND id OPERATOR(pg_catalog.=) $2 FOR UPDATE`, s.companyID, id).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPolicyNotFound
	}
	if err != nil {
		return errPolicyStorage
	}
	if revision != expected {
		return ErrPolicyConflict
	}
	return nil
}

// RestoreRevision copies an immutable, owner-scoped revision into a new head.
// Update locks and checks the head in case another tab saved since selection.
func (s *DocumentStore) RestoreRevision(id, revision, expected int64) (*ProgramDocument, error) {
	source, err := s.GetRevision(id, revision)
	if err != nil {
		return nil, err
	}
	if revision == expected {
		// Still distinguish a stale expected revision from the current head.
		if err := s.lockExpectedHead(id, expected); err != nil {
			return nil, err
		}
		return nil, ErrPolicyInvalid
	}
	if source.redacted {
		return nil, outputguard.ErrSensitive
	}
	return s.Update(id, expected, source.Title, source.Markdown)
}

func (s *DocumentStore) appendRevision(id, revision int64, title, markdown string) (*ProgramDocument, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 255 || !validPolicyText(title, markdown) || strings.ContainsAny(title, "\r\n") {
		return nil, ErrPolicyInvalid
	}
	if outputguard.Redact(title) != title || outputguard.Redact(markdown) != markdown {
		return nil, outputguard.ErrSensitive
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
