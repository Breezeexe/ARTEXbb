package server

import (
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/server/perm"
	"github.com/google/uuid"
)

const (
	reportCatalogPath = "/api/reports"
	reportCatalogList = "GET " + reportCatalogPath
	reportCollection  = "/api/companies/{companyID}/reports"
	reportResource    = reportCollection + "/{reportID}"
	reportList        = "GET " + reportCollection
	reportCreate      = "POST " + reportCollection
	reportRead        = "GET " + reportResource
	reportSave        = "PUT " + reportResource
	reportReady       = "POST " + reportResource + "/ready"
)

func (s *Server) registerProgramReportRoutes(mux *apiMux) {
	s.handle(mux, "GET "+reportTemplatesPath, perm.Authenticated, s.reportTemplates)
	s.handle(mux, "PUT "+reportTemplatesPath, perm.Authenticated, s.reportTemplates)
	s.handle(mux, reportCatalogList, perm.Authenticated, s.listReportCatalog)
	for _, pattern := range []string{reportList, reportCreate, reportRead, reportSave, reportReady} {
		s.handle(mux, pattern, perm.Authenticated, s.programReport)
	}
}

func (s *Server) listReportCatalog(w http.ResponseWriter, r *http.Request) {
	p, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	if r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "Invalid report request")
		return
	}
	catalog, err := s.m.pg.ListReportCatalog(r.Context(), p.UserID, p.SessionID)
	if err != nil {
		writeCompanyPolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, catalog)
}

func (s *Server) programReport(w http.ResponseWriter, r *http.Request) {
	p, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	companyID, validOwner := pathInt(r, "companyID")
	id, validID := pathInt(r, "reportID")
	if !validOwner || companyID <= 0 || r.URL.RawQuery != "" ||
		(r.Pattern != reportList && r.Pattern != reportCreate && (!validID || id <= 0)) {
		writeErr(w, http.StatusBadRequest, "Invalid report request")
		return
	}

	// Read and strictly decode the body before taking the session locks.
	var markdown *db.PolicyText
	var createKey *uuid.UUID
	var expected int64
	var inputErr error
	writesText := r.Pattern == reportCreate || r.Pattern == reportSave
	requiresRevision := r.Pattern == reportSave || r.Pattern == reportReady
	if writesText || requiresRevision {
		// Editing accepts no status, and a decision can never supply text.
		fields := make(map[string]any)
		if writesText {
			fields["markdown"] = &markdown
		}
		if requiresRevision {
			fields["expected_revision"] = &expected
		}
		inputErr = decodePolicyObject(w, r, fields)
		if keys := r.Header.Values("Idempotency-Key"); inputErr == nil && len(keys) > 0 {
			key, err := uuid.Parse(keys[0])
			if r.Pattern != reportCreate || len(keys) != 1 || err != nil || key == uuid.Nil {
				inputErr = db.ErrPolicyInvalid
			} else {
				createKey = &key
			}
		}
		if inputErr == nil && ((writesText && markdown == nil) || (requiresRevision && expected <= 0)) {
			inputErr = db.ErrPolicyInvalid
		}
	}
	code := http.StatusOK
	var result any
	err := s.m.pg.WithReportOperator(r.Context(), p.UserID, p.SessionID, companyID, func(store *db.ReportStore) error {
		if inputErr != nil {
			return inputErr
		}
		var err error
		switch r.Pattern {
		case reportList:
			result, err = store.List()
		case reportCreate:
			code = http.StatusCreated
			result, err = store.CreateDraft(string(*markdown), createKey)
		case reportRead:
			result, err = store.Get(id)
		case reportSave:
			result, err = store.Save(id, expected, string(*markdown))
		case reportReady:
			result, err = store.MarkReady(id, expected)
		default:
			return db.ErrPolicyInvalid
		}
		return err
	})
	switch {
	case errors.Is(err, db.ErrPolicyInvalid):
		writeErr(w, http.StatusBadRequest, "Invalid report request")
	case errors.Is(err, db.ErrReportNotFound):
		writeErr(w, http.StatusNotFound, "Report or program not found")
	case errors.Is(err, db.ErrReportConflict):
		writeErr(w, http.StatusConflict, "Report changed; reopen before continuing")
	case err != nil:
		writeCompanyPolicyError(w, err)
	default:
		writeJSON(w, code, result)
	}
}
