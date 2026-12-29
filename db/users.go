package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

// Users, identity-provider links and sessions (migration 0029_users.sql).
// Login checks the password of a users row and every session token has a
// user_sessions row (server/auth.go).

// User sources: the only values the users.source CHECK allows.
const (
	UserSourceLocal = "local"
	UserSourceOIDC  = "oidc"
	UserSourceSAML  = "saml"
	UserSourceLDAP  = "ldap"
	UserSourceSCIM  = "scim"
)

var (
	ErrUsernameTaken   = errors.New("a user with this username already exists")
	ErrIdentityLinked  = errors.New("this identity is already linked to a user")
	ErrUserInvalid     = errors.New("invalid user")
	ErrSessionIDNeeded = errors.New("session id is required")
	// ErrUserDisabled: no session is created for a disabled or missing user.
	ErrUserDisabled = errors.New("user is disabled or does not exist")
	// ErrLastBreakGlass: the last enabled break-glass account cannot be
	// disabled, or no one could sign in when SSO is down.
	ErrLastBreakGlass = errors.New("the last enabled break-glass user cannot be disabled")
)

// Limits the users and user_sessions CHECK constraints enforce; the store
// functions apply them first so a caller gets ErrUserInvalid or a cut value
// instead of a constraint error.
const (
	UsernameMaxChars    = 128 // users_username_limits
	SessionUserAgentMax = 512 // bytes, user_sessions_user_agent_len
	SessionClientIPMax  = 64  // bytes, user_sessions_client_ip_len
)

// validUsername checks a trimmed username against users_username_nonblank and
// users_username_limits.
// TODO(#790): normalise to Unicode NFC once SCIM/LDAP provisioning writes
// usernames (see 0029_users.sql).
func validUsername(username string) error {
	if username == "" {
		return fmt.Errorf("%w: username is required", ErrUserInvalid)
	}
	if utf8.RuneCountInString(username) > UsernameMaxChars {
		return fmt.Errorf("%w: username is longer than %d characters", ErrUserInvalid, UsernameMaxChars)
	}
	if !utf8.ValidString(username) || strings.IndexFunc(username, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: username contains a control character", ErrUserInvalid)
	}
	return nil
}

