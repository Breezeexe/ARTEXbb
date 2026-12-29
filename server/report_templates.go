package server

import (
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/db"
)

const reportTemplatesPath = "/api/companies/{companyID}/report-templates"

func (s *Server) reportTemplates(w http.ResponseWriter, r *http.Request) {
	p, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	companyID, ok := pathInt(r, "companyID")
	if !ok || companyID <= 0 || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "Invalid template request")
		return
	}

	var expected *int64
	var selected, custom *db.PolicyText
	var inputErr error
	if r.Method == http.MethodPut {
		inputErr = decodePolicyObject(w, r, map[string]any{
			"expected_revision": &expected, "selected": &selected, "custom": &custom,
		})
		if inputErr == nil && (expected == nil || selected == nil || custom == nil) {
			inputErr = db.ErrPolicyInvalid
		}
	}
	var result db.ReportTemplates
	err := s.m.pg.WithReportOperator(r.Context(), p.UserID, p.SessionID, companyID, func(store *db.ReportStore) error {
		if inputErr != nil {
			return inputErr
		}
		var err error
		if r.Method == http.MethodPut {
			result, err = store.SaveTemplates(*expected, string(*selected), string(*custom))
		} else {
			result, err = store.Templates()
		}
		return err
	})
	if rejectSensitiveContent(w, r, companyID, err) {
		return
	}
	switch {
	case errors.Is(err, db.ErrPolicyInvalid):
		writeErr(w, http.StatusBadRequest, "Invalid template request")
	case errors.Is(err, db.ErrReportConflict):
		writeErr(w, http.StatusConflict, "Template settings changed; reopen before continuing")
	case errors.Is(err, db.ErrReportNotFound):
		writeErr(w, http.StatusNotFound, "Program not found")
	case err != nil:
		writeCompanyPolicyError(w, err)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}
