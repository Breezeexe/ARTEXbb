package server

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/artex/traffic"
)

// browserProxyForTask returns a browser proxy listener dedicated to one task,
// or nil when there is no task. A task may not fall back to an unchecked
// browser connection if its policy proxy is unavailable.
func (s *Server) browserProxyForTask(taskID string) (*traffic.BrowserProxy, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || taskID == "0" {
		return nil, nil
	}
	if s == nil || s.m == nil || s.m.traffic == nil || !s.m.TrafficEnabled() {
		return nil, fmt.Errorf("browser egress denied: task policy proxy unavailable")
	}
	if s.m.taskStopBlocked(taskID) {
		return nil, fmt.Errorf("browser egress denied: task stopped")
	}
	bp, err := traffic.StartBrowserProxy(traffic.BrowserProxyConfig{
		Traffic:     s.m.traffic,
		TaskID:      taskID,
		Dial:        s.m.browserTaskPinDial(taskID),
		NoiseFilter: s.m.browserTaskNoiseFilter(taskID),
		// Direct Chromium rejects userinfo in --proxy-server; it authenticates
		// by reaching this task-dedicated loopback listener on its bare URL.
		AllowUnauthenticated: true,
	})
	if err != nil {
		return nil, err
	}
	return bp, nil
}

func parseRetestTaskID(taskID string) (int64, bool) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(taskID), "retest-")
	if !ok || raw == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, false
	}
	return id, true
}

func (m *Manager) browserRetestDialContext(ctx context.Context, convID int64, taskID string) (srcTaskID string, scope intercept.TargetScope, err error) {
	if m == nil || m.pg == nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: task store unavailable")
	}
	retest, err := m.pg.FindingRetestForConversation(ctx, convID)
	if err != nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: load retest %s: %w", taskID, err)
	}
	if retest == nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: retest %s not found", taskID)
	}
	finding, err := m.pg.GetFinding(retest.FindingID)
	if err != nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: load retest finding: %w", err)
	}
	if finding == nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: retest finding not found")
	}
	conv, err := m.pg.GetConversation(convID)
	if err != nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: load retest conversation: %w", err)
	}
	if conv == nil {
		return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: retest conversation not found")
	}
	if finding.TaskID != nil && *finding.TaskID > 0 {
		srcTaskID = strconv.FormatInt(*finding.TaskID, 10)
		if m.taskStopBlocked(srcTaskID) {
			return "", intercept.TargetScope{}, fmt.Errorf("browser egress denied: task stopped")
		}
	}
	gate := conv.TargetGate
	scope = intercept.TargetScope{
		ConversationID: convID,
		Enabled:        func() bool { return gate },
		Interceptor:    m.interceptor,
	}
	if srcTaskID != "" {
		scope.PolicyCheck = m.interceptor.TaskPolicyCheck(srcTaskID)
	}
	return srcTaskID, scope, nil
}

// browserTaskPinDial is the upstream policy decision for every target a
// task's (or finding retest's) browser opens through the recording proxy. It
// applies the task's sandbox egress policy when ARTEX_SANDBOX=required and the
// task/conversation TargetGate for every browser hop, and refuses
// localhost/platform/LLM hosts outright so a rendered SPA request, XHR or
// WebSocket handshake cannot reach panel-local services or an LLM gateway.
func (m *Manager) browserTaskPinDial(taskID string) traffic.PinDial {
	taskID = strings.TrimSpace(taskID)
	return func(ctx context.Context, network, target string, open traffic.DialFunc) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(target)
		if err != nil {
			return nil, fmt.Errorf("browser egress denied: invalid target address")
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("browser egress denied: invalid target port")
		}
		host, public := intercept.ExternalHost(host)
		if !public {
			return nil, fmt.Errorf("browser egress denied: destination is a local or platform host, or is not a valid external host")
		}
		if m == nil {
			return nil, fmt.Errorf("browser egress denied: task manager unavailable")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		if m.taskStopBlocked(taskID) {
			return nil, fmt.Errorf("browser egress denied: task stopped")
		}
		var (
			scopeTaskID string
			scope       intercept.TargetScope
		)
		if convID, isRetest := parseRetestTaskID(taskID); isRetest {
			scopeTaskID, scope, err = m.browserRetestDialContext(ctx, convID, taskID)
			if err != nil {
				return nil, err
			}
		} else {
			task, ok := m.Task(taskID)
			if !ok || task == nil {
				return nil, fmt.Errorf("browser egress denied: task %s not found", taskID)
			}
			scopeTaskID = taskID
			scope = task.targetScope(0)
		}
		if err := scope.CheckPolicy(ctx); err != nil {
			return nil, fmt.Errorf("browser egress denied: %w", err)
		}
		if open == nil {
			return nil, fmt.Errorf("browser egress denied: upstream transport unavailable")
		}
		ctx = intercept.WithTargetScope(ctx, scope)
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		if agent.SandboxRequired() {
			// The sandbox supplies an already resolved answer, so authorize DNS
			// before its resolver runs. Direct dials already do this in Target Gate.
			if _, err := netip.ParseAddr(host); err != nil {
				if err := intercept.PrepareTargetLookup(ctx, "Browser", host, port); err != nil {
					return nil, fmt.Errorf("browser egress denied: %w", err)
				}
			}
			var info agent.SandboxRunInfo
			if scopeTaskID != "" {
				info, err = taskSandboxRunInfoChecked(m.pg, m.dir, scopeTaskID)
				if err != nil {
					return nil, fmt.Errorf("browser egress denied: %w", err)
				}
			} else {
				info = agent.SandboxRunInfo{TaskID: taskID}
			}
			sbCtx := agent.WithSandboxRunInfo(ctx, info)
			pol := agent.SandboxEgressPolicy(sbCtx)
			pinnedIP, answers, err := pol.CheckAddresses(sbCtx, host, port, "browser")
			if err != nil {
				return nil, fmt.Errorf("browser egress denied: %w", err)
			}
			ctx = intercept.WithSandboxDestination(sbCtx, host, port, pinnedIP, answers)
			addr = netip.AddrPortFrom(pinnedIP, uint16(port)).String()
		}
		return intercept.PinnedDialerVia("Browser", true, open)(ctx, network, addr)
	}
}

func (m *Manager) browserTaskNoiseFilter(taskID string) func(host, path string) bool {
	return func(host, path string) bool {
		if strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(host), "."), "www.google.com") && path == "" {
			scopeTaskID := taskID
			if convID, isRetest := parseRetestTaskID(taskID); isRetest {
				scopeTaskID = ""
				if m != nil && m.pg != nil {
					if r, err := m.pg.FindingRetestForConversation(context.Background(), convID); err == nil && r != nil {
						if f, err := m.pg.GetFinding(r.FindingID); err == nil && f != nil && f.TaskID != nil && *f.TaskID > 0 {
							scopeTaskID = strconv.FormatInt(*f.TaskID, 10)
						}
					}
				}
			}
			if scopeTaskID != "" && m.browserTaskScopeAllowsHost(scopeTaskID, host) {
				return false
			}
		}
		return traffic.IsChromiumBackgroundNoise(host, path)
	}
}

func (m *Manager) browserTaskScopeAllowsHost(taskID, host string) bool {
	if m == nil {
		return false
	}
	info, err := taskSandboxRunInfoChecked(m.pg, m.dir, strings.TrimSpace(taskID))
	if err != nil {
		return false
	}
	pol, err := sandbox.NewEgressPolicy(info.TaskID, info.ScopeDomains, info.ScopeCIDRs, nil)
	if err != nil {
		return false
	}
	return pol.HostInScope(host)
}
