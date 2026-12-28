// Package codexaccount owns a local operator's isolated, in-memory ChatGPT
// connection. It is not a model provider and has no access to ARTEX tasks.
package codexaccount

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"sync"
	"time"
)

type Status struct {
	State    string `json:"state"`
	Daybreak string `json:"daybreak"`
	Revision string `json:"revision"`
	UserCode string `json:"user_code,omitempty"`
	Answer   string `json:"answer,omitempty"`
}

var ErrConflict = errors.New("Codex connection changed")
var ErrMode = errors.New("Codex execution mode cannot be verified")

type Service struct {
	mu    sync.Mutex
	open  func() (io.ReadWriteCloser, error)
	owner int64
	session
}

type session struct {
	testing     bool
	conn        *rpc
	revision    string
	state       string
	loginID     string
	loginResult *bool
	identity    identity
	lost        bool
	deadline    *time.Timer
}

func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reset("signed_out")
}

func (s *session) reset(state string) {
	if s.deadline != nil {
		s.deadline.Stop()
		s.deadline = nil
	}
	if s.conn != nil {
		s.conn.close()
		s.conn = nil
	}
	*s = session{state: state}
}

func (s *session) status() Status {
	return Status{State: s.state, Revision: s.revision, Daybreak: "unknown"}
}

// Do serializes transitions for the single operator. Revision is a public
// generation marker, not a credential: a stale tab cannot use a later login.
func (s *Service) Do(ctx context.Context, authorize func() (int64, error), action, revision, mode string) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Do not queue an authorization decision behind a slow read or login.
	owner, err := authorize()
	if err != nil {
		return Status{}, err
	}
	if owner <= 0 || ctx.Err() != nil {
		return Status{}, ErrConflict
	}
	if owner != s.owner {
		s.reset("signed_out")
		s.owner = owner
	}
	switch action {
	case "account":
		if s.conn == nil || s.testing {
			return s.status(), nil
		}
		defer time.AfterFunc(15*time.Second, s.conn.close).Stop()
		return s.read(false), nil
	case "test":
		if mode != "standard" {
			// A catalog entry or a saved preference does not attest execution.
			// Never send a standard turn for a different or omitted selection.
			return Status{}, ErrMode
		}
		if s.conn == nil || revision != s.revision || s.state != "connected" || s.testing {
			return Status{}, ErrConflict
		}
		// Transfer exclusive stream use to a snapshot. Logout can still
		// close the stream, and a newer login cannot receive this answer.
		check := s.session
		s.testing = true
		s.mu.Unlock()
		timeout := time.AfterFunc(60*time.Second, check.conn.close)
		reply := check.diagnostic(ctx)
		timeout.Stop()
		s.mu.Lock()
		if s.revision != revision {
			return Status{}, ErrConflict
		}
		s.session = check
		return reply, nil
	case "login":
		if s.conn != nil {
			return Status{}, ErrConflict
		}
		open := s.open
		if open == nil {
			open = launch
		}
		stream, err := open()
		if err != nil {
			s.reset("unavailable")
			return s.status(), nil
		}
		s.conn = newRPC(stream)
		defer time.AfterFunc(15*time.Second, s.conn.close).Stop()
		return s.login(), nil
	case "cancel", "logout":
		if s.conn == nil || revision != s.revision || (action == "cancel" && s.loginID == "") {
			return Status{}, ErrConflict
		}
		if s.testing {
			s.reset("signed_out")
			return s.status(), nil
		}
		defer time.AfterFunc(3*time.Second, s.conn.close).Stop()
		if s.loginID != "" {
			_ = s.conn.call("account/login/cancel", map[string]string{"loginId": s.loginID}, &struct{}{}, nil)
		} else {
			_ = s.conn.call("account/logout", nil, &struct{}{}, nil)
		}
		// Ephemeral storage: even a failed logout cannot leave reusable credentials.
		s.reset("signed_out")
		return s.status(), nil
	default:
		return Status{}, ErrConflict
	}
}

