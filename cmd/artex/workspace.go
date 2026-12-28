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

// A native listener is not an implicit authorization boundary: untrusted
// executors on the same host could share its loopback interface.
func composeWorkspaceAccess(addr, sandboxMode string) (server.Option, error) {
	if sandboxMode != sandbox.ModeRequired {
		return nil, errors.New("local workspace requires isolated workers (ARTEX_SANDBOX=required)")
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
