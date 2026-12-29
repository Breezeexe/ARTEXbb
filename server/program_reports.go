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
	reportRead        = "GET " + reportResource
	reportSave        = "PUT " + reportResource
	reportReady       = "POST " + reportResource + "/ready"
	reportRevisions   = reportResource + "/revisions"
	reportRevision    = reportRevisions + "/{revisionID}"
	reportHistoryList = "GET " + reportRevisions
	reportHistoryRead = "GET " + reportRevision
	reportRestore     = "POST " + reportRevision + "/restore"

	reportProposalAccept = "POST " + reportResource + "/proposal/accept"
	reportProposalReject = "POST " + reportResource + "/proposal/reject"
)

func (s *Server) registerProgramReportRoutes(mux *apiMux) {
	s.handle(mux, "GET "+reportTemplatesPath, perm.Authenticated, s.reportTemplates)
	s.handle(mux, "PUT "+reportTemplatesPath, perm.Authenticated, s.reportTemplates)
	s.handle(mux, reportCatalogList, perm.Authenticated, s.listReportCatalog)
	for _, pattern := range []string{
		reportList, reportRead, reportSave, reportReady, reportHistoryList, reportHistoryRead, reportRestore,
		reportProposalAccept, reportProposalReject,
	} {
		s.handle(mux, pattern, perm.Authenticated, s.programReport)
	}
	for _, pattern := range []string{reportDownload, reportAttachmentList, reportAttachmentUpload, reportAttachmentDownload} {
		s.handle(mux, pattern, perm.Authenticated, s.reportFile)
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
	revisionID, validRevision := pathInt(r, "revisionID")
	needsRevision := r.Pattern == reportHistoryRead || r.Pattern == reportRestore
	if !validOwner || companyID <= 0 || r.URL.RawQuery != "" ||
		(needsRevision && (!validRevision || revisionID <= 0)) ||
		(r.Pattern != reportList && (!validID || id <= 0)) {
		writeErr(w, http.StatusBadRequest, "Invalid report request")
		return
	}

	// Read and strictly decode the body before taking the session locks.
	var markdown *db.PolicyText
	var proposalID uuid.UUID
	var expected int64
	var inputErr error
	deciding := r.Pattern == reportProposalAccept || r.Pattern == reportProposalReject
	if r.Pattern == reportSave || r.Pattern == reportReady || r.Pattern == reportRestore || deciding {
		// Editing accepts no status, and a decision can never supply text.
		fields := map[string]any{"expected_revision": &expected}
		if r.Pattern == reportSave {
			fields["markdown"] = &markdown
		} else if deciding {
			fields["proposal_id"] = &proposalID
		}
		inputErr = decodePolicyObject(w, r, fields)
		if inputErr == nil && (expected <= 0 || (r.Pattern == reportSave && markdown == nil) ||
			(deciding && proposalID == uuid.Nil) || len(r.Header.Values("Idempotency-Key")) > 0) {
			inputErr = db.ErrPolicyInvalid
		}
	}
	var result any
	err := s.m.pg.WithReportOperator(r.Context(), p.UserID, p.SessionID, companyID, func(store *db.ReportStore) error {
		if inputErr != nil {
			return inputErr
		}
		var err error
		switch r.Pattern {
		case reportList:
			result, err = store.List()
		case reportRead:
			result, err = store.Get(id)
		case reportHistoryList:
			result, err = store.ListRevisions(id)
		case reportHistoryRead:
			result, err = store.GetRevision(id, revisionID)
		case reportRestore:
			result, err = store.RestoreRevision(id, revisionID, expected)
		case reportSave:
			result, err = store.Save(id, expected, string(*markdown))
		case reportReady:
			result, err = store.MarkReady(id, expected)
		case reportProposalAccept, reportProposalReject:
			result, err = store.DecideProposal(id, expected, proposalID.String(), r.Pattern == reportProposalAccept)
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
		writeErr(w, http.StatusBadRequest, "Invalid report request")
	case errors.Is(err, db.ErrReportNotFound):
		writeErr(w, http.StatusNotFound, "Report or program not found")
	case errors.Is(err, db.ErrReportConflict):
		writeErr(w, http.StatusConflict, "Report changed; reopen before continuing")
	case err != nil:
		writeCompanyPolicyError(w, err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}
