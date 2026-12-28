package server

import (
	"crypto/rand"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// localWorkspace is a direct, single-machine transport. A published Compose
// port has ONE expected TCP peer (the bridge gateway), not the whole subnet.
type localWorkspace struct {
	peer netip.Addr
}

// WithLocalWorkspace replaces password authentication, not authorization.
// The signing key is private to this process: neither old installation tokens
// nor sessions from another deployment can become local operator sessions.
func WithLocalWorkspace(peer netip.Addr) Option {
	return func(s *Server) {
		s.workspace = &localWorkspace{peer: peer}
		s.jwtKey = make([]byte, 32)
		rand.Read(s.jwtKey)
	}
}

func (ws *localWorkspace) direct(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !ws.peer.IsPrivate() || peer.Addr().Unmap() != ws.peer {
		return false
	}
	if r.Host != "127.0.0.1:8787" && r.Host != "localhost:8787" {
		return false
	}
	for name := range r.Header {
		if name == "Forwarded" || name == "X-Real-Ip" || strings.HasPrefix(name, "X-Forwarded-") {
			return false
		}
	}
	if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) > 0 && (len(sites) != 1 || sites[0] != "same-origin") {
		return false
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	origins := r.Header.Values("Origin")
	return len(origins) == 0 || (len(origins) == 1 && origins[0] == scheme+r.Host)
}

func (s *Server) authWorkspace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// The transport gate already verified the actual peer, Host and origin.
	// Require a same-origin browser POST, never a navigation or a simple form.
	if r.Header.Get("Origin") == "" || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" {
		writeErr(w, http.StatusForbidden, "Forbidden")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	user, err := pg.SoleActiveOperator(r.Context())
	if errors.Is(err, db.ErrNotSoleActiveUser) {
		writeErr(w, http.StatusForbidden, "Forbidden")
		return
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errDataSourceUnavailable)
		return
	}
	token, err := s.issueSession(r, user, 0)
	if err != nil {
		issueSessionFailed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// Password and workspace sessions are issued under different keys, by
// mutually exclusive routes. Legacy tokens never qualify for policy access.
func (s *Server) operatorMethod() AuthMethod {
	if s.workspace != nil {
		return AuthLocalWorkspace
	}
	return AuthPassword
}
