package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/codexaccount"
)

// localWorkspace is a direct, single-machine transport. A published Compose
// port has ONE expected TCP peer (the bridge gateway), not the whole subnet.
type localWorkspace struct {
	transition sync.Mutex
	selection  codexaccount.Selection // guarded by Server.cfgMu
	revision   string
	peer       netip.Addr
	codex      *codexaccount.Service
}

// WithLocalWorkspace replaces password authentication, not authorization.
// The signing key is private to this process: neither old installation tokens
// nor sessions from another deployment can become local operator sessions.
func WithLocalWorkspace(peer netip.Addr) Option {
	return func(s *Server) {
		account := &codexaccount.Service{}
		if s.codexAuthDir != "" {
			account = codexaccount.NewPersistent(s.codexAuthDir)
		}
		account.SetRevisionInvalidator(s.invalidateCodexRevision)
		s.workspace = &localWorkspace{peer: peer, codex: account}
		if s.ctx != nil {
			context.AfterFunc(s.ctx, s.workspace.codex.Close)
		}
		s.jwtKey = make([]byte, 32)
		rand.Read(s.jwtKey)
	}
}

func (ws *localWorkspace) direct(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || peer.Addr().Unmap() != ws.peer {
		return false
	}
	if !ws.peer.IsPrivate() && ws.peer != netip.MustParseAddr("127.0.0.1") {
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

func workspaceBrowserPost(r *http.Request) bool {
	// The transport gate already verified the actual peer, Host and origin.
	// Require a same-origin browser POST, never a navigation or a simple form.
	return r.Method == http.MethodPost && r.Header.Get("Origin") != "" &&
		r.Header.Get("Sec-Fetch-Site") == "same-origin" && r.Header.Get("Content-Type") == "application/json"
}

func (s *Server) authWorkspace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !workspaceBrowserPost(r) || r.URL.RawQuery != "" {
		writeErr(w, http.StatusForbidden, "Forbidden")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128))
	var input map[string]json.RawMessage
	if err != nil || json.Unmarshal(body, &input) != nil || input == nil || len(input) != 0 {
		writeErr(w, http.StatusBadRequest, "Expected an empty JSON object")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	jti, exp, err := prepareSession(pg)
	if err != nil {
		issueSessionFailed(w, err)
		return
	}
	session, err := pg.CreateWorkspaceSession(r.Context(), jti, exp, sessionUserAgent(r), peerIP(r))
	if errors.Is(err, db.ErrNotSoleActiveUser) {
		writeErr(w, http.StatusForbidden, "Forbidden")
		return
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errDataSourceUnavailable)
		return
	}
	token, err := signSessionJWT(s.jwtKey, 0, session.ID, session.Username, session.ExpiresAt)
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
