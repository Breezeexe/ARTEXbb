package agent

import (
	"context"
	"net"
	"testing"

	"github.com/Autumn-27/artex/internal/testnet"
	"github.com/Autumn-27/artex/traffic"
)

// registerRealRecordingProxy starts a recording proxy and registers it as the
// panel does at startup (server.NewManager).
func registerRealRecordingProxy(t *testing.T) *traffic.Traffic {
	t.Helper()
	return registerRecordingProxyWithOpen(t, nil)
}

// Change just the last socket opener of this recorder, after target checks.
func registerRecordingProxyWithOpen(t *testing.T, simulatedOpen traffic.DialFunc) *traffic.Traffic {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	tr, err := traffic.Open(t.TempDir(), addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = tr.Start() }()
	t.Cleanup(func() { _ = tr.Close() })
	testnet.WaitListening(t, addr)
	pin := tr.PinUpstream
	if simulatedOpen != nil {
		pin = func(ctx context.Context, local net.Addr, taskID string, dial traffic.PinDial) (func(), error) {
			return tr.PinUpstream(ctx, local, taskID, func(ctx context.Context, network, target string, _ traffic.DialFunc) (net.Conn, error) {
				return dial(ctx, network, target, simulatedOpen)
			})
		}
	}
	SetSandboxRecordingProxy(tr.ProxyAddr(), pin)
	SetRecordingProxyTaskURL(tr.TaskProxyURL)
	t.Cleanup(func() { SetSandboxRecordingProxy("", nil) })
	return tr
}
