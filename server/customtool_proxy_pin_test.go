package server

import "testing"

// A socket pin never authorizes an unchecked forwarding proxy. Keep the
// original rebinding and configuration-change cases as strict no-dial tests.
func TestSandboxHTTPToolOwnProxyDialPinnedToApprovedAddress(t *testing.T) {
	for _, tc := range []struct{ name, rebound string }{
		{"name keeps the approved address", "93.184.216.42"},
		{"in-scope rebound, gate lookup still pinned", "93.184.216.43"},
		{"in-scope rebound seen by the gate too", "93.184.216.43"},
		{"rebound outside the scope", "93.184.217.44"},
		{"rebound to a default-denied address", "169.254.169.254"},
	} {
		t.Run(tc.name, func(t *testing.T) { assertUnverifiedProxyRefused(t, true, "http", tc.rebound, nil) })
	}
}

func TestSandboxHTTPToolOwnProxyStaysPinnedWhenOperatorProxyChangesMidCall(t *testing.T) {
	for _, capture := range []bool{false, true} {
		name := "global proxy set"
		if capture {
			name = "traffic capture turned on"
		}
		t.Run(name, func(t *testing.T) {
			assertUnverifiedProxyRefused(t, true, "http", "93.184.216.43", func(g *gateServer, _ *Task) {
				g.m.mu.Lock()
				defer g.m.mu.Unlock()
				if capture {
					g.m.trafficOn = true
				} else {
					g.m.globalProxy = "http://127.0.0.1:1"
				}
			})
			assertDirectTransportSnapshot(t, func(g *gateServer, _ *Task) {
				g.m.mu.Lock()
				defer g.m.mu.Unlock()
				if capture {
					g.m.trafficOn = true
				} else {
					g.m.globalProxy = "http://127.0.0.1:1"
				}
			})
		})
	}
}

func TestSandboxHTTPToolOwnProxyStaysPinnedWhenGateFlipsMidCall(t *testing.T) {
	for _, on := range []bool{false, true} {
		name := "gate turned off after transport build"
		if on {
			name = "gate restored after transport build"
		}
		t.Run(name, func(t *testing.T) {
			assertUnverifiedProxyRefused(t, true, "http", "93.184.216.43", func(g *gateServer, task *Task) {
				if code, body := g.do(t, "PATCH", "/api/tasks/"+task.ID, `{"target_gate":false}`); code != 200 {
					t.Fatalf("gate off: %d %v", code, body)
				}
				if on {
					if code, body := g.do(t, "PATCH", "/api/tasks/"+task.ID, `{"target_gate":true}`); code != 200 {
						t.Fatalf("gate on: %d %v", code, body)
					}
				}
			})
			assertDirectTransportSnapshot(t, func(g *gateServer, task *Task) {
				if code, body := g.do(t, "PATCH", "/api/tasks/"+task.ID, `{"target_gate":false}`); code != 200 {
					t.Fatalf("gate off: %d %v", code, body)
				}
				if on {
					if code, body := g.do(t, "PATCH", "/api/tasks/"+task.ID, `{"target_gate":true}`); code != 200 {
						t.Fatalf("gate on: %d %v", code, body)
					}
				}
			})
		})
	}
}
