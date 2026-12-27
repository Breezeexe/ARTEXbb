package intercept

import (
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

// A human decision on a task's target request is reported, so the task can
// wake its planner: a call that returned approval_pending no longer waits on
// the row (#1690). An approval the system turns into a denial is reported as a
// denial.
func TestTargetDecisionIsReported(t *testing.T) {
	d := targetTestDB(t)
	ic, res := pgGate(t, d)
	var mu sync.Mutex
	var got []TargetDecision
	ic.SetTargetDecided(func(td TargetDecision) {
		mu.Lock()
		got = append(got, td)
		mu.Unlock()
	})
	reported := func() []TargetDecision {
		mu.Lock()
		defer mu.Unlock()
		return append([]TargetDecision(nil), got...)
	}

	scope := taskScope(t, d, ic, 0)
	if res := result(t, request(WithTargetScope(t.Context(), scope), ic, scope, nil, target("app.example.com", 443, "93.184.216.7"))); res.Code != TargetApprovalPending {
		t.Fatalf("call: %+v, want %s", res, TargetApprovalPending)
	}
	id := onlyTargetRow(t, d, scope)
	if err := ic.Decide(id, true, "ARTEX", "93.184.215.9"); err != nil {
		t.Fatal(err)
	}
	want := TargetDecision{TaskID: scope.TaskID, PendingID: id, Target: "app.example.com:443", Allowed: true}
	if r := reported(); len(r) != 1 || r[0] != want {
		t.Fatalf("reported %+v, want %+v", r, want)
	}

	// A decision on a row a call still waits on is reported too: another call
	// may have got approval_pending for the same row earlier.
	scope.WaitBound = time.Minute
	waitingCall := request(WithTargetScope(t.Context(), scope), ic, scope, nil, target("web.example.com", 443, "93.184.216.9"))
	waitID := oneOpenRow(t, d, scope)
	eventually(t, "the call to wait", func() bool { return waiters(ic, waitID) == 1 })
	if err := ic.Decide(waitID, true, "ARTEX", "93.184.215.9"); err != nil {
		t.Fatal(err)
	}
	if res := result(t, waitingCall); res.Code != "" {
		t.Fatalf("waiting call: %+v, want it to pass", res)
	}
	if r := reported(); len(r) != 2 || r[1].PendingID != waitID {
		t.Fatalf("reported %+v after deciding a row a call waits on, want both decisions", r)
	}

	// Approving a name that does not exist closes the row as denied by the
	// system: the task hears a denial.
	res.errs["gone.example.com"] = &net.DNSError{Err: "no such host", Name: "gone.example.com", IsNotFound: true}
	scope.WaitBound = 0
	if got := result(t, request(WithTargetScope(t.Context(), scope), ic, scope, nil, target("gone.example.com", 443))); got.Code != TargetApprovalPending {
		t.Fatalf("call by name: %+v, want %s", got, TargetApprovalPending)
	}
	goneID := oneOpenRow(t, d, scope)
	if err := ic.Decide(goneID, true, "ARTEX", "93.184.215.9"); !errors.Is(err, ErrAlreadyDecided) {
		t.Fatalf("approving a name that does not exist: %v, want %v", err, ErrAlreadyDecided)
	}
	if r := reported(); len(r) != 3 || r[2].PendingID != goneID || r[2].Allowed {
		t.Fatalf("reported %+v after a system denial, want a third decision that denies", r)
	}

}
