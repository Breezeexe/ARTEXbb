package codexaccount

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func persistentFixture(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stdio fixture")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	bin := t.TempDir()
	script := `import json,sys,os
from pathlib import Path
home=Path(os.environ['CODEX_HOME']); auth=home/'auth.json'; pending=False
assert os.environ['HOME'] != os.environ['CODEX_HOME']
assert home.stat().st_mode & 0o777 == 0o700
for line in sys.stdin:
 m=json.loads(line);op=m['method'];rid=m.get('id');p=m.get('params') or {};r={}
 if op=='initialized': continue
 if op=='initialize': r={'userAgent':'fixture','codexHome':str(home)}
 elif op=='config/read': r={'config':{'cli_auth_credentials_store':'file','forced_login_method':'chatgpt','model_provider':'openai','chatgpt_base_url':'https://chatgpt.com/backend-api/','openai_base_url':None,'model_providers':{}}}
 elif op=='account/login/start':
  pending=True;r={'type':'chatgptDeviceCode','loginId':'fixture-login','verificationUrl':'https://auth.openai.com/codex/device','userCode':'ABCD-1234'}
 elif op=='account/read':
  if pending:
   fd=os.open(auth,os.O_WRONLY|os.O_CREAT|os.O_TRUNC,0o600);os.write(fd,b'fixture-only-not-a-token');os.close(fd);pending=False
   print(json.dumps({'method':'account/login/completed','params':{'loginId':'fixture-login','success':True}}),flush=True)
  r={'account':{'type':'chatgpt','email':'fixture@example.invalid'},'userId':'fixture-user'} if auth.exists() and auth.read_bytes()!=b'expired' else {'account':None}
 elif op=='model/list': r={'data':[{'model':'gpt-6.1-sol','isDefault':True,'availableAccessPrograms':{'cyber':['daybreakBlue'],'daybreakAvailability':'available'}}]}
 elif op=='account/logout':
  print(json.dumps({'id':rid,'error':{'message':'fixture-private-error'}}),flush=True);continue
 else: raise AssertionError('unexpected RPC')
 print(json.dumps({'id':rid,'result':r}),flush=True)
`
	if err = os.WriteFile(filepath.Join(bin, "codex"), []byte("#!"+python+"\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	privateRoot, err := os.MkdirTemp("", "artex-persist-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(privateRoot) })
	dir := filepath.Join(privateRoot, "codex-account")
	if err := os.Chmod(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	return dir, filepath.Join(bin, "codex")
}

func TestPersistentLoginSurvivesProcessRestartAndLogoutClearsFailedRPC(t *testing.T) {
	dir, _ := persistentFixture(t)
	first := NewPersistent(dir)
	t.Cleanup(first.Close)
	started, err := first.Do(t.Context(), operator, "login", "", TestSelection{})
	if err != nil || started.State != "signing_in" {
		t.Fatalf("login: %+v %v", started, err)
	}
	connected, err := first.Do(t.Context(), operator, "account", "", TestSelection{})
	if err != nil || connected.State != "connected" {
		t.Fatalf("connected: %+v %v", connected, err)
	}
	first.Close()
	second := NewPersistent(dir)
	t.Cleanup(second.Close)
	restored, err := second.Do(t.Context(), operator, "account", "", TestSelection{})
	if err != nil || restored.State != "connected" || restored.Revision == "" || restored.Revision == connected.Revision || len(restored.Models) != 1 || restored.Diagnostic != nil {
		t.Fatalf("restore: %+v %v", restored, err)
	}
	body, _ := json.Marshal(restored)
	if strings.Contains(string(body), "fixture") {
		t.Fatal("identity/cache disclosed")
	}
	if err := os.Chmod(filepath.Join(dir, "7", "auth.json"), 0644); err != nil {
		t.Fatal(err)
	}
	signedOut, err := second.Do(t.Context(), operator, "logout", restored.Revision, TestSelection{})
	if err != nil || signedOut.State != "signed_out" {
		t.Fatalf("logout: %+v %v", signedOut, err)
	}
	third := NewPersistent(dir)
	t.Cleanup(third.Close)
	after, err := third.Do(t.Context(), operator, "account", "", TestSelection{})
	if err != nil || after.State != "signed_out" {
		t.Fatalf("logout left reusable auth: %+v %v", after, err)
	}
}

func TestPersistentExpiredAccountRequiresSignInUntilExplicitLogin(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run("restart="+strconv.FormatBool(restart), func(t *testing.T) {
			dir, _ := persistentFixture(t)
			s := NewPersistent(dir)
			defer s.Close()
			if _, err := s.Do(t.Context(), operator, "login", "", TestSelection{}); err != nil {
				t.Fatal(err)
			}
			before, err := s.Do(t.Context(), operator, "account", "", TestSelection{})
			if err != nil || before.State != "connected" || before.Daybreak != "available" {
				t.Fatal("expected a connected fixture with Daybreak access")
			}
			if restart {
				s.Close()
			}
			// A later cache update must not silently undo an observed expiry.
			for _, cache := range []string{"expired", "fixture-only-not-a-token"} {
				if err := os.WriteFile(filepath.Join(dir, "7", "auth.json"), []byte(cache), 0600); err != nil {
					t.Fatal(err)
				}
				got, err := s.Do(t.Context(), operator, "account", "", TestSelection{})
				if err != nil || got.State != "expired" || got.Daybreak != "unknown" || len(got.Models) != 0 || got.Revision != "" || got.UserCode != "" {
					t.Fatalf("expected expired without account data, got %q (%v)", got.State, err)
				}
			}
			next, err := s.Do(t.Context(), operator, "login", "", TestSelection{})
			if err != nil || next.State != "signing_in" || next.Revision == "" || next.Revision == before.Revision {
				t.Fatal("explicit sign-in did not start a fresh attempt")
			}
		})
	}
}

