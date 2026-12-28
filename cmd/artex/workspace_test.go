package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"testing"
)

func TestComposeWorkspaceLoopbackOnly(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("Docker CLI unavailable")
	}
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("Docker Compose unavailable")
	}
	cmd := exec.Command("docker", "compose", "--env-file", "/dev/null", "-f", "../../docker-compose.yml", "config", "--format", "json")
	cmd.Env = append(os.Environ(), "ARTEX_BIND_ADDR=0.0.0.0", "POSTGRES_PASSWORD=fixture", "ARTEX_RUNNER_TOKEN=fixture")
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Services map[string]struct {
			Ports []struct {
				Host   string `json:"host_ip"`
				Target int
			}
			Command []string
		}
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	panel := cfg.Services["artex"]
	if !slices.Contains(panel.Command, "-compose-workspace") {
		t.Fatal("no local workspace transport")
	}
	var published int
	for _, port := range panel.Ports {
		if port.Target == 8787 {
			if port.Host != "127.0.0.1" {
				t.Fatalf("published on %q, want loopback", port.Host)
			}
			published++
		}
	}
	if published != 1 {
		t.Fatalf("got %d published workspace ports", published)
	}
}

func TestWorkspaceRequiresIsolatedComposeIngress(t *testing.T) {
	for _, tc := range []struct{ addr, mode string }{
		{":8787", "off"}, {":8787", ""}, {"127.0.0.1:8787", "required"}, {":9090", "required"},
	} {
		if _, err := composeWorkspaceAccess(tc.addr, tc.mode); err == nil {
			t.Errorf("accepted %+v for automatic operator sessions", tc)
		}
	}
}

func TestWorkspaceRefusesAmbiguousBridges(t *testing.T) {
	// /proc/net/route uses native byte order.
	row := func(ip [4]byte) string {
		return fmt.Sprintf("eth0 00000000 %08X 0003 0 0 0 00000000 0 0 0\n", binary.NativeEndian.Uint32(ip[:]))
	}
	bridge := row([4]byte{172, 21, 0, 1})
	if got, err := composeGateway(bridge); err != nil || got.String() != "172.21.0.1" {
		t.Fatalf("Docker peer = %v, %v", got, err)
	}
	for _, routes := range []string{"", bridge + bridge, row([4]byte{203, 0, 113, 1}), "eth0 00000000 xx 0003 0 0 0 00000000"} {
		if _, err := composeGateway(routes); err == nil {
			t.Error("trusted a missing, ambiguous or invalid bridge")
		}
	}
}
