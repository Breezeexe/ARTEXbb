package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestComposeWorkspaceLoopbackOnly(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("Docker CLI unavailable")
	}
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("Docker Compose unavailable")
	}
	for _, desktop := range []bool{false, true} {
		t.Run(fmt.Sprintf("desktop=%t", desktop), func(t *testing.T) { checkComposeWorkspace(t, desktop) })
	}
}

func checkComposeWorkspace(t *testing.T, desktop bool) {
	args := []string{"compose", "--env-file", "/dev/null", "-f", "../../docker-compose.yml"}
	if desktop {
		args = append(args, "-f", "../../docker-compose.desktop.yml")
	}
	cmd := exec.Command("docker", append(args, "config", "--format", "json")...)
	cmd.Env = append(os.Environ(), "ARTEX_BIND_ADDR=0.0.0.0", "POSTGRES_PASSWORD=fixture", "ARTEX_RUNNER_TOKEN=fixture",
		"ARTEX_FRAME_ANCESTORS=https://example.invalid", "ARTEX_TRUSTED_PROXIES=10.0.0.0/8")
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Services map[string]struct {
			Ports []struct {
				Host      string `json:"host_ip"`
				Target    int
				Published string
			}
			Command     []string
			Environment map[string]string
		}
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	panel := cfg.Services["artex"]
	if panel.Environment["ARTEX_FRAME_ANCESTORS"] != "" || panel.Environment["ARTEX_TRUSTED_PROXIES"] != "" {
		t.Fatal("panel inherited non-local deployment settings")
	}
	if !slices.Contains(panel.Command, "-workspace=compose") {
		t.Fatal("no local workspace transport")
	}
	var published int
	for _, port := range panel.Ports {
		if port.Target == 8787 {
			if port.Host != "127.0.0.1" || port.Published != "8787" {
				t.Fatalf("published on %s:%s, want 127.0.0.1:8787", port.Host, port.Published)
			}
			published++
		}
	}
	if published != 1 {
		t.Fatalf("got %d published workspace ports", published)
	}
}

func TestWorkspaceRequiresIsolatedIngress(t *testing.T) {
	const local = "127.0.0.1:8787"
	for _, tc := range []struct{ transport, addr, sandbox, isolation string }{
		{"compose", ":8787", "off", "isolated"},
		{"compose", ":8787", "", "isolated"},
		{"compose", local, "required", "isolated"},
		{"compose", ":8787", "required", "degraded"},
		{"local", ":8787", "required", "isolated"},
		{"local", local, "off", "isolated"},
		{"local", local, "required", "degraded"},
		{"unknown", local, "required", "isolated"},
	} {
		if _, err := workspaceAccess(tc.transport, tc.addr, tc.sandbox, tc.isolation, false); err == nil {
			t.Errorf("accepted %+v for automatic operator sessions", tc)
		}
	}
	if _, err := workspaceAccess("local", local, "required", "isolated", true); err == nil {
		t.Fatal("a panel-side browser would share the native operator's loopback")
	}
	if _, err := workspaceAccess("local", local, "required", "isolated", false); err != nil {
		t.Fatal(err)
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
	for _, routes := range []string{"", bridge + bridge, row([4]byte{203, 0, 113, 1}), "eth0 00000000 xx 0003 0 0 0 00000000",
		strings.Replace(bridge, "eth0", "lo", 1), strings.Replace(bridge, "0003", "0002", 1), strings.Replace(bridge, "0003", "0001", 1)} {
		if _, err := composeGateway(routes); err == nil {
			t.Error("trusted a missing, ambiguous or invalid bridge")
		}
	}
}