func TestPersistentLoginCanRetryWithoutCachedCredentials(t *testing.T) {
	for _, state := range []string{"expired", "unavailable"} {
		t.Run(state, func(t *testing.T) {
			dir, exe := persistentFixture(t)
			original, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			broken := string(original)
			if state == "expired" {
				broken = strings.Replace(broken, "fd=os.open(auth,os.O_WRONLY|os.O_CREAT|os.O_TRUNC,0o600);os.write(fd,b'fixture-only-not-a-token');os.close(fd);pending=False", "pending=False", 1)
			} else {
				broken = strings.Replace(broken, "r={'userAgent':'fixture','codexHome':str(home)}", "sys.exit(1)", 1)
			}
			if err := os.WriteFile(exe, []byte(broken), 0700); err != nil {
				t.Fatal(err)
			}
			s := NewPersistent(dir)
			defer s.Close()
			first, err := s.Do(t.Context(), operator, "login", "", TestSelection{})
			if err != nil {
				t.Fatal(err)
			}
			failed := first
			if state == "expired" {
				if first.State != "signing_in" {
					t.Fatalf("initial login: %+v", first)
				}
				failed, err = s.Do(t.Context(), operator, "account", "", TestSelection{})
			}
			if err != nil || failed.State != state {
				t.Fatalf("failed login: %+v %v", failed, err)
			}
			if err := os.WriteFile(exe, original, 0700); err != nil {
				t.Fatal(err)
			}
			retry, err := s.Do(t.Context(), operator, "login", "", TestSelection{})
			if err != nil || retry.State != "signing_in" || retry.Revision == "" || retry.Revision == first.Revision || retry.UserCode == "" {
				t.Fatalf("retry without cache: %+v %v", retry, err)
			}
		})
	}
}

func TestPersistentAuthRejectsRedirectedHomeOrStore(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"home", "'codexHome':str(home)", "'codexHome':str(home)+'-other'"},
		{"store", "'cli_auth_credentials_store':'file'", "'cli_auth_credentials_store':'auto'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, exe := persistentFixture(t)
			b, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(exe, []byte(strings.Replace(string(b), tc.from, tc.to, 1)), 0700); err != nil {
				t.Fatal(err)
			}
			s := NewPersistent(dir)
			defer s.Close()
			got, err := s.Do(t.Context(), operator, "login", "", TestSelection{})
			if err != nil || got.State != "unavailable" || got.UserCode != "" {
				t.Fatalf("redirected credentials accepted: %+v %v", got, err)
			}
		})
	}
}

func TestPersistentAuthNeverInheritsAnotherOperatorOrConcurrentProcess(t *testing.T) {
	dir, _ := persistentFixture(t)
	first := NewPersistent(dir)
	defer first.Close()
	first.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := first.Do(t.Context(), operator, "account", "", TestSelection{})
	if before.State != "connected" {
		t.Fatal(before.State)
	}
	concurrent := NewPersistent(dir)
	defer concurrent.Close()
	got, _ := concurrent.Do(t.Context(), operator, "account", "", TestSelection{})
	if got.State != "unavailable" {
		t.Fatal("concurrent process reused same cache")
	}
	got, _ = first.Do(t.Context(), func() (int64, error) { return 8, nil }, "account", "", TestSelection{})
	if got.State != "signed_out" {
		t.Fatal("operator inherited another account")
	}
	restored := NewPersistent(dir)
	defer restored.Close()
	got, _ = restored.Do(t.Context(), operator, "account", "", TestSelection{})
	if got.State != "signed_out" {
		t.Fatal("previous operator cache survived explicit owner change")
	}
}

