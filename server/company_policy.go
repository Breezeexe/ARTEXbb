package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/rulereview"
	"github.com/Autumn-27/artex/server/perm"
)

type companyPolicyOperation uint8

const (
	policyCreate companyPolicyOperation = iota
	policyParse
	policyList
	policyAccessHistory
	policyGet
	policyApprove
	policyRevoke
	programCreate
	policyPreview
)

const (
	programCollectionPath = "/api/programs"
	policyCollectionPath  = "/api/companies/{companyID}/policy-versions"
	policyVersionPath     = policyCollectionPath + "/{policyID}"
)

var companyPolicyRoutes = [...]struct {
	pattern string
	op      companyPolicyOperation
}{
	{"POST " + programCollectionPath, programCreate},
	{"POST " + policyCollectionPath, policyCreate},
	{"POST " + policyCollectionPath + "/preview", policyPreview},
	{"POST " + policyCollectionPath + "/parse", policyParse},
	{"GET " + policyCollectionPath, policyList},
	{"GET " + policyCollectionPath + "/access-history", policyAccessHistory},
	{"GET " + policyVersionPath, policyGet},
	{"POST " + policyVersionPath + "/approve", policyApprove},
	{"POST " + policyVersionPath + "/revoke", policyRevoke},
}

func (s *Server) registerCompanyPolicyRoutes(mux *apiMux) {
	s.registerRulesPageRoutes(mux, s.reviewRulesPage)
	s.registerTaskProgramPolicyRoutes(mux)
	for _, route := range companyPolicyRoutes {
		s.handle(mux, route.pattern, perm.Authenticated, s.companyPolicyHandler(route.op))
	}
}

