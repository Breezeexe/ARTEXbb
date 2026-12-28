package testexec

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/sandbox"
)

func TestRunnerOnlyExecutesRegisteredScriptsInWorkspace(t *testing.T) {
	root := t.TempDir()
	r := &Runner{Root: func(string) string { return root }}
	marker := filepath.Join(root, "must-not-exist")
	if _, err := r.Exec(t.Context(), "task", sandbox.ExecRequest{Argv: []string{"bash", "-c", "touch " + marker}, Workdir: "/workspace"}); err == nil {
		t.Fatal("unregistered command ran")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("unexpected marker: %v", err)
	}
	r.Allow("printf fixture")
	for _, dir := range []string{"/tmp", "/workspace/../escape"} {
		if _, err := r.Exec(t.Context(), "task", sandbox.ExecRequest{Argv: []string{"bash", "-c", "printf fixture"}, Workdir: dir}); err == nil {
			t.Fatalf("accepted workspace %s", dir)
		}
	}
	resp, err := r.Exec(context.Background(), "task", sandbox.ExecRequest{Argv: []string{"bash", "-c", "printf fixture"}, Workdir: "/workspace"})
	if err != nil || resp.ExitCode != 0 || resp.Stdout != "fixture" {
		t.Fatalf("registered script: %+v %v", resp, err)
	}
}
