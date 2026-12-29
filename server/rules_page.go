package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/rulereview"
	"github.com/Autumn-27/artex/server/perm"
)

func (s *Server) reviewRulesPage(ctx context.Context, page string) (agent.RulesReview, error) {
	provider, _, ok := s.globalProvider()
	if !ok {
		return agent.RulesReview{}, agent.ErrRulesAgent
	}
	// This is a document, not a task traffic recording. Do not silently
	// switch to a direct connection when a deployment requires a proxy.
	if s.m.GlobalProxy() != "" {
		return agent.RulesReview{}, agent.ErrRulesAccess
	}
	return agent.ReviewRulesPage(ctx, page, s.m.interceptor, func(ctx context.Context, system, user string, limit int) (string, error) {
		return streamCollectText(ctx, provider, system, user, limit)
	})
}

type rulesPageReader func(context.Context, string) (agent.RulesReview, error)

func (s *Server) registerRulesPageRoutes(mux *apiMux, read rulesPageReader) {
	s.handle(mux, "POST "+programCollectionPath+"/rules-review", perm.Authenticated, s.rulesPageHandler(read, false))
	s.handle(mux, "POST "+policyCollectionPath+"/rules-review", perm.Authenticated, s.rulesPageHandler(read, true))
}

func (s *Server) rulesPageHandler(read rulesPageReader, existing bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.programOperator(w, r)
		if !ok {
			return
		}
		var page db.PolicyText
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		inputErr := decodePolicyObject(w, r, map[string]any{"url": &page})
		companyID, valid := pathInt(r, "companyID")
		if inputErr == nil && (r.URL.RawQuery != "" || strings.TrimSpace(string(page)) == "" || existing && (!valid || companyID <= 0)) {
			inputErr = db.ErrPolicyInvalid
		}
		base, err := s.rulesReviewHead(r.Context(), p, companyID, inputErr)
		if err != nil {
			writeCompanyPolicyError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		doc, readErr := read(ctx, string(page))
		if readErr != nil || ctx.Err() != nil {
			writeRulesPageError(w, readErr)
			return
		}
		if latest, err := s.rulesReviewHead(ctx, p, companyID, nil); err != nil {
			writeCompanyPolicyError(w, err)
			return
		} else if latest != base {
			writeCompanyPolicyError(w, db.ErrPolicyConflict)
			return
		}
		review := rulereview.Review{
			CompanyID: companyID, BaseID: base, SourceHash: fmt.Sprintf("%x", sha256.Sum256([]byte(doc.SourceDocument))),
			Items: doc.Items,
		}
		if !review.ValidItems(doc.SourceDocument) {
			writeRulesPageError(w, agent.ErrRulesAgent)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Source string `json:"source_document"`
			rulereview.Proposal
		}{doc.SourceDocument, rulereview.Proposal{Review: review, Issues: review.Issues(doc.SourceDocument)}})
	}
}

func writeRulesPageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agent.ErrRulesURL):
		writeErr(w, 400, "Invalid rules page URL")
	case errors.Is(err, agent.ErrRulesAccess):
		writeErr(w, 403, "Reading this page is not permitted")
	case errors.Is(err, agent.ErrRulesLogin):
		writeErr(w, 424, "The rules page requires sign-in")
	case errors.Is(err, agent.ErrRulesNotFound):
		writeErr(w, 422, "No rules found on this page")
	case errors.Is(err, agent.ErrRulesPage):
		writeErr(w, 502, "The rules page is unavailable")
	default:
		writeErr(w, 503, "The rules agent is unavailable")
	}
}
