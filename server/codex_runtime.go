package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/internal/codexaccount"
)

func retiredLLM(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeErr(w, http.StatusGone, "AI connections use only Codex through a ChatGPT account")
}

// Authorization for background roles is installation-local, not a captured
// browser request or an upstream account inherited from the panel environment.
func (s *Server) codexOperator(owner int64) func() (int64, error) {
	return func() (int64, error) {
		if s.workspace == nil || s.m == nil || s.m.pg == nil {
			return 0, codexaccount.ErrUnavailable
		}
		sole, err := s.m.pg.IsSoleActiveUser(owner)
		if err != nil || !sole {
			return 0, codexaccount.ErrUnavailable
		}
		return owner, nil
	}
}

func (s *Server) disableCodexRuntime() {
	if s.m != nil && s.m.pg != nil {
		_ = s.m.pg.SetSetting("codex_account_active_revision", "")
	}
	s.cfgMu.Lock()
	s.chatAgent = nil
	s.llmDirect = nil
	s.llmProv = nil
	s.llmOn = false
	s.llmCfg = agent.Config{}
	s.cfgMu.Unlock()
	s.resetProfileAgents(true)
	s.invalidateTaskAgents()
}

// Called after an official account transition. Persisted configuration contains
// only model/program metadata; every new provider is bound to the current login.
func (s *Server) syncCodexRuntime(status *codexaccount.Status, owner int64, chosen *codexaccount.Selection) error {
	if status.State != "connected" {
		s.disableCodexRuntime()
		return nil
	}
	if s.m == nil || s.m.pg == nil {
		return nil
	}
	selection := chosen
	if selection == nil {
		raw, ok, err := s.m.pg.GetSetting("codex_account_selection")
		if err != nil {
			s.disableCodexRuntime()
			return codexaccount.ErrUnavailable
		}
		if ok {
			var saved struct {
				Owner int64 `json:"owner"`
				codexaccount.Selection
			}
			if json.Unmarshal([]byte(raw), &saved) == nil && saved.Owner == owner {
				selection = &saved.Selection
			}
		}
	}
	if selection == nil {
		s.disableCodexRuntime()
		return nil
	}
	provider, err := s.workspace.codex.Provider(s.codexOperator(owner), status.Revision, selection.Model, selection.Program)
	if err != nil {
		s.disableCodexRuntime()
		return codexaccount.ErrUnavailable
	}
	cfg := agent.Config{Format: agent.FormatCodex, AccountProvider: provider, Model: selection.Model, Stream: true, Retry: agent.RetryConfig{ConnectAttempts: -1, EmptyAttempts: -1, StreamAttempts: -1}}
	s.cfgMu.Lock()
	unchanged := s.workspace.revision == status.Revision && s.workspace.selection == *selection && s.llmOn
	s.cfgMu.Unlock()
	if !unchanged {
		if err := s.applyLLM(cfg); err != nil {
			s.disableCodexRuntime()
			return codexaccount.ErrUnavailable
		}
	}
	if chosen != nil {
		raw, _ := json.Marshal(struct {
			Owner int64 `json:"owner"`
			codexaccount.Selection
		}{owner, *selection})
		if err := s.m.pg.SetSetting("codex_account_selection", string(raw)); err != nil {
			s.disableCodexRuntime()
			return errors.New("Codex selection could not be saved")
		}
	}
	s.cfgMu.Lock()
	s.workspace.selection = *selection
	s.workspace.revision = status.Revision
	s.cfgMu.Unlock()
	if err := s.m.pg.SetSetting("codex_account_active_revision", status.Revision+":"+selection.Model+":"+selection.Program); err != nil {
		s.disableCodexRuntime()
		return codexaccount.ErrUnavailable
	}
	status.Selection = selection
	return nil
}