// cutUTF8 returns s cut to at most max bytes, on a character boundary, as
// valid UTF-8.
func cutUTF8(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// User is one row of users. PasswordHash is "" when the user has no local
// password (an SSO-only account).
type User struct {
	ID           int64      `json:"id"`
	Username     string     `json:"username"`
	DisplayName  string     `json:"display_name"`
	Email        *string    `json:"email,omitempty"`
	PasswordHash string     `json:"-"`
	Source       string     `json:"source"`
	IsBreakGlass bool       `json:"is_break_glass"`
	DisabledAt   *time.Time `json:"disabled_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	LastLoginAt  *time.Time `json:"last_login_at,omitempty"`
}

// NewUser holds the fields CreateUser writes. An empty PasswordHash stores
// NULL; an empty Source means local. The break-glass flag is set only by the
// migration seed, never through this API.
type NewUser struct {
	Username     string
	DisplayName  string
	Email        *string
	PasswordHash string
	Source       string
}

const userCols = `id, username, display_name, email, COALESCE(password_hash, ''), source, is_break_glass, disabled_at, created_at, updated_at, last_login_at`

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var u User
	if err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.PasswordHash, &u.Source,
		&u.IsBreakGlass, &u.DisabledAt, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt); err != nil {
		return nil, err
	}
	return &u, nil
}

// getUser runs a single-row user query and returns nil, nil when no row matches.
func (d *DB) getUser(query string, args ...any) (*User, error) {
	u, err := scanUser(d.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

func userUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}

func userCheckViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514" && pgErr.ConstraintName == constraint
}

// CreateUser inserts a user. The username is trimmed and must not be empty,
// longer than UsernameMaxChars characters or hold a control character
// (ErrUserInvalid); a username that differs from an existing one only in
// letter case is refused with ErrUsernameTaken. Only a local user may have a
// password (ErrUserInvalid otherwise).
func (d *DB) CreateUser(n NewUser) (*User, error) {
	username := strings.TrimSpace(n.Username)
	if err := validUsername(username); err != nil {
		return nil, err
	}
	source := n.Source
	if source == "" {
		source = UserSourceLocal
	}
	if n.PasswordHash != "" && source != UserSourceLocal {
		return nil, fmt.Errorf("%w: only a local user can have a password", ErrUserInvalid)
	}
	u, err := scanUser(d.QueryRow(`INSERT INTO users (username, display_name, email, password_hash, source)
VALUES ($1, $2, $3, NULLIF($4, ''), $5)
RETURNING `+userCols, username, n.DisplayName, n.Email, n.PasswordHash, source))
	if userUniqueViolation(err, "uq_users_username_lower") {
		return nil, ErrUsernameTaken
	}
	return u, err
}

// GetUserByID returns the user, or nil when there is none.
func (d *DB) GetUserByID(id int64) (*User, error) {
	return d.getUser(`SELECT `+userCols+` FROM users WHERE id=$1`, id)
}

// GetUserByUsername matches the username case-insensitively, as the unique
// index does, and returns nil when there is no such user. Disabled users are
// returned too: the caller decides what a disabled account may do.
func (d *DB) GetUserByUsername(username string) (*User, error) {
	return d.getUser(`SELECT `+userCols+` FROM users WHERE lower(username)=lower($1)`, strings.TrimSpace(username))
}

var (
	ErrNotSoleActiveUser = errors.New("not the sole active user")
	ErrPolicySession     = errors.New("policy session is invalid or expired")
)

// A scalar subquery: no row (NULL) unless exactly one user is enabled.
const soleActiveIDSQL = `SELECT pg_catalog.min(id)
	FROM (SELECT id FROM public.users WHERE disabled_at IS NULL LIMIT 2) AS active
	HAVING pg_catalog.count(*) OPERATOR(pg_catalog.=) 1`

// IsSoleActiveUser reads the committed user population without relying on a
// session cache, username or break-glass designation. A caller that also
// uses the result to authorize a policy operation must use WithPolicyOperator
// instead, so the population cannot change between the check and the action.
func (d *DB) IsSoleActiveUser(userID int64) (bool, error) {
	var sole bool
	if err := d.QueryRow(`SELECT COALESCE((`+soleActiveIDSQL+`) OPERATOR(pg_catalog.=) $1, false)`, userID).Scan(&sole); err != nil {
		return false, errPolicyStorage
	}
	return userID > 0 && sole, nil
}

// withLockedOperator serializes both session issuance and policy operations
// against user writes, including the insertion of another active user (a row
// lock alone would not block that). Under READ COMMITTED the query observes
// user writes that finished while the table lock was being acquired.
func (d *DB) withLockedOperator(ctx context.Context, op func(*sql.Tx, *User) error) error {
	tx, err := d.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return errPolicyStorage
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.ExecContext(ctx, `LOCK TABLE public.users IN SHARE MODE`); err != nil {
		return errPolicyStorage
	}
	// DisableUser may lock a user row FOR UPDATE before requesting a table
	// write lock. Do not wait on that row while holding the table SHARE lock.
	var u User
	err = tx.QueryRowContext(ctx, `
SELECT id, username FROM public.users
WHERE id OPERATOR(pg_catalog.=) (`+soleActiveIDSQL+`)
FOR SHARE NOWAIT`).Scan(&u.ID, &u.Username)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && u.ID <= 0) {
		return ErrNotSoleActiveUser
	}
	if err != nil {
		return errPolicyStorage
	}
	if err := op(tx, &u); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errPolicyStorage
	}
	return nil
}

// WithPolicyOperator checks the current operator and session in the same
// transaction as op. The session row lock orders it with revocation, and the
// expiry is rechecked before commit. op must not perform network I/O or retain
// the store after returning.
func (d *DB) WithPolicyOperator(ctx context.Context, userID int64, sessionID string, op func(*PolicyStore) error) error {
	return d.withLockedOperator(ctx, func(tx *sql.Tx, u *User) error {
		if u.ID != userID {
			return ErrNotSoleActiveUser
		}
		// The production auth middleware has already verified the token and its
		// subject. Recheck the live row here because its cache can outlive a logout.
		var exists int
		switch err := tx.QueryRowContext(ctx, `
SELECT 1 FROM public.user_sessions
WHERE id OPERATOR(pg_catalog.=) $1
  AND user_id OPERATOR(pg_catalog.=) $2
  AND revoked_at IS NULL AND expires_at OPERATOR(pg_catalog.>) pg_catalog.clock_timestamp()
FOR SHARE`, sessionID, userID).Scan(&exists); {
		case errors.Is(err, sql.ErrNoRows):
			return ErrPolicySession
		case err != nil:
			return errPolicyStorage
		}
		if err := op(&PolicyStore{query: tx, ctx: ctx, operatorID: u.ID}); err != nil {
			return err
		}
		// Locks prevent concurrent revocation, not expiry while op waits.
		var live bool
		if err := tx.QueryRowContext(ctx, `
SELECT expires_at OPERATOR(pg_catalog.>) pg_catalog.clock_timestamp()
FROM public.user_sessions WHERE id OPERATOR(pg_catalog.=) $1`, sessionID).Scan(&live); err != nil {
			return errPolicyStorage
		}
		if !live {
			return ErrPolicySession // roll back before releasing the row
		}
		return nil
	})
}

// SetUserPassword stores a new bcrypt hash; an empty hash clears the local
// password. A user from an identity provider cannot get one
// (ErrUserInvalid, users_password_local_only). It does not revoke sessions:
// the caller does that with RevokeUserSessions when the change must sign the
// user out. ok is false when the user does not exist.
func (d *DB) SetUserPassword(id int64, hash string) (ok bool, err error) {
	res, err := d.Exec(`UPDATE users SET password_hash=NULLIF($2, ''), updated_at=now() WHERE id=$1`, id, hash)
	if userCheckViolation(err, "users_password_local_only") {
		return false, fmt.Errorf("%w: only a local user can have a password", ErrUserInvalid)
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DisableUser marks the user disabled and revokes all of its sessions in the
// same transaction, so a disabled user keeps no working session. Disabling a
// disabled user keeps the first disabled_at. ok is false when the user does
// not exist. The last enabled break-glass user is not disabled
// (ErrLastBreakGlass). A server that caches session checks must drop its
// cache after calling this.
func (d *DB) DisableUser(id int64) (ok bool, err error) {
	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	// Lock every enabled break-glass row, so two concurrent calls cannot each
	// disable one of the last two: the second one waits and then no longer
	// sees the row the first one disabled.
	rows, err := tx.Query(`SELECT id FROM users WHERE is_break_glass AND disabled_at IS NULL ORDER BY id FOR UPDATE`)
	if err != nil {
		return false, err
	}
	var enabledBreakGlass []int64
	for rows.Next() {
		var bid int64
		if err := rows.Scan(&bid); err != nil {
			rows.Close()
			return false, err
		}
		enabledBreakGlass = append(enabledBreakGlass, bid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(enabledBreakGlass) == 1 && enabledBreakGlass[0] == id {
		return false, ErrLastBreakGlass
	}
	res, err := tx.Exec(`UPDATE users SET disabled_at=COALESCE(disabled_at, now()), updated_at=now() WHERE id=$1`, id)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// LinkIdentity links the account subject at identity provider providerID to
// the user. An identity belongs to one user only: linking one that is already
// linked, to this user or another, returns ErrIdentityLinked. Callers must
// never pick userID by matching the provider's email or username (see the
// comment on user_identities in 0029_users.sql).
func (d *DB) LinkIdentity(userID int64, providerID, subject string) error {
	if providerID == "" || subject == "" {
		return fmt.Errorf("%w: provider and subject are required", ErrUserInvalid)
	}
	_, err := d.Exec(`INSERT INTO user_identities (user_id, provider_id, subject) VALUES ($1, $2, $3)`, userID, providerID, subject)
	if userUniqueViolation(err, "uq_user_identities_provider_subject") {
		return ErrIdentityLinked
	}
	return err
}

// GetUserByIdentity returns the user linked to subject at providerID, or nil
// when the identity is not linked. The match is exact: subjects are opaque.
func (d *DB) GetUserByIdentity(providerID, subject string) (*User, error) {
	return d.getUser(`SELECT `+userCols+` FROM users
WHERE id = (SELECT user_id FROM user_identities WHERE provider_id=$1 AND subject=$2)`, providerID, subject)
}

// UserSession is one row of user_sessions. ID is the session token's jti.
type UserSession struct {
	ID         string     `json:"id"`
	UserID     int64      `json:"user_id"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastSeenAt time.Time  `json:"last_seen_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	UserAgent  string     `json:"user_agent"`
	ClientIP   string     `json:"client_ip"`
	// Username and UserDisabled are the session user's name and disabled
	// state (GetSession).
	Username     string `json:"username,omitempty"`
	UserDisabled bool   `json:"user_disabled,omitempty"`
}

// Active reports whether the session is neither revoked nor expired at now,
// and its user is not disabled.
func (s *UserSession) Active(now time.Time) bool {
	return s.RevokedAt == nil && !s.UserDisabled && now.Before(s.ExpiresAt)
}

// CreateSession records a new session for an existing, enabled user
// (ErrUserDisabled otherwise). The caller generates id (the token's jti)
// from a cryptographic random source. userAgent is cut to
// SessionUserAgentMax and clientIP to SessionClientIPMax bytes.
func (d *DB) CreateSession(id string, userID int64, expiresAt time.Time, userAgent, clientIP string) (*UserSession, error) {
	return createSession(context.Background(), d, id, userID, expiresAt, userAgent, clientIP)
}

// CreateWorkspaceSession resolves the only active operator and records the
// session in one transaction. The caller cannot select a user.
func (d *DB) CreateWorkspaceSession(ctx context.Context, id string, expiresAt time.Time, userAgent, clientIP string) (*UserSession, error) {
	var session *UserSession
	err := d.withLockedOperator(ctx, func(tx *sql.Tx, u *User) error {
		row, err := createSession(ctx, tx, id, u.ID, expiresAt, userAgent, clientIP)
		if err != nil {
			return err
		}
		row.Username = u.Username
		session = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return session, nil
}

func createSession(ctx context.Context, q policyQueryer, id string, userID int64, expiresAt time.Time, userAgent, clientIP string) (*UserSession, error) {
	if id == "" {
		return nil, ErrSessionIDNeeded
	}
	s := UserSession{ID: id, UserID: userID, ExpiresAt: expiresAt,
		UserAgent: cutUTF8(userAgent, SessionUserAgentMax), ClientIP: cutUTF8(clientIP, SessionClientIPMax)}
	err := q.QueryRowContext(ctx, `INSERT INTO public.user_sessions (id, user_id, expires_at, user_agent, client_ip)
SELECT $1, id, $3, $4, $5 FROM public.users WHERE id OPERATOR(pg_catalog.=) $2 AND disabled_at IS NULL
RETURNING created_at, expires_at, last_seen_at`, s.ID, s.UserID, s.ExpiresAt, s.UserAgent, s.ClientIP).Scan(
		&s.CreatedAt, &s.ExpiresAt, &s.LastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserDisabled
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// GetSession returns the session, revoked or expired ones and those of a
// disabled user included (check Active), or nil when there is none. Callers
// must treat nil as an invalid session: a token whose row is gone is not
// valid.
func (d *DB) GetSession(id string) (*UserSession, error) {
	var s UserSession
	err := d.QueryRow(`SELECT s.id, s.user_id, s.created_at, s.expires_at, s.last_seen_at, s.revoked_at,
	s.user_agent, s.client_ip, u.username, u.disabled_at IS NOT NULL
FROM user_sessions s JOIN users u ON u.id = s.user_id
WHERE s.id=$1`, id).Scan(
		&s.ID, &s.UserID, &s.CreatedAt, &s.ExpiresAt, &s.LastSeenAt, &s.RevokedAt, &s.UserAgent, &s.ClientIP, &s.Username, &s.UserDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// TouchSession sets last_seen_at to now on an active session. ok is false when
// the session does not exist, is revoked, has expired or belongs to a
// disabled user; nothing is written then.
func (d *DB) TouchSession(id string) (ok bool, err error) {
	res, err := d.Exec(`UPDATE user_sessions s SET last_seen_at=now()
FROM users u
WHERE s.id=$1 AND u.id=s.user_id AND u.disabled_at IS NULL
  AND s.revoked_at IS NULL AND s.expires_at > now()`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RevokeSession revokes one session. ok is false when the session does not
// exist or was already revoked; the first revoked_at is kept.
func (d *DB) RevokeSession(id string) (ok bool, err error) {
	res, err := d.Exec(`UPDATE user_sessions SET revoked_at=now() WHERE id=$1 AND revoked_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RevokeUserSessions revokes every session of the user that is not revoked yet
// and returns how many it revoked.
func (d *DB) RevokeUserSessions(userID int64) (int64, error) {
	res, err := d.Exec(`UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteExpiredSessions deletes the sessions that have expired by the
// database clock, revoked or not, and returns how many it deleted. It uses
// now(), as TouchSession does, so a server clock ahead of the database cannot
// delete a session the database still treats as live. A session that is
// revoked but not yet expired is kept, so it still reads as revoked.
func (d *DB) DeleteExpiredSessions() (int64, error) {
	res, err := d.Exec(`DELETE FROM user_sessions WHERE expires_at <= now()`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
