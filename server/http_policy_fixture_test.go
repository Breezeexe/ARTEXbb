package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/artex/traffic"
)

// httpPolicyFixture gives local listeners distinct external identities. The
// checks see the fixture DNS answers and literal pinned dial destinations;
// only the test's last hop maps those literals to loopback. Missing routes do
// not fall back to the real resolver or network.
type httpPolicyFixture struct {
	mu       sync.Mutex
	pg       *db.DB
	t        *testing.T
	answers  map[string][]string
	routes   map[string]string
	approved []db.TargetExemption
	gate     *intercept.Interceptor
}

func newHTTPPolicyFixture(t *testing.T) *httpPolicyFixture {
	t.Helper()
	skipWithoutDSN(t)
	return &httpPolicyFixture{t: t, answers: map[string][]string{}, routes: map[string]string{}}
}

func (f *httpPolicyFixture) add(srv *httptest.Server) string {
	return f.addHost(srv, fmt.Sprintf("origin-%d.example.test", len(f.answers)+1))
}

func (f *httpPolicyFixture) addHost(srv *httptest.Server, host string) string {
	f.t.Helper()
	origin, err := url.Parse(srv.URL)
	if err != nil {
		f.t.Fatal(err)
	}
	port := origin.Port()
	n, err := strconv.Atoi(port)
	if err != nil {
		f.t.Fatal(err)
	}
	f.approved = append(f.approved, db.TargetExemption{Host: host, Port: n})
	ip := fmt.Sprintf("93.184.216.%d", 33+len(f.answers)+1)
	f.answers[host] = []string{ip}
	f.routes[net.JoinHostPort(ip, port)] = srv.Listener.Addr().String()
	return origin.Scheme + "://" + net.JoinHostPort(host, port)
}

func (f *httpPolicyFixture) Name() string { return "fixture" }

func (f *httpPolicyFixture) LookupIPs(ctx context.Context, host string) ([]netip.Addr, error) {
	return dnsTable(f.answers)(ctx, strings.TrimSuffix(host, "."))
}

func (f *httpPolicyFixture) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	to, ok := f.routes[addr]
	if !ok {
		return nil, fmt.Errorf("no local fixture for %s", addr)
	}
	return (&net.Dialer{}).DialContext(ctx, network, to)
}

func (f *httpPolicyFixture) install(ic *intercept.Interceptor) {
	ic.SetResolver(f)
	ic.SetBaseDialer(f.dial)
}

// Exercise the real gate without changing any shared test database's
// exemptions. Only the exact mock authorities, not their addresses, are trusted.
func fixturePolicyGate(t *testing.T, approved ...db.TargetExemption) (*intercept.Interceptor, *db.DB) {
	t.Helper()
	f := newPolicyHTTPFixture(t)
	gate := intercept.New(f.pg)
	gate.SetDerivedExemptions(func() []string { return nil })
	if _, _, err := gate.SetExemptions(approved, "fixture"); err != nil {
		t.Fatal(err)
	}
	return gate, f.pg
}

// Persist the exact fixture identity: a fictional missing row must fail closed.
func ensureHTTPFixtureScope(t *testing.T, pg *db.DB, scope intercept.TargetScope) {
	t.Helper()
	if scope.TaskID != "" {
		id, err := strconv.ParseInt(scope.TaskID, 10, 64)
		if err != nil || id <= 0 {
			t.Fatal("invalid fixture task")
		}
		if _, err = pg.Exec(`WITH e AS (INSERT INTO explorations(description,goal) SELECT 'local transport fixture','fixture' WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE id=$1) RETURNING id) INSERT INTO tasks(id,exploration_id,description,goal) SELECT $1,e.id,'local transport fixture','fixture' FROM e`, id); err != nil {
			t.Fatal(err)
		}
	}
	if scope.ConversationID > 0 {
		if _, err := pg.Exec(`INSERT INTO conversations(id,agent_key,title,trigger_task_ids) VALUES ($1,'auto','local transport fixture','{}'::bigint[]) ON CONFLICT DO NOTHING`, scope.ConversationID); err != nil {
			t.Fatal(err)
		}
	}
}

func fixtureGate(t *testing.T, approved ...db.TargetExemption) *intercept.Interceptor {
	gate, pg := fixturePolicyGate(t, approved...)
	ensureHTTPFixtureScope(t, pg, intercept.TargetScope{TaskID: "42"})
	return gate
}

func (f *httpPolicyFixture) context(ctx context.Context) context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	scope, _ := intercept.TargetScopeFromContext(ctx)
	if scope.Interceptor == nil {
		if f.gate == nil {
			f.gate, f.pg = fixturePolicyGate(f.t, f.approved...)
		}
		scope.Interceptor = f.gate
		if scope.TaskID == "" && scope.ConversationID == 0 {
			scope.ConversationID = 1
		}
	}
	if f.pg != nil {
		ensureHTTPFixtureScope(f.t, f.pg, scope)
	}
	f.install(scope.Interceptor)
	return sandbox.WithResolver(intercept.WithTargetScope(ctx, scope), f.LookupIPs)
}

func (f *httpPolicyFixture) recorder(tr *traffic.Traffic) {
	f.t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "want CONNECT for the pinned address", http.StatusBadRequest)
			return
		}
		up, err := f.dial(r.Context(), "tcp", r.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer up.Close()
		client, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			f.t.Errorf("fixture upstream hijack: %v", err)
			return
		}
		defer client.Close()
		if _, err := buf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		if err := buf.Flush(); err != nil {
			return
		}
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(up, buf.Reader)
			_ = up.Close()
			close(done)
		}()
		_, _ = io.Copy(client, up)
		_ = client.Close()
		<-done
	}))
	f.t.Cleanup(upstream.Close)
	if err := tr.SetUpstreamProxy(upstream.URL); err != nil {
		f.t.Fatal(err)
	}
	agent.SetSandboxRecordingProxy(tr.ProxyAddr(), tr.PinUpstream)
	f.t.Cleanup(func() { agent.SetSandboxRecordingProxy("", nil) })
}
