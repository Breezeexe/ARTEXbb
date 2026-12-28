package codexaccount

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// The account process has no access to the panel's environment, provider
// profiles, project instructions, or the user's existing Codex login via HOME.
func launch() (io.ReadWriteCloser, error) {
	home, err := os.MkdirTemp("", "artex-codex-")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("codex", "app-server", "--listen", "stdio://", "--strict-config",
		"-c", `cli_auth_credentials_store="ephemeral"`, "-c", `forced_login_method="chatgpt"`,
		"-c", `model_provider="openai"`, "-c", "check_for_update_on_startup=false",
		"-c", "analytics.enabled=false", "-c", "feedback.enabled=false")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + home, "RUST_LOG=off",
		"PATH=" + filepath.Dir(cmd.Path) + ":/usr/local/bin:/usr/bin:/bin"}
	// Never relay stderr, RPC payloads or process errors to the application log.
	in, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(home)
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		in.Close()
		os.RemoveAll(home)
		return nil, err
	}
	return &process{Reader: out, Writer: in, stop: sync.OnceFunc(func() {
		in.Close()
		out.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		os.RemoveAll(home)
	})}, nil
}

type process struct {
	io.Reader
	io.Writer
	stop func()
}

func (p *process) Close() error { p.stop(); return nil }

type rpc struct {
	input  *bufio.Scanner
	output *json.Encoder
	id     int
	close  func()
}

func newRPC(stream io.ReadWriteCloser) *rpc {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(nil, 4<<20)
	return &rpc{id: -1, input: scanner, output: json.NewEncoder(stream), close: sync.OnceFunc(func() { _ = stream.Close() })}
}

var (
	errTransport = errors.New("Codex connection lost")
	errRPC       = errors.New("Codex request failed")
)

type message struct {
	ID                    *int
	Method                string
	Params, Result, Error json.RawMessage
}

// Each connection has only one outstanding request. Server-initiated requests
// (including approvals) are not supported. Never propagate raw JSON errors.
func (c *rpc) call(method string, params, result any, notify func(message)) error {
	c.id++
	if c.output.Encode(map[string]any{"method": method, "params": params, "id": c.id}) != nil {
		return errTransport
	}
	for c.input.Scan() {
		var m message
		if json.Unmarshal(c.input.Bytes(), &m) != nil {
			return errTransport
		}
		if m.ID == nil && m.Method != "" {
			if notify != nil {
				notify(m)
			}
			continue
		}
		if m.Method != "" || m.ID == nil || *m.ID != c.id {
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
	return errTransport
}

func (c *rpc) initialize() error {
	var init struct{ UserAgent string }
	err := c.call("initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "artex_bb", "version": "1.0.0"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, &init, nil)
	if err != nil || init.UserAgent == "" || c.output.Encode(map[string]string{"method": "initialized"}) != nil {
		return errTransport
	}
	// Machine-managed requirements can override command-line settings. Check
	// the effective config before asking the operator to authorize anything.
	var effective struct {
		Config struct {
			Store    string `json:"cli_auth_credentials_store"`
			Method   string `json:"forced_login_method"`
			Provider string `json:"model_provider"`
		}
	}
	if c.call("config/read", struct{}{}, &effective, nil) != nil ||
		effective.Config.Store != "ephemeral" || effective.Config.Method != "chatgpt" || effective.Config.Provider != "openai" {
		return errTransport
	}
	return nil
}
