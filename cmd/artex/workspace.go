package main

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/artex/server"
)

// Never infer workspace access from a listener alone. Both transports
// require the isolation self-test and sandbox workers, not host execution.
func workspaceAccess(transport, addr, sandboxMode, isolation string, sharedBrowser bool) (server.Option, error) {
	if sandboxMode != sandbox.ModeRequired || isolation != server.IsolationIsolated {
		return nil, errors.New("local workspace requires isolation and ARTEX_SANDBOX=required")
	}
	if transport == "local" {
		// The shared browser runs alongside the panel even in sandbox mode.
		// A native panel would share its trusted loopback with that browser.
		if sharedBrowser {
			return nil, errors.New("native workspace does not support a shared browser")
		}
		if addr != "127.0.0.1:8787" {
			return nil, errors.New("native workspace requires 127.0.0.1:8787")
		}
		return server.WithLocalWorkspace(netip.MustParseAddr("127.0.0.1")), nil
	}
	if transport != "compose" {
		return nil, errors.New("unknown workspace transport")
	}
	// Never infer a trusted peer from a workstation's LAN default route.
	if _, err := os.Stat("/.dockerenv"); err != nil || addr != ":8787" {
		return nil, errors.New("Compose workspace requires the Docker panel on :8787")
	}
	routes, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return nil, err
	}
	peer, err := composeGateway(string(routes))
	if err != nil {
		return nil, err
	}
	return server.WithLocalWorkspace(peer), nil
}

// The default bridge carries the host-published port. The other panel
// networks are internal. Do not trust their members, or all private IPs.
func composeGateway(routes string) (netip.Addr, error) {
	var gateway netip.Addr
	for line := range strings.SplitSeq(routes, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 8 || fields[1] != "00000000" || fields[7] != "00000000" {
			continue
		}
		// The panel's Compose bridge is an Ethernet interface with an
		// active gateway route (RTF_UP | RTF_GATEWAY), never loopback.
		if !strings.HasPrefix(fields[0], "eth") || fields[3] != "0003" {
			return netip.Addr{}, errors.New("unexpected Docker gateway interface or route flags")
		}
		if _, err := strconv.ParseUint(fields[0][3:], 10, 32); err != nil {
			return netip.Addr{}, errors.New("invalid Docker bridge interface")
		}
		n, err := strconv.ParseUint(fields[2], 16, 32)
		if err != nil || gateway.IsValid() {
			return netip.Addr{}, errors.New("invalid or ambiguous Docker gateway")
		}
		var ip [4]byte
		binary.NativeEndian.PutUint32(ip[:], uint32(n))
		gateway = netip.AddrFrom4(ip)
	}
	if !gateway.IsPrivate() {
		return netip.Addr{}, errors.New("no private Docker bridge gateway")
	}
	return gateway, nil
}
