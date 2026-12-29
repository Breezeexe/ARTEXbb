package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/mcphttp"
	"github.com/Autumn-27/norma/mcp"
	actool "github.com/Autumn-27/norma/tool"
)

// mcpClient is the shared surface of a connected MCP server (stdio, Streamable HTTP,
// or legacy SSE),
// so tools/list and cleanup are handled uniformly regardless of transport.
type mcpClient interface {
	Tools(context.Context) ([]actool.CoreTool, error)
	Close() error
}

var errTaskStdioUnconfined = errors.New("mcp: task stdio requires isolated egress enforcement")

// connectMCP only handles task operations. A local subprocess cannot
// inherit the panel's HTTP gate; only the isolated runner can confine it.
func connectMCP(ctx context.Context, m *db.MCPServer, priv ExecPrivilege) (mcpClient, error) {
	if sandboxBlocksStdioMCP(m) {
		return connectTaskMCP(ctx, m)
	}
	if m.Transport == "stdio" || m.Transport == "" {
		return nil, errTaskStdioUnconfined
	}
	scope, _ := intercept.TargetScopeFromContext(ctx)
	if (m.Transport == "http" || m.Transport == "sse") && scope.Interceptor == nil {
		return nil, fmt.Errorf("mcp: service inventory unavailable")
	}
	// Scoped HTTP/SSE clients enforce Target Gate and the service inventory
	// at the connection boundary. Discovery uses a separate service callback.
	return connectCheckedMCP(ctx, m, priv, nil)
}

func connectCheckedMCP(ctx context.Context, m *db.MCPServer, priv ExecPrivilege, check mcphttp.ServiceCheck) (mcpClient, error) {
	switch m.Transport {
	case "stdio":
		return connectLocalStdioMCP(ctx, m, priv)
	case "http":
		if m.URL == "" {
			return nil, fmt.Errorf("http transport is missing a URL")
		}
		// env map doubles as HTTP headers (e.g. Authorization).
		return mcphttp.New(ctx, check, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure, m.TimeoutSeconds)
	case "sse":
		if m.URL == "" {
			return nil, fmt.Errorf("sse transport is missing a URL")
		}
		return mcphttp.NewSSE(ctx, check, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure)
	default:
		return nil, fmt.Errorf("unknown transport %q", m.Transport)
	}
}

// sandboxBlocksStdioMCP reports whether this stdio MCP must not run on the
// panel. In ARTEX_SANDBOX=required the panel never starts agent-controlled
// local processes: task stdio calls go to the runner; global discovery has no
// task workspace and stays refused. HTTP and SSE are platform-owned transports and
// keep their existing checks.
func sandboxBlocksStdioMCP(m *db.MCPServer) bool {
	return agent.SandboxRequired() && (m.Transport == "" || m.Transport == "stdio")
}

// connectPreparedSharedBrowserMCP is the sole exception to the required-mode
// panel stdio ban. It accepts only the seeded Playwright MCP after its arguments
// have been rewritten to an authenticated loopback CDP endpoint by
// prepareSharedBrowserMCP. Browser calls are still wrapped by sharedBrowserTool,
// which applies task-scope checks and the shared-browser operator gate.
func connectPreparedSharedBrowserMCP(ctx context.Context, m *db.MCPServer, priv ExecPrivilege) (mcpClient, error) {
	if !isPreparedSharedBrowserMCP(m) {
		return nil, fmt.Errorf("refusing to start a panel shared-browser MCP without its authenticated loopback CDP endpoint")
	}
	return connectLocalStdioMCP(ctx, m, priv)
}

// connectLocalStdioMCP is reserved for panel discovery and prepared
// browser services. It is not a fallback for arbitrary task processes.
func connectLocalStdioMCP(ctx context.Context, m *db.MCPServer, priv ExecPrivilege) (mcpClient, error) {
	if m == nil || m.Command == "" {
		return nil, fmt.Errorf("stdio transport is missing a command")
	}
	command, args, err := execDropCommand(priv, m.Command, jsonStrSlice(m.Args))
	if err != nil {
		return nil, err
	}
	return mcp.NewStdioClient(ctx, m.Name, command, withExecKeep(priv, jsonStrMap(m.Env)), args...)
}

// discoverAndCacheMCP connects to one MCP, lists its tools, and persists the tool
// names to mcp_tools_cache so the UI shows them without a live connection.
func (s *Server) discoverAndCacheMCP(ctx context.Context, m *db.MCPServer) error {
	if sandboxBlocksStdioMCP(m) {
		return fmt.Errorf("stdio MCP servers are not started on the panel while ARTEX_SANDBOX=required; configure an administrator MCP runtime profile on the runner; discovery takes place in a task")
	}
	// Discovery has no task scope, but it shares the server's service reservations.
	cl, err := connectCheckedMCP(ctx, m, s.execPriv, s.m.interceptor.CheckServiceDestination)
	if err != nil {
		_ = s.m.pg.UpdateMCPHealth(m.ID, false, err.Error())
		return err
	}
	defer cl.Close()
	ts, err := cl.Tools(ctx)
	if err != nil {
		_ = s.m.pg.UpdateMCPHealth(m.ID, false, err.Error())
		return err
	}
	_ = s.m.pg.UpdateMCPHealth(m.ID, true, "")
	tools := make([]db.MCPTool, 0, len(ts))
	for _, t := range activeMCPTools(ts) {
		tools = append(tools, db.MCPTool{Name: t.Name(), Description: t.Description()})
	}
	if err := s.m.pg.SaveMCPTools(m.ID, tools); err != nil {
		return err
	}
	log.Printf("[mcp] %s discovered %d tools and cached them", m.Name, len(tools))
	return nil
}

// discoverEmptyMCPsOnStartup fills the tool cache for any enabled MCP that has none
// yet (notably the seeded browser MCP on first run). Runs sequentially in one
// goroutine so we never spawn many stdio servers at once, and never blocks
// startup. Best-effort: a failure leaves the cache empty to retry next start.
func (s *Server) discoverEmptyMCPsOnStartup() {
	servers, err := s.m.pg.ListMCP()
	if err != nil {
		log.Printf("[mcp] startup auto-discovery: failed to read the list: %v", err)
		return
	}
	for _, m := range servers {
		if !m.Enabled || len(m.Tools) > 0 || sandboxBlocksStdioMCP(m) {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
		if err := s.discoverAndCacheMCP(ctx, m); err != nil {
			log.Printf("[mcp] startup auto-discovery of %s failed: %v", m.Name, err)
		}
		cancel()
	}
}
