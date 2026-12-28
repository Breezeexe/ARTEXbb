// Package testexec supplies a scripted runner backend for lifecycle tests.
// It is not a sandbox and is never wired into the application. Only exact
// commands registered by a test may execute; containment is tested separately
// by the real Docker/runner suites.
package testexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/sandbox"
)

type execution struct {
	task, id string
	cancel   context.CancelFunc
	done     chan struct{}
}

type Runner struct {
	Root      func(string) string
	Configure func(context.Context, string, sandbox.ExecRequest) ([]string, func())
	mu        sync.Mutex
	allowed   map[string]bool
	running   map[*execution]bool
}

func (r *Runner) Allow(commands ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.allowed == nil {
		r.allowed = map[string]bool{}
	}
	for _, command := range commands {
		r.allowed[command] = true
	}
}

func (r *Runner) Exec(ctx context.Context, task string, req sandbox.ExecRequest) (sandbox.ExecResponse, error) {
	r.mu.Lock()
	allowed := len(req.Argv) == 3 && req.Argv[0] == "bash" && req.Argv[1] == "-c" && r.allowed[req.Argv[2]]
	r.mu.Unlock()
	if !allowed {
		return sandbox.ExecResponse{}, errors.New("unregistered command in scripted test runner")
	}
	root := filepath.Clean(r.Root(task))
	if !filepath.IsAbs(root) {
		return sandbox.ExecResponse{}, errors.New("test workspace must be absolute")
	}
	rel := strings.TrimPrefix(req.Workdir, "/workspace")
	if req.Workdir != "/workspace" && !strings.HasPrefix(req.Workdir, "/workspace/") {
		return sandbox.ExecResponse{}, errors.New("invalid test workspace")
	}
	dir := filepath.Join(root, filepath.FromSlash(rel))
	within, err := filepath.Rel(root, dir)
	if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
		return sandbox.ExecResponse{}, errors.New("workspace escape")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return sandbox.ExecResponse{}, err
	}
	duration := time.Duration(req.TimeoutMS) * time.Millisecond
	if duration <= 0 {
		duration = 2 * time.Minute
	}
	run, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	ex := &execution{task: task, id: req.ExecID, cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	if r.running == nil {
		r.running = map[*execution]bool{}
	}
	r.running[ex] = true
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.running, ex); close(ex.done); r.mu.Unlock() }()
	cmd := exec.CommandContext(run, "bash", "-c", req.Argv[2])
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "TMPDIR=" + root}
	for k, v := range req.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if r.Configure != nil {
		env, clean := r.Configure(run, task, req)
		cmd.Env = append(cmd.Env, env...)
		defer clean()
	}
	configureProcess(cmd)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	started := time.Now()
	err = cmd.Run()
	resp := sandbox.ExecResponse{Stdout: out.String(), Stderr: stderr.String(), DurationMS: time.Since(started).Milliseconds()}
	if run.Err() != nil {
		return resp, run.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return resp, fmt.Errorf("fixture command: %w", err)
		}
		resp.ExitCode = exit.ExitCode()
	}
	return resp, nil
}

func (r *Runner) stop(ctx context.Context, task, id string) error {
	r.mu.Lock()
	var waits []chan struct{}
	for ex := range r.running {
		if ex.task == task && (id == "" || ex.id == id) {
			ex.cancel()
			waits = append(waits, ex.done)
		}
	}
	r.mu.Unlock()
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
func (r *Runner) CancelExec(ctx context.Context, task, id string) error { return r.stop(ctx, task, id) }
func (r *Runner) Kill(ctx context.Context, task string) (sandbox.KillResponse, error) {
	err := r.stop(ctx, task, "")
	return sandbox.KillResponse{Killed: err == nil}, err
}
func (r *Runner) Delete(ctx context.Context, task string) (sandbox.DeleteResponse, error) {
	err := r.stop(ctx, task, "")
	return sandbox.DeleteResponse{Deleted: err == nil}, err
}
func (r *Runner) Health(context.Context) (sandbox.HealthResponse, error) {
	return sandbox.HealthResponse{OK: true, Docker: true}, nil
}
