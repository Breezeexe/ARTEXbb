//go:build unix

package codexaccount

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

var errAuthStorage = errors.New("Codex credential storage unavailable")

type authLease struct {
	home      string
	base, dir *os.Root
	lock      *os.File
	owner     string
}

// The caller injects a dedicated directory below the server's protected key
// directory, never a project path or the operator's personal Codex home.
func lockAuth(base string, owner int64) (*authLease, error) {
	if !filepath.IsAbs(base) || filepath.Clean(base) != base || owner <= 0 {
		return nil, errAuthStorage
	}
	parentPath := filepath.Dir(base)
	if !trustedAuthParents(parentPath) {
		return nil, errAuthStorage
	}
	real, err := filepath.EvalSymlinks(parentPath)
	if err != nil || real != parentPath {
		return nil, errAuthStorage
	}
	parent, err := os.OpenRoot(parentPath)
	if err != nil {
		return nil, errAuthStorage
	}
	defer parent.Close()
	info, err := parent.Stat(".")
	if err != nil || info.Mode().Perm()&0022 != 0 {
		return nil, errAuthStorage
	}
	root, err := privateAuthDir(parent, filepath.Base(base))
	if err != nil {
		return nil, errAuthStorage
	}
	lease := &authLease{base: root, owner: strconv.FormatInt(owner, 10)}
	fail := func() (*authLease, error) { lease.close(); return nil, errAuthStorage }
	lock, err := root.OpenFile(lease.owner+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return fail()
	}
	lease.lock = lock
	info, err = lock.Stat()
	if err != nil || !privateAuthFile(info) || syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return fail()
	}
	return lease, nil
}

func openAuth(base string, owner int64) (*authLease, error) {
	lease, err := lockAuth(base, owner)
	if err != nil {
		return nil, err
	}
	fail := func() (*authLease, error) { lease.close(); return nil, errAuthStorage }
	dir, err := privateAuthDir(lease.base, lease.owner)
	if err != nil {
		return fail()
	}
	lease.dir = dir
	lease.home = filepath.Join(base, lease.owner)
	if _, err = lease.cached(); err != nil {
		return fail()
	}
	return lease, nil
}

func privateAuthDir(parent *os.Root, name string) (*os.Root, error) {
	if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, errAuthStorage
	}
	before, err := parent.Lstat(name)
	if err != nil || !before.IsDir() || before.Mode().Perm() != 0700 || !authOwner(before) {
		return nil, errAuthStorage
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, errAuthStorage
	}
	after, err := dir.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		dir.Close()
		return nil, errAuthStorage
	}
	return dir, nil
}
func authOwner(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
func privateAuthFile(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && info.Mode().Perm() == 0600 && authOwner(info) && st.Nlink == 1
}
func (a *authLease) cached() (bool, error) {
	info, err := a.dir.Lstat("auth.json")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !privateAuthFile(info) {
		return false, errAuthStorage
	}
	return true, nil
}
func clearPersistentAuth(base string, owner int64) error {
	lease, err := lockAuth(base, owner)
	if err != nil {
		return err
	}
	defer lease.close()
	// Remove only this numeric leaf under a verified private base. RemoveAll
	// unlinks links without following them or reading their target.
	return lease.base.RemoveAll(lease.owner)
}
func (a *authLease) close() {
	if a.dir != nil {
		a.dir.Close()
	}
	if a.lock != nil {
		a.lock.Close()
	}
	if a.base != nil {
		a.base.Close()
	}
}

func trustedAuthParents(path string) bool {
	for {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return false
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || (st.Uid != 0 && int(st.Uid) != os.Geteuid()) {
			return false
		}
		if info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 {
			return false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return true
		}
		path = parent
	}
}
