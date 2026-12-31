package codexaccount

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
)

// The account process does not inherit panel secrets, the project working
// directory or the user's existing Codex configuration and login via HOME.
func launch(authDir string, owner int64) (io.ReadWriteCloser, error) {
	home, err := os.MkdirTemp("", "artex-codex-")
	if err != nil {
		return nil, err
	}
	codeHome, store := home, "ephemeral"
	release := func() {}
	if authDir != "" {
		cache, err := openAuth(authDir, owner)
		if err != nil {
			os.RemoveAll(home)
			return nil, err
		}
		codeHome, store, release = cache.home, "file", cache.close
	}
	cmd := exec.Command("codex", "app-server", "--listen", "stdio://", "--strict-config",
		"-c", `cli_auth_credentials_store="`+store+`"`, "-c", `forced_login_method="chatgpt"`,
		"-c", `model_provider="openai"`, "-c", "check_for_update_on_startup=false",
		"-c", "analytics.enabled=false", "-c", "feedback.enabled=false")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + codeHome, "RUST_LOG=off",
		"PATH=" + filepath.Dir(cmd.Path) + ":/usr/local/bin:/usr/bin:/bin"}
	// Never relay stderr, RPC payloads or process errors to the application log.
	in, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(home)
		release()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		in.Close()
		os.RemoveAll(home)
		release()
		return nil, err
	}
	return &process{Reader: out, Writer: in, home: codeHome, store: store, stop: sync.OnceFunc(func() {
		in.Close()
		out.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		release()
		os.RemoveAll(home)
	})}, nil
}

type process struct {
	io.Reader
	io.Writer
	stop        func()
	home, store string
}

func (p *process) CodexHome() string       { return p.home }
func (p *process) CredentialStore() string { return p.store }

func (p *process) Close() error { p.stop(); return nil }

type rpc struct {
	revoked      atomic.Bool
	closed       atomic.Bool
	revocationMu sync.Mutex
	onRevoke     func()
	input        chan rpcMessage
	output       *json.Encoder
	id           int
	close        func()
	tools        *academyTools
	home, store  string
}

type rpcMessage struct {
	message message
	err     error
}

func newRPC(stream io.ReadWriteCloser) *rpc {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(nil, 4<<20)
	done := make(chan struct{})
	c := &rpc{id: -1, input: make(chan rpcMessage), output: json.NewEncoder(stream), store: "ephemeral"}
	c.close = sync.OnceFunc(func() { c.closed.Store(true); c.markRevoked(); close(done); _ = stream.Close() })
	if process, ok := stream.(interface {
		CodexHome() string
		CredentialStore() string
	}); ok {
		c.home = process.CodexHome()
		c.store = process.CredentialStore()
	}
	// Only this reader touches the scanner. The active operation still owns
	// every protocol decision and write, including turn interruption.
	go func() {
		defer close(c.input)
		for {
			var m message
			err := error(nil)
			if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &m) != nil {
				err = errTransport
			}
			select {
			case c.input <- rpcMessage{m, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

var (
	errTransport = errors.New("Codex connection lost")
	errRPC       = errors.New("Codex request failed")
)

type message struct {
	ID                    json.RawMessage
	Method                string
	Params, Result, Error json.RawMessage
	item                  struct {
		ThreadID, TurnID string
		Item             struct{ Type, Text string }
	}
}

// Notifications can arrive before an RPC acknowledgement or during cleanup.
// Apply the same no-tools contract to every message on this dedicated stream.
func (c *rpc) next() (message, error) {
	return c.nextContext(context.Background())
}

func (c *rpc) nextContext(ctx context.Context) (message, error) {
	if err := ctx.Err(); err != nil {
		return message{}, err
	}
	var incoming rpcMessage
	select {
	case value, ok := <-c.input:
		if !ok {
			return message{}, errTransport
		}
		incoming = value
	case <-ctx.Done():
		return message{}, ctx.Err()
	}
	if incoming.err != nil {
		return message{}, incoming.err
	}
	m := incoming.message
	// This dedicated diagnostic stream never accepts a response from a
	// replacement model, including rerouting before the turn acknowledgement.
	if m.Method == "model/rerouted" {
		return message{}, errTransport
	}
	if m.Method == "item/started" || m.Method == "item/completed" {
		if json.Unmarshal(m.Params, &m.item) != nil {
			return message{}, errTransport
		}
		switch m.item.Item.Type {
		case "userMessage", "reasoning", "agentMessage":
		case "dynamicToolCall":
			if c.tools == nil || c.tools.observe(m) != nil {
				return message{}, errTransport
			}
		default:
			return message{}, errTransport
		}
	}
	return m, nil
}

// Each connection has only one outstanding request. Server-initiated requests
// (including approvals) are not supported. Never propagate raw JSON errors.
func (c *rpc) call(method string, params, result any, notify func(message)) error {
	c.id++
	if c.output.Encode(map[string]any{"method": method, "params": params, "id": c.id}) != nil {
		return errTransport
	}
	for {
		m, err := c.next()
		if err != nil {
			return err
		}
		if m.ID != nil && m.Method == "item/tool/call" && c.tools != nil {
			if c.tools.enqueue(m) != nil {
				return errTransport
			}
			continue
		}
		if m.ID == nil && m.Method != "" {
			if notify != nil {
				notify(m)
			}
			continue
		}
		if m.Method != "" || m.ID == nil || string(m.ID) != strconv.Itoa(c.id) {
			return errTransport
		}
		if len(m.Error) > 0 {
			return errRPC
		}
		if json.Unmarshal(m.Result, result) != nil {
			return errTransport
		}
		return nil
	}
}

func (c *rpc) initialize() error {
	var init struct{ UserAgent, CodexHome string }
	err := c.call("initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "artex_bb", "version": "1.0.0"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, &init, nil)
	if err != nil || init.UserAgent == "" || (c.home != "" && init.CodexHome != c.home) || c.output.Encode(map[string]string{"method": "initialized"}) != nil {
		return errTransport
	}
	// Machine-managed requirements can override command-line settings. Check
	// the effective config before asking the operator to authorize anything.
	var effective struct {
		Config struct {
			Store          string                     `json:"cli_auth_credentials_store"`
			Method         string                     `json:"forced_login_method"`
			Provider       string                     `json:"model_provider"`
			ChatGPTBaseURL string                     `json:"chatgpt_base_url"`
			OpenAIBaseURL  string                     `json:"openai_base_url"`
			Providers      map[string]json.RawMessage `json:"model_providers"`
		}
	}
	if c.call("config/read", struct{}{}, &effective, nil) != nil {
		return errTransport
	}
	// This is an operator service, not an agent transport. Do not accept
	// redirected account traffic, provider overrides or custom API gateways.
	cfg := effective.Config
	if cfg.Store != c.store || cfg.Method != "chatgpt" || cfg.Provider != "openai" ||
		cfg.ChatGPTBaseURL != "https://chatgpt.com/backend-api/" || cfg.OpenAIBaseURL != "" || cfg.Providers["openai"] != nil {
		return errTransport
	}
	return nil
}

func (c *rpc) bindInvalidator(f func()) {
	c.revocationMu.Lock()
	c.onRevoke = f
	revoked := c.revoked.Load()
	c.revocationMu.Unlock()
	if revoked && f != nil {
		f()
	}
}
func (c *rpc) markRevoked() {
	if c.revoked.Swap(true) {
		return
	}
	c.revocationMu.Lock()
	f := c.onRevoke
	c.revocationMu.Unlock()
	if f != nil {
		f()
	}
}
