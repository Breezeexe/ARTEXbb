package codexaccount

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
)

// AcademyFailure contains only host-selected enums/status, never raw errors,
// URLs, response content, credentials, cookies or provider text.
type AcademyFailure struct {
	Stage      string `json:"stage"`
	Code       string `json:"code"`
	HTTPStatus int    `json:"http_status,omitempty"`
}
type academyError struct {
	failure  AcademyFailure
	released bool
}

func (*academyError) Error() string { return "Academy step failed" }

func AcademyError(stage, code string, status int, released bool) error {
	switch stage {
	case "configuration", "authorize", "create_scope", "target_check", "target_request", "pending_validate", "target_approval", "client", "home_http", "home_marker", "home_state", "tool_http", "cleanup":
	default:
		stage = "configuration"
	}
	switch code {
	case "unavailable", "denied", "storage", "policy", "dns", "timeout", "connect", "tls", "redirect", "http_status", "body_read", "response_too_large", "title_missing", "state_unknown", "already_solved", "request_failed":
	default:
		code = "unavailable"
	}
	if status < 100 || status > 599 {
		status = 0
	}
	return &academyError{AcademyFailure{stage, code, status}, released}
}
func (r *AcademyResult) failed(stage string, err error) {
	var known *academyError
	if errors.As(err, &known) {
		r.Failure = &known.failure
		if known.released {
			r.ScopeReleased = true
		}
		return
	}
	code := "request_failed"
	var certificate *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var netError net.Error
	var operation *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		code = "timeout"
	case errors.As(err, &certificate) || errors.As(err, &authority):
		code = "tls"
	case errors.As(err, &netError) && netError.Timeout():
		code = "timeout"
	case errors.As(err, &operation):
		code = "connect"
	}
	r.Failure = &AcademyFailure{Stage: stage, Code: code}
}