func TestPersistentAuthRefusesPublicOrLinkedCache(t *testing.T) {
	for _, kind := range []string{"public", "symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			dir, _ := persistentFixture(t)
			if err := os.MkdirAll(filepath.Join(dir, "7"), 0700); err != nil {
				t.Fatal(err)
			}
			cache := filepath.Join(dir, "7", "auth.json")
			if kind == "public" {
				if err := os.WriteFile(cache, []byte("fixture-only"), 0644); err != nil {
					t.Fatal(err)
				}
			} else {
				target := filepath.Join(filepath.Dir(dir), "fixture-target")
				if err := os.WriteFile(target, []byte("fixture-only"), 0600); err != nil {
					t.Fatal(err)
				}
				var err error
				if kind == "symlink" {
					err = os.Symlink(target, cache)
				} else {
					err = os.Link(target, cache)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			s := NewPersistent(dir)
			defer s.Close()
			got, err := s.Do(t.Context(), operator, "account", "", TestSelection{})
			if err != nil || got.State != "unavailable" {
				t.Fatalf("unprotected cache accepted: %+v %v", got, err)
			}
			if got.Revision == "" {
				t.Fatal("no explicit recovery generation")
			}
			recovered, err := s.Do(t.Context(), operator, "logout", got.Revision, TestSelection{})
			if err != nil || recovered.State != "signed_out" {
				t.Fatalf("no explicit recovery: %+v %v", recovered, err)
			}
			fresh := NewPersistent(dir)
			defer fresh.Close()
			after, _ := fresh.Do(t.Context(), operator, "account", "", TestSelection{})
			if after.State != "signed_out" {
				t.Fatal("recovery retained invalid auth")
			}
		})
	}
}

func TestPersistentLogoutUnlinksInvalidCacheWithoutTouchingLinkTarget(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			dir, _ := persistentFixture(t)
			s := NewPersistent(dir)
			defer s.Close()
			s.Do(t.Context(), operator, "login", "", TestSelection{})
			before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
			cache := filepath.Join(dir, "7", "auth.json")
			target := filepath.Join(filepath.Dir(dir), "control-file")
			if err := os.WriteFile(target, []byte("unchanged-control"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(cache); err != nil {
				t.Fatal(err)
			}
			var err error
			if kind == "symlink" {
				err = os.Symlink(target, cache)
			} else {
				err = os.Link(target, cache)
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.Do(t.Context(), operator, "logout", before.Revision, TestSelection{})
			if err != nil || got.State != "signed_out" {
				t.Fatal("logout did not remove invalid cache")
			}
			fresh := NewPersistent(dir)
			defer fresh.Close()
			got, _ = fresh.Do(t.Context(), operator, "account", "", TestSelection{})
			if got.State != "signed_out" {
				t.Fatal("invalid cache survived logout")
			}
			b, err := os.ReadFile(target)
			if err != nil || string(b) != "unchanged-control" {
				t.Fatal("logout followed link target")
			}
		})
	}
}

func TestPersistentCancelClearsCacheEvenWhenRPCFails(t *testing.T) {
	dir, _ := persistentFixture(t)
	s := NewPersistent(dir)
	defer s.Close()
	before, _ := s.Do(t.Context(), operator, "login", "", TestSelection{})
	if err := os.WriteFile(filepath.Join(dir, "7", "auth.json"), []byte("fixture-only"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := s.Do(t.Context(), operator, "cancel", before.Revision, TestSelection{})
	if err != nil || got.State != "signed_out" {
		t.Fatal("cancel failed")
	}
	fresh := NewPersistent(dir)
	defer fresh.Close()
	got, _ = fresh.Do(t.Context(), operator, "account", "", TestSelection{})
	if got.State != "signed_out" {
		t.Fatal("cancel left reusable auth")
	}
}

func TestPersistentLogoutInterruptsInFlightTurnAndCannotRestoreCache(t *testing.T) {
	dir, exe := persistentFixture(t)
	ready := filepath.Join(filepath.Dir(dir), "fixture-turn-ready")
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	block := `elif op=='thread/start': r={'model':'gpt-6.1-sol','modelProvider':'openai','isolatedDynamicTools':True,'thread':{'id':'thread','ephemeral':True},'sandbox':{'type':'readOnly','networkAccess':False}}
 elif op=='turn/start':
  print(json.dumps({'id':rid,'result':{'turn':{'id':'turn'}}}),flush=True)
  Path(` + strconv.Quote(ready) + `).write_text('fixture observed turn')
  continue
 `
	b = []byte(strings.Replace(string(b), "elif op=='account/logout':", block+"elif op=='account/logout':", 1))
	if err = os.WriteFile(exe, b, 0700); err != nil {
		t.Fatal(err)
	}
	s := NewPersistent(dir)
	defer s.Close()
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	done := make(chan error, 1)
	go func() {
		_, err := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue"})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err = os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("external stdio fixture never observed turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, err := s.Do(t.Context(), operator, "logout", before.Revision, TestSelection{})
	if err != nil || got.State != "signed_out" {
		t.Fatal("logout failed during turn")
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("stale turn not invalidated: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn survived logout")
	}
	fresh := NewPersistent(dir)
	defer fresh.Close()
	got, _ = fresh.Do(t.Context(), operator, "account", "", TestSelection{})
	if got.State != "signed_out" {
		t.Fatal("interrupted turn restored auth cache")
	}
}
