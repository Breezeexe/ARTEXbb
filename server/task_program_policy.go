package server

import (
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/server/perm"
)

func (s *Server) registerTaskProgramPolicyRoutes(mux *apiMux) {
	s.handle(mux, "GET /api/tasks/{id}/program-policy", perm.Authenticated, s.taskProgramPolicy)
	s.handle(mux, "GET "+policyVersionPath+"/execution-scope", perm.Authenticated, s.programExecutionScope)
}

func (s *Server) taskProgramPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid task id")
		return
	}
	p, err := s.m.pg.TaskProgramPolicy(r.Context(), id)
	if err != nil {
		writeScopePolicyError(w, err)
		return
	}
	writeJSON(w, 200, p)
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
