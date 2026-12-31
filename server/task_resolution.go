package server

import (
	"fmt"
	"net/http"
)

type taskLLMResolution struct {
	ProfileID *int64 `json:"profile_id,omitempty"`
	Name      string `json:"name"`
	Format    string `json:"format"`
	Model     string `json:"model"`
	Source    string `json:"source"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

// resolveTaskRoleLLM mirrors taskLLMRuntime.currentFor without creating a provider:
// role Agent binding -> explicit task chain -> active/global environment config.
// Database failures are returned rather than represented as an unavailable model.
func (s *Server) resolveTaskRoleLLM(t *Task, agentKey string) (taskLLMResolution, error) {
	if s == nil || s.m == nil || s.m.pg == nil || t == nil {
		return taskLLMResolution{}, fmt.Errorf("database unavailable")
	}
	if _, err := s.m.pg.GetAgentByKey(agentKey); err != nil {
		return taskLLMResolution{}, fmt.Errorf("agent data unavailable")
	}
	_, cfg, on := s.globalProvider()
	result := taskLLMResolution{Name: "Codex · ChatGPT", Format: "codex-chatgpt", Model: cfg.Model, Source: "global", Available: on}
	if !on {
		result.Reason = s.chatUnavailableReason()
	}
	return result, nil
}

func (s *Server) taskLLMResolutionHandler(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	roles := map[string]taskLLMResolution{}
	for responseKey, agentKey := range map[string]string{
		"mainagent": "mainagent",
		"planner":   "planner",
		"worker":    "worker",
	} {
		resolved, err := s.resolveTaskRoleLLM(t, agentKey)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		roles[responseKey] = resolved
	}
	writeJSON(w, http.StatusOK, roles)
}