// Mark operator data before authentication, including its 401/503 errors.
func programDataNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tasks" || strings.HasPrefix(r.URL.Path, "/api/tasks/") || (r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/companies/")) ||
			r.URL.Path == knowledgePath || strings.HasPrefix(r.URL.Path, knowledgePath+"/") ||
			r.URL.Path == reportCatalogPath || r.URL.Path == programCollectionPath || strings.HasPrefix(r.URL.Path, programCollectionPath+"/") {
			w.Header().Set("Cache-Control", "no-store")
		} else if strings.HasPrefix(r.URL.Path, "/api/companies/") {
			// ServeMux unescapes each path segment separately. Split the
			// escaped path so encoded slashes in an ID cannot move segments.
			parts := strings.SplitN(r.URL.EscapedPath(), "/", 6)
			if len(parts) >= 5 {
				companies, _ := url.PathUnescape(parts[2])
				namespace, _ := url.PathUnescape(parts[4])
				if companies == "companies" && (namespace == "policy-versions" || namespace == "reports" || namespace == "report-templates") {
					w.Header().Set("Cache-Control", "no-store")
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) programOperator(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	p, ok := requestPrincipal(r)
	switch {
	case !ok:
		writeErr(w, http.StatusUnauthorized, "Unauthorized")
	case p.Method != s.operatorMethod() || p.SessionID == "" || p.UserID <= 0:
		writeErr(w, http.StatusForbidden, "Forbidden")
	case s.m == nil || s.m.pg == nil:
		writeErr(w, http.StatusServiceUnavailable, errDataSourceUnavailable)
	default:
		return p, true
	}
	return Principal{}, false
}

// rulesReviewHead is read-only. Check the operator and revision on both
// sides of a page review without holding locks while the agent is working.
// A new program has no ID or revision yet.
func (s *Server) rulesReviewHead(ctx context.Context, p Principal, companyID int64, inputErr error) (int64, error) {
	var head int64
	err := s.m.pg.WithPolicyOperator(ctx, p.UserID, p.SessionID, func(store *db.PolicyStore) error {
		if inputErr != nil || companyID == 0 {
			return inputErr
		}
		var err error
		head, err = store.LockPolicyHead(companyID)
		return err
	})
	return head, err
}

func (s *Server) companyPolicyHandler(op companyPolicyOperation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.programOperator(w, r)
		if !ok {
			return
		}

		// Read before taking database locks, then only act on the parsed
		// request (including returning validation errors) after authorization.
		var programName, programSource db.PolicyText
		var document []byte
		var draft policyDraftRequest
		var decision policyDecisionRequest
		var before int64
		var inputErr error
		switch {
		case op == policyAccessHistory && r.URL.RawQuery != "":
			value, ok := strings.CutPrefix(r.URL.RawQuery, "before=")
			var err error
			before, err = strconv.ParseInt(value, 10, 64)
			if !ok || err != nil || before <= 0 || value != strconv.FormatInt(before, 10) {
				inputErr = db.ErrPolicyInvalid
			}
		case r.URL.RawQuery != "":
			inputErr = db.ErrPolicyInvalid
		case op == programCreate:
			inputErr = decodePolicyObject(w, r, map[string]any{
				"name": &programName, "source_document": &programSource,
				"normalized_policy": &draft.NormalizedPolicy,
			})
		case op == policyParse:
			inputErr = decodePolicyObject(w, r, map[string]any{"source_document": &programSource})
		case op == policyCreate:
			inputErr = draft.decode(w, r)
		case op == policyPreview:
			document, inputErr = io.ReadAll(http.MaxBytesReader(w, r.Body, maxCompanyMutationBodyBytes))
		case op == policyApprove || op == policyRevoke:
			inputErr = decision.decode(w, r)
		}

		code := http.StatusOK
		var baseID int64
		var result any
		companyID, validCompany := pathInt(r, "companyID")
		err := s.m.pg.WithPolicyOperator(r.Context(), p.UserID, p.SessionID, func(store *db.PolicyStore) error {
			if inputErr != nil {
				return inputErr
			}
			if op == programCreate {
				v, err := store.CreateProgramDraft(string(programName), string(programSource), draft.NormalizedPolicy, p.UserID)
				if err != nil {
					return err
				}
				code, result = http.StatusCreated, policyMetadataFor(v)
				return nil
			}
			if !validCompany || companyID <= 0 {
				return db.ErrPolicyInvalid
			}
			switch op {
			case policyPreview:
				return store.LockCompany(companyID)
			case policyCreate:
				if err := store.LockCompany(companyID); err != nil {
					return err
				}
				v, err := store.CreatePolicyDraft(companyID, db.PolicyDraft{
					VersionLabel: draft.VersionLabel, SourceType: draft.SourceType, SourceURL: draft.SourceURL,
					SourceDocument: draft.SourceDocument, NormalizedPolicy: draft.NormalizedPolicy,
					Ambiguities: draft.Ambiguities, CreatedBy: fmt.Sprintf("user:%d", p.UserID),
				})
				if err != nil {
					return err
				}
				code, result = http.StatusCreated, policyMetadataFor(v)
			case policyParse:
				var err error
				baseID, err = store.LockPolicyHead(companyID)
				return err
			case policyAccessHistory:
				var err error
				result, err = store.ProgramAccessHistory(companyID, before)
				return err
			case policyList:
				versions, err := store.ListPolicyVersions(companyID)
				if err != nil {
					return err
				}
				list := make([]policyMetadata, 0, len(versions))
				for i := range versions {
					list = append(list, policyMetadataFor(&versions[i]))
				}
				result = list
			default:
				policyID, ok := pathInt(r, "policyID")
				if !ok || policyID <= 0 {
					return db.ErrPolicyInvalid
				}
				version, err := store.GetPolicyVersion(companyID, policyID)
				if err != nil {
					return err
				}
				if op == policyGet {
					result = policyDetail{policyMetadataFor(version), version.SourceDocument,
						version.NormalizedPolicy, version.Ambiguities, version.RequiresRuleReview()}
					return nil
				}
				ref := db.ProgramPolicyRef{
					Version: db.ProgramContractVersion, CompanyID: companyID,
					PolicyVersionID: policyID, Status: decision.ExpectedStatus,
				}
				if err := ref.Validate(); err != nil {
					return db.ErrPolicyInvalid
				}
				switch op {
				case policyApprove:
					err = store.ApprovePolicyVersion(ref, decision.Reason)
				case policyRevoke:
					err = store.RevokePolicyVersion(ref, decision.Reason)
				}
				if err != nil {
					return err
				}
				version, err = store.GetPolicyVersion(companyID, policyID)
				if err != nil {
					return err
				}
				result = policyMetadataFor(version)
			}
			return nil
		})
		if err != nil {
			writeCompanyPolicyError(w, err)
			return
		}
		if op == policyPreview {
			// Only process the caller's own bytes, outside the operator locks.
			writePolicyPreview(w, r, companyID, document)
			return
		}
		if op == policyParse {
			proposal, ok := rulereview.Propose(companyID, baseID, string(programSource))
			if !ok {
				writeCompanyPolicyError(w, db.ErrPolicyInvalid)
				return
			}
			result = proposal
		}
		writeJSON(w, code, result)
	}
}

func writeCompanyPolicyError(w http.ResponseWriter, err error) {
	var limit *http.MaxBytesError
	switch {
	case errors.Is(err, db.ErrNotSoleActiveUser):
		writeErr(w, http.StatusForbidden, "Forbidden")
	case errors.Is(err, db.ErrPolicySession):
		writeAuthError(w, errInvalidSession)
	case errors.As(err, &limit):
		writeErr(w, http.StatusRequestEntityTooLarge, "Request body too large")
	case errors.Is(err, db.ErrPolicyInvalid):
		writeErr(w, http.StatusBadRequest, "Invalid policy request")
	case errors.Is(err, db.ErrPolicyNotFound):
		writeErr(w, http.StatusNotFound, "Policy not found")
	case errors.Is(err, db.ErrCompanyNameConflict):
		writeErr(w, http.StatusConflict, "Program name already exists")
	case errors.Is(err, db.ErrPolicyConflict):
		writeErr(w, http.StatusConflict, "Policy transition conflicts with expected state")
	case errors.Is(err, db.ErrPolicyIntegrity):
		writeErr(w, http.StatusInternalServerError, "Policy integrity check failed")
	default:
		writeErr(w, http.StatusServiceUnavailable, errDataSourceUnavailable)
	}
}

// Keep operator transaction entry points in this policy authorization module.
func (s *Server) checkProgramOperator(ctx context.Context, actor Principal) error {
	return s.m.pg.WithPolicyOperator(ctx, actor.UserID, actor.SessionID, func(_ *db.PolicyStore) error { return nil })
}

func (s *Server) programExecutionScope(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	company, e1 := strconv.ParseInt(r.PathValue("companyID"), 10, 64)
	version, e2 := strconv.ParseInt(r.PathValue("policyID"), 10, 64)
	if e1 != nil || e2 != nil || company <= 0 || version <= 0 {
		writeErr(w, 400, "invalid policy reference")
		return
	}
	var p *db.TaskProgramPolicy
	err := s.m.pg.WithPolicyOperator(r.Context(), actor.UserID, actor.SessionID, func(_ *db.PolicyStore) error {
		var err error
		p, err = s.m.pg.ProgramPolicyScope(r.Context(), company, version)
		return err
	})
	if err != nil {
		writeScopePolicyError(w, err)
		return
	}
	writeJSON(w, 200, p)
}
