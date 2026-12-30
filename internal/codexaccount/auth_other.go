//go:build !unix

package codexaccount

import "errors"

var errAuthStorage = errors.New("Codex credential storage unavailable")

type authLease struct{ home string }

func openAuth(string, int64) (*authLease, error) { return nil, errAuthStorage }
func (*authLease) cached() (bool, error)         { return false, errAuthStorage }
func clearPersistentAuth(string, int64) error    { return errAuthStorage }
func (*authLease) close()                        {}
