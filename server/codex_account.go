package server

import (
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/internal/codexaccount"
	"github.com/Autumn-27/artex/server/perm"
)

func (s *Server) registerCodexRoutes(mux *apiMux) {
	s.handle(mux, "GET /api/codex/account", perm.Authenticated, s.codexAccount("account"))
	s.handle(mux, "POST /api/codex/selection", perm.Authenticated, s.codexAccount("selection"))
	s.handle(mux, "POST /api/codex/login", perm.Authenticated, s.codexAccount("login"))
	s.handle(mux, "POST /api/codex/cancel", perm.Authenticated, s.codexAccount("cancel"))
	s.handle(mux, "POST /api/codex/cancel-test", perm.Authenticated, s.codexAccount("cancel-test"))
	s.handle(mux, "POST /api/codex/logout", perm.Authenticated, s.codexAccount("logout"))
	s.handle(mux, "POST /api/codex/academy", perm.Authenticated, s.codexAccount("academy"))
	s.handle(mux, "POST /api/codex/test", perm.Authenticated, s.codexAccount("test"))
}

func (s *Server) codexAccount(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		p, ok := requestPrincipal(r)
		if !ok || p.Method != AuthLocalWorkspace || p.SessionID == "" || p.UserID <= 0 || s.workspace == nil {
			writeErr(w, 403, "Forbidden")
			return
		}
		if r.URL.RawQuery != "" {
			writeErr(w, 400, "Unexpected query")
			return
		}
		var revision, mode, model, runID string
		var approved bool
		if action != "account" {
			if !workspaceBrowserPost(r) {
				writeErr(w, 403, "Forbidden")
				return
			}
			fields := map[string]any{}
			if action != "login" {
				fields["revision"] = &revision
			}
			if action == "test" || action == "academy" || action == "selection" {
				fields["mode"] = &mode
				fields["model"] = &model
				if action == "academy" {
					fields["authorize"] = &approved
				}
			}
			if action == "test" || action == "academy" || action == "cancel-test" {
				fields["run_id"] = &runID
			}
			r.Body = http.MaxBytesReader(w, r.Body, 512)
			if decodePolicyObject(w, r, fields) != nil || action != "login" && revision == "" || len(runID) > 80 || action == "cancel-test" && runID == "" ||
				(action == "test" || action == "academy" || action == "selection") && (len(model) > 160 || mode != "standard" && mode != "daybreak" && mode != "daybreakBlue" && mode != "daybreakRed") ||
				action == "academy" && (!approved || model != codexaccount.AcademyModel || mode != "daybreakBlue") {
				writeErr(w, 400, "Invalid Codex request")
				return
			}
		}

		// Use a fresh session lookup (including the sole-operator check)
		// after reading the body and acquiring the connection, not before.
		authorize := func() (int64, error) {
			current, err := s.authenticate(r)
			if err != nil {
				return 0, err
			}
			if current.UserID != p.UserID || current.SessionID != p.SessionID || current.Method != AuthLocalWorkspace {
				return 0, errInvalidSession
			}
			return current.UserID, nil
		}
		selection := codexaccount.TestSelection{Model: model, Program: mode, RunID: runID}
		if action == "academy" {
			selection.Academy = s.codexAcademyClient(r, authorize)
		}
		operation := action
		if action == "selection" {
			operation = "account"
		}
		controlHeld := action != "test" && action != "academy"
		if controlHeld {
			s.workspace.transition.Lock()
			defer s.workspace.transition.Unlock()
		}
		status, err := s.workspace.codex.Do(r.Context(), authorize, operation, revision, selection)
		if action == "selection" && err == nil && (status.Revision != revision || status.State != "connected") {
			err = codexaccount.ErrConflict
		}
		if err == nil {
			if !controlHeld {
				s.workspace.transition.Lock()
				defer s.workspace.transition.Unlock()
			}
			var chosen *codexaccount.Selection
			if action == "selection" {
				chosen = &codexaccount.Selection{Model: model, Program: mode}
			}
			if syncErr := s.syncCodexRuntime(&status, p.UserID, chosen); syncErr != nil && action == "selection" {
				err = codexaccount.ErrMode
			}
		}
		switch {
		case errors.Is(err, codexaccount.ErrMode):
			writeErr(w, 409, "Choose an explicit supported Codex model and access program")
		case errors.Is(err, codexaccount.ErrConflict):
			writeErr(w, 409, "Codex connection changed")
		case err != nil:
			writeAuthError(w, err)
		default:
			writeJSON(w, 200, status)
		}
	}
}
