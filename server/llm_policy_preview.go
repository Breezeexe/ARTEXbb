package server

import "net/http"

func (s *Server) previewLLMPolicy(w http.ResponseWriter, r *http.Request) { retiredLLM(w, r) }
