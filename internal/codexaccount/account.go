// Package codexaccount owns a local operator's isolated ChatGPT
// connection. It is not a model provider and has no access to ARTEX tasks.
package codexaccount

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"sync"
	"time"
)

type Status struct {
	State      string      `json:"state"`
	Daybreak   string      `json:"daybreak"`
	Revision   string      `json:"revision"`
	UserCode   string      `json:"user_code,omitempty"`
	Answer     string      `json:"answer,omitempty"`
	Models     []Model     `json:"models"`
	Diagnostic *Diagnostic `json:"diagnostic,omitempty"`
}

var ErrConflict = errors.New("Codex connection changed")
var ErrMode = errors.New("Codex model or access program selection is invalid")

type Service struct {
	mu           sync.Mutex
	open         func() (io.ReadWriteCloser, error)
	owner        int64
	authDir      string
	restoreTried bool
	session
}

type session struct {
	testing     bool
	restoring   bool
	cancelRun   context.CancelFunc
	conn        *rpc
	revision    string
	state       string
	loginID     string
	loginResult *bool
	identity    identity
	lost        bool
	deadline    *time.Timer
	models      []Model
}

// NewPersistent binds official file-backed auth to the server's private key
// directory. Storage errors fail closed, never falling back to a personal home.
func NewPersistent(directory string) *Service { return &Service{authDir: directory} }

func (s *Service) connect() error {
	open := s.open
	if open == nil {
		open = func() (io.ReadWriteCloser, error) { return launch(s.authDir, s.owner) }
	}
	stream, err := open()
	if err != nil {
		return err
	}
	s.conn = newRPC(stream)
	return nil
}
func (s *Service) clearAuth() error {
	if s.authDir == "" {
		return nil
	}
	return clearPersistentAuth(s.authDir, s.owner)
}

func (s *Service) unavailable() Status {
	s.reset("unavailable")
	if s.authDir != "" {
		// A failed restore still has a generation for an explicit, stale-safe
		// Sign out / forget-cache action. No account or model is authorized.
		s.revision = rand.Text()
	}
	return s.status()
}

func (s *Service) restore() Status {
	s.restoreTried = true
	cache, err := openAuth(s.authDir, s.owner)
	if err != nil {
		return s.unavailable()
	}
	exists, err := cache.cached()
	cache.close()
	if err != nil {
		return s.unavailable()
	}
	if !exists {
		s.reset("signed_out")
		return s.status()
	}
	if s.connect() != nil {
		return s.unavailable()
	}
	defer time.AfterFunc(15*time.Second, s.conn.close).Stop()
	if s.conn.initialize() != nil {
		return s.unavailable()
	}
	s.restoring = true
	s.revision = rand.Text()
	got := s.read(false)
	if got.State == "unavailable" && got.Revision == "" {
		return s.unavailable()
	}
	if got.State == "expired" {
		s.state = "signed_out"
		got = s.status()
	}
	return got
}

func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reset("signed_out")
	s.restoreTried = false
}

func (s *session) reset(state string) {
	if s.cancelRun != nil {
		s.cancelRun()
	}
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
	models := s.models
	if s.state != "connected" || models == nil {
		models = []Model{}
	}
	return Status{State: s.state, Revision: s.revision, Daybreak: "unknown", Models: models}
}

// Do serializes transitions for the single operator. Revision is a public
// generation marker, not a credential: a stale tab cannot use a later login.
func (s *Service) Do(ctx context.Context, authorize func() (int64, error), action, revision string, selection TestSelection) (Status, error) {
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
		if s.owner > 0 && s.clearAuth() != nil {
			return s.unavailable(), nil
		}
		s.owner = owner
		s.restoreTried = false
	}
	switch action {
	case "account":
		if s.conn == nil && s.authDir != "" && !s.restoreTried {
			return s.restore(), nil
		}
		if s.conn == nil || s.testing {
			return s.status(), nil
		}
		defer time.AfterFunc(15*time.Second, s.conn.close).Stop()
		got := s.read(false)
		if got.State == "connected" {
			s.restoreTried = false
		}
		return got, nil
	case "test", "academy":
		if action == "academy" && (selection.Model != AcademyModel || selection.Program != "daybreakBlue" || selection.Academy == nil) {
			return Status{}, ErrMode
		}
		if !validProgram(selection.Program) ||
			(selection.Program != "standard" && selection.Model == "") ||
			(selection.Model != "" && !modelID.MatchString(selection.Model)) {
			// A bare "daybreak" request must never pick Blue/Red or fall
			// back to another program on the caller's behalf.
			return Status{}, ErrMode
		}
		if s.conn == nil || revision != s.revision || s.state != "connected" || s.testing {
			return Status{}, ErrConflict
		}
		// Transfer exclusive stream use to a snapshot. Logout can still
		// close the stream, and a newer login cannot receive this answer.
		check := s.session
		s.testing = true
		duration := 60 * time.Second
		if action == "academy" {
			duration = 4 * time.Minute
		}
		runCtx, finish := context.WithTimeout(ctx, duration)
		defer finish()
		s.cancelRun = finish
		check.cancelRun = nil
		s.mu.Unlock()
		timeout := time.AfterFunc(duration, check.conn.close)
		cancel := context.AfterFunc(runCtx, check.conn.close)
		var reply Status
		if action == "academy" {
			reply = check.academy(runCtx, selection)
		} else {
			reply = check.diagnostic(runCtx, selection)
		}
		cancel()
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
		if s.authDir != "" {
			got := s.restore()
			if got.State != "signed_out" {
				return got, nil
			}
		}
		s.restoreTried = true
		if err := s.connect(); err != nil {
			return s.unavailable(), nil
		}
		defer time.AfterFunc(15*time.Second, s.conn.close).Stop()
		got := s.login()
		if got.State == "unavailable" && s.authDir != "" && got.Revision == "" {
			return s.unavailable(), nil
		}
		return got, nil
	case "cancel", "logout":
		if revision == "" || revision != s.revision || (action == "cancel" && (s.conn == nil || s.loginID == "")) || (s.conn == nil && (action != "logout" || s.authDir == "")) {
			return Status{}, ErrConflict
		}
		if s.conn == nil {
			s.reset("signed_out")
			if s.clearAuth() != nil {
				return s.unavailable(), nil
			}
			return s.status(), nil
		}
		if s.testing {
			s.reset("signed_out")
			if s.clearAuth() != nil {
				return s.unavailable(), nil
			}
			return s.status(), nil
		}
		defer time.AfterFunc(3*time.Second, s.conn.close).Stop()
		if s.loginID != "" {
			_ = s.conn.call("account/login/cancel", map[string]string{"loginId": s.loginID}, &struct{}{}, nil)
		} else {
			_ = s.conn.call("account/logout", nil, &struct{}{}, nil)
		}
		// Close the official process before clearing its dedicated cache, even
		// when logout/cancel RPC fails. Shutdown alone preserves credentials.
		s.reset("signed_out")
		if s.clearAuth() != nil {
			return s.unavailable(), nil
		}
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
	} else if s.restoring {
		s.identity = current
		s.restoring = false
	} else if s.identity != current {
		s.reset("expired")
		return s.status()
	}
	if refreshFailed {
		return s.failure(errRPC)
	}
	s.state = "connected"
	// A failed or partial catalogue must never retain an older entitlement.
	s.models = nil
	models, access, err := s.catalog()
	if s.lost || err == errTransport {
		return s.failure(err)
	}
	s.models = models
	got := s.status()
	got.Daybreak = access
	return got
}
