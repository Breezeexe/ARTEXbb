package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/server/perm"
)

const (
	documentsRoute          = programCollectionPath + "/{companyID}/documents"
	documentRoute           = documentsRoute + "/{documentID}"
	downloadDocument        = "GET " + documentRoute + "/download"
	documentRevisionRoute   = documentRoute + "/revisions/{revision}"
	getDocumentRevision     = "GET " + documentRevisionRoute
	restoreDocumentRevision = "POST " + documentRevisionRoute + "/restore"
)

func (s *Server) registerProgramDocuments(mux *apiMux) {
	s.handle(mux, "POST "+documentsRoute, perm.Authenticated, s.programDocuments)
	s.handle(mux, "GET "+documentsRoute, perm.Authenticated, s.programDocuments)
	s.handle(mux, "GET "+documentRoute, perm.Authenticated, s.programDocuments)
	s.handle(mux, "PUT "+documentRoute, perm.Authenticated, s.programDocuments)
	s.handle(mux, downloadDocument, perm.Authenticated, s.programDocuments)
	s.handle(mux, getDocumentRevision, perm.Authenticated, s.programDocuments)
	s.handle(mux, restoreDocumentRevision, perm.Authenticated, s.programDocuments)
}

func (s *Server) programDocuments(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.Method != s.operatorMethod() || p.UserID <= 0 || p.SessionID == "" {
		writeErr(w, http.StatusForbidden, "Forbidden")
		return
	}
	if s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, errDataSourceUnavailable)
		return
	}

	// Decode before taking operator/session locks. The scope and source of
	// a restore come only from the route, not the request body.
	var title, markdown *db.PolicyText
	var expected int64
	var inputErr error
	switch r.Pattern {
	case restoreDocumentRevision:
		inputErr = decodePolicyObject(w, r, map[string]any{"expected_revision": &expected})
		if inputErr == nil && expected <= 0 {
			inputErr = db.ErrPolicyInvalid
		}
	case "POST " + documentsRoute, "PUT " + documentRoute:
		fields := map[string]any{"title": &title, "markdown": &markdown}
		if r.Method == http.MethodPut {
			fields["expected_revision"] = &expected
		}
		inputErr = decodePolicyObject(w, r, fields)
		if inputErr == nil && (title == nil || markdown == nil || (r.Method == http.MethodPut && expected <= 0)) {
			inputErr = db.ErrPolicyInvalid
		}
	}
	status := http.StatusOK
	var doc *db.ProgramDocument
	var list []db.DocumentSummary
	companyID, valid := pathInt(r, "companyID")
	if !valid {
		// ParseInt returns a saturated int64 on overflow, not an absent ID.
		companyID = 0
	}
	err := s.m.pg.WithDocumentOperator(r.Context(), p.UserID, p.SessionID, companyID, func(store *db.DocumentStore) error {
		if inputErr != nil {
			return inputErr
		}
		if r.URL.RawQuery != "" {
			return db.ErrPolicyInvalid
		}
		var err error
		switch r.Pattern {
		case "GET " + documentsRoute:
			list, err = store.List()
			return err
		case "POST " + documentsRoute:
			status = http.StatusCreated
			doc, err = store.Create(string(*title), string(*markdown))
			return err
		}
		id, ok := pathInt(r, "documentID")
		if !ok || id <= 0 {
			return db.ErrPolicyInvalid
		}
		switch r.Pattern {
		case getDocumentRevision, restoreDocumentRevision:
			revision, ok := pathInt(r, "revision")
			if !ok || revision <= 0 {
				return db.ErrPolicyInvalid
			}
			if r.Pattern == restoreDocumentRevision {
				doc, err = store.RestoreRevision(id, revision, expected)
			} else {
				doc, err = store.GetRevision(id, revision)
			}
		case "PUT " + documentRoute:
			doc, err = store.Update(id, expected, string(*title), string(*markdown))
		case "GET " + documentRoute, downloadDocument:
			doc, err = store.Get(id)
		default:
			return db.ErrPolicyInvalid
		}
		return err
	})
	if rejectSensitiveContent(w, r, companyID, err) {
		return
	}
	switch {
	case errors.Is(err, db.ErrPolicyInvalid):
		writeErr(w, http.StatusBadRequest, "Invalid document request")
	case errors.Is(err, db.ErrPolicyNotFound):
		writeErr(w, http.StatusNotFound, "Document not found")
	case errors.Is(err, db.ErrPolicyConflict):
		writeErr(w, http.StatusConflict, "Document has changed")
	case err != nil:
		writeCompanyPolicyError(w, err)
	case r.Pattern == downloadDocument:
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="document-%d.md"`, doc.ID))
		_, _ = io.WriteString(w, doc.Markdown)
	case list != nil:
		writeJSON(w, status, list)
	default:
		writeJSON(w, status, doc)
	}
}
