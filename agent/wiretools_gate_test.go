package agent

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

func TestWirePolicyDialHonorsTargetApprovalGate(t *testing.T) {
	requireSandboxForTest(t)
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)

	on := true
	task, err := d.CreateTaskWithOptions("wire target gate probe", "prove wire dialer honors target approval", db.TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	taskID := fmt.Sprint(task.ID)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	scope := gatedScope(t, d, taskID)
	res := newTableResolver()
	res.set("unapproved.example.com", evidenceFixtureIP)
	scope.Interceptor.SetResolver(res)
	dialer := newTestDialer()
	dialer.route(net.JoinHostPort(evidenceFixtureIP, port), srv.Listener.Addr().String())
	scope.Interceptor.SetBaseDialer(dialer.dial)
	ctx := intercept.WithTargetScope(t.Context(), scope)
	ctx = WithSandboxRunInfo(ctx, SandboxRunInfo{
		TaskID: taskID, ScopeDomains: []string{"unapproved.example.com"}, ScopeCIDRs: []string{evidenceFixtureIP + "/32"},
	})
	ctx = sandbox.WithResolver(ctx, res.LookupIPs)

	dial := wirePolicyDial(ctx, "RawHTTP")
	conn, err := dial(ctx, "tcp", net.JoinHostPort("unapproved.example.com", port))
	if conn != nil {
		conn.Close()
	}
	if err == nil || !strings.Contains(err.Error(), intercept.TargetApprovalPending) {
		t.Fatalf("wire dial to unapproved hostname: err=%v, want %s", err, intercept.TargetApprovalPending)
	}
	if hits.Load() != 0 {
		t.Fatalf("server reached %d times", hits.Load())
	}
}