var deviceCode = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{4,5}$`)

func (s *Service) login() Status {
	var challenge struct{ Type, LoginID, VerificationURL, UserCode string }
	if s.conn.initialize() != nil ||
		s.conn.call("account/login/start", map[string]string{"type": "chatgptDeviceCode"}, &challenge, nil) != nil ||
		challenge.Type != "chatgptDeviceCode" || challenge.LoginID == "" ||
		challenge.VerificationURL != "https://auth.openai.com/codex/device" || !deviceCode.MatchString(challenge.UserCode) {
		s.reset("unavailable")
		return s.status()
	}
	s.state, s.revision, s.loginID = "signing_in", rand.Text(), challenge.LoginID
	conn := s.conn
	s.deadline = time.AfterFunc(15*time.Minute, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if conn == s.conn && s.loginID != "" {
			s.reset("expired")
		}
	})
	status := s.status()
	status.UserCode = challenge.UserCode
	return status
}

// Identity is used only for equality within this process. Never include it in
// Status: changing user or workspace invalidates the previous connection.
type identity struct{ UserID, Email, WorkspaceName string }

func (s *session) event(m message) {
	switch m.Method {
	case "account/login/completed":
		var p struct {
			LoginID string
			Success bool
		}
		if s.loginID != "" && json.Unmarshal(m.Params, &p) == nil && p.LoginID == s.loginID {
			s.loginResult = &p.Success
		}
	case "account/updated":
		var p struct{ AuthMode string }
		if s.loginID == "" && (json.Unmarshal(m.Params, &p) != nil || p.AuthMode != "chatgpt") {
			s.lost = true
		}
	}
}

// A failed RPC is not evidence that the operator signed out. A broken stream,
// however, has no recoverable authentication state.
func (s *session) failure(err error) Status {
	if s.lost {
		s.reset("expired")
	} else if err == errTransport {
		s.reset("unavailable")
	} else {
		s.state = "unavailable"
	}
	return s.status()
}

func (s *session) read(refresh bool) Status {
	var r struct {
		Account *struct{ Type, Email, WorkspaceName string }
		UserID  string
	}
	err := s.conn.call("account/read", map[string]bool{"refreshToken": refresh}, &r, s.event)
	// A failed refresh can mean either an outage or a revoked login. Check
	// the local account once, without retrying the refresh or sending a turn.
	// Never infer expiration from the provider's free-form error message.
	refreshFailed := refresh && err == errRPC && !s.lost
	if refreshFailed {
		err = s.conn.call("account/read", map[string]bool{"refreshToken": false}, &r, s.event)
	}
	if err != nil {
		return s.failure(err)
	}
	if s.loginID != "" {
		if s.loginResult == nil {
			s.state = "signing_in"
			return s.status()
		}
		if !*s.loginResult {
			s.reset("signed_out")
			return s.status()
		}
	}
	if s.lost || r.Account == nil || r.Account.Type != "chatgpt" || (r.UserID == "" && r.Account.Email == "") {
		s.reset("expired")
		return s.status()
	}
	current := identity{r.UserID, r.Account.Email, r.Account.WorkspaceName}
	if s.loginID != "" {
		s.deadline.Stop()
		s.deadline = nil
		s.loginID, s.identity = "", current
	} else if s.identity != current {
		s.reset("expired")
		return s.status()
	}
	if refreshFailed {
		return s.failure(errRPC)
	}
	s.state = "connected"
	got := s.status()
	access, err := s.access()
	if s.lost || err == errTransport {
		return s.failure(err)
	}
	got.Daybreak = access
	return got
}

// Only the default model's server-resolved metadata is relevant. The list
// describes availability, never the effective mode of a completed turn.
func (s *session) access() (string, error) {
	params := map[string]any{"limit": 100}
	for range 10 {
		var page struct {
			Data []struct {
				IsDefault               bool
				AvailableAccessPrograms *struct {
					Cyber                []string
					DaybreakAvailability string
				}
			}
			NextCursor string
		}
		if err := s.conn.call("model/list", params, &page, s.event); err != nil {
			return "unknown", err
		}
		for _, model := range page.Data {
			if !model.IsDefault {
				continue
			}
			p := model.AvailableAccessPrograms
			if p == nil {
				return "unknown", nil
			}
			switch p.DaybreakAvailability {
			case "enrollmentRequired", "unavailableForModel":
				return "unavailable", nil
			case "available":
				if slices.Contains(p.Cyber, "daybreakBlue") || slices.Contains(p.Cyber, "daybreakRed") {
					return "available", nil
				}
			}
			return "unknown", nil
		}
		if page.NextCursor == "" {
			break
		}
		params["cursor"] = page.NextCursor
	}
	return "unknown", nil
}
