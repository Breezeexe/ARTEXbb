package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/db"
)

func (s *Server) taskCredentialTaskID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "unexpected credential parameters")
		return 0, false
	}
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return 0, false
	}
	id, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 500, "task id is not numeric")
		return 0, false
	}
	return id, true
}

func (s *Server) listTaskCredentials(w http.ResponseWriter, r *http.Request) {
	id, ok := s.taskCredentialTaskID(w, r)
	if !ok {
		return
	}
	list, err := s.m.PG().TaskCredentialRefs(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "credential references unavailable")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) addTaskCredential(w http.ResponseWriter, r *http.Request) {
	id, ok := s.taskCredentialTaskID(w, r)
	if !ok {
		return
	}
	var req taskCredentialReq
	if err := decodePolicyObject(w, r, map[string]any{
		"domain": &req.Domain, "username": &req.Username, "password": &req.Password, "note": &req.Note,
	}); err != nil {
		writeErr(w, 400, "invalid credential request")
		return
	}
	if isMaskedSecret(req.Password) {
		writeErr(w, 400, "password is a masked placeholder; enter the real password")
		return
	}
	c, err := s.m.PG().UpsertTaskCredential(id, db.TaskCredentialInput{
		Domain: req.Domain, Username: req.Username, Password: req.Password,
		Source: "user", Note: req.Note,
	})
	if errors.Is(err, db.ErrTaskCredentialInvalid) {
		writeErr(w, 400, "credential domain and username are required")
		return
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "credential could not be saved")
		return
	}
	s.resetTaskFrontierGate(strconv.FormatInt(id, 10))
	if task, ok := s.m.Task(r.PathValue("id")); ok {
		task.Notify()
	}
	writeJSON(w, 201, c.Reference())
}

func (s *Server) deleteTaskCredential(w http.ResponseWriter, r *http.Request) {
	id, ok := s.taskCredentialTaskID(w, r)
	if !ok {
		return
	}
	cid, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err != nil || cid <= 0 {
		writeErr(w, 400, "invalid credential id")
		return
	}
	if err := s.m.PG().DeleteTaskCredential(id, cid); err != nil {
		if errors.Is(err, db.ErrTaskCredentialNotFound) {
			writeErr(w, 404, "credential not found")
		} else {
			writeErr(w, http.StatusServiceUnavailable, "credential could not be removed")
		}
		return
	}
	s.resetTaskFrontierGate(strconv.FormatInt(id, 10))
	if task, ok := s.m.Task(r.PathValue("id")); ok {
		task.Notify()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
