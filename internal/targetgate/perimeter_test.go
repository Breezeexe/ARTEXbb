package targetgate_test

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/Autumn-27/artex/internal/targetgate"
)

func TestPerimeterScopeCannotGrantOrChangeAnApproval(t *testing.T) {
	const host = "approved.example.test"
	const port = 443
	ip := netip.MustParseAddr("93.184.216.34")
	other := netip.MustParseAddr("93.184.216.35")
	p := targetgate.Policy{Scope: &targetgate.Scope{
		Domain: func(name string) bool { return name == host },
		CIDRs:  []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")},
	}}
	var queries int
	resolve := func(context.Context, string) ([]netip.Addr, error) {
		queries++
		return []netip.Addr{ip, other}, nil
	}
	for _, name := range []string{"127.0.0.1", "panel.local", "not-approved.example.test"} {
		if ips, err := p.Resolve(t.Context(), name, port, resolve); err == nil || len(ips) != 0 || queries != 0 {
			t.Fatalf("unapproved name %q: err=%v answers=%v queries=%d", name, err, ips, queries)
		}
	}
	answers, err := p.Resolve(t.Context(), host, port, resolve)
	if err != nil || queries != 1 || !slices.Equal(answers, []netip.Addr{ip, other}) {
		t.Fatalf("fixture preflight: %v %v", answers, err)
	}
	if err := p.CheckSocket(t.Context(), host, port, answers, nil); !errors.Is(err, targetgate.ErrUnavailable) {
		t.Fatalf("no gate: %v", err)
	}
	var checks int
	check := func(_ context.Context, authority string, ips []netip.Addr) error {
		checks++
		if authority != "approved.example.test:443" || !slices.Equal(ips, answers) {
			t.Fatal("mismatched authority or incomplete answer")
		}
		if checks == 2 {
			ips[1] = ip
		}
		return nil
	}
	if err := p.CheckSocket(t.Context(), host, port, answers, check); err != nil {
		t.Fatalf("positive control: %v", err)
	}
	if err := p.CheckSocket(t.Context(), host, port, answers, check); !errors.Is(err, targetgate.ErrUnavailable) || answers[1] != other || checks != 2 || queries != 1 {
		t.Fatalf("changed decision: %v, pins=%v, checks=%d queries=%d", err, answers, checks, queries)
	}
}

func TestPerimeterServiceReservationNeverReplacesTargetDNS(t *testing.T) {
	target := []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("93.184.216.35")}
	var queries int
	lookup := func(_ context.Context, name string) ([]netip.Addr, error) {
		queries++
		if name != "service.example.test" {
			t.Fatal("target resolved a second time")
		}
		if queries == 1 {
			return target[1:], nil
		}
		return nil, errors.New("private resolver message")
	}
	for i, want := range []error{targetgate.ErrNonPublic, targetgate.ErrUnavailable} {
		err := targetgate.CheckReserved(t.Context(), "origin.example.test", target, []string{"service.example.test"}, lookup)
		if err != want || queries != i+1 {
			t.Fatalf("reservation %d: got %v queries=%d", i, err, queries)
		}
	}
}

func TestPerimeterReservedIDNRefusedBeforeDNS(t *testing.T) {
	var calls int
	lookup := func(context.Context, string) ([]netip.Addr, error) {
		calls++
		return []netip.Addr{netip.MustParseAddr("93.184.216.36")}, nil
	}
	for _, pair := range [][2]string{{"BÜCHER.example.", "xn--bcher-kva.example"}, {"xn--bcher-kva.example", "bücher.example"}} {
		err := targetgate.CheckReserved(t.Context(), pair[0], nil, []string{pair[1]}, lookup)
		if !errors.Is(err, targetgate.ErrNonPublic) || calls != 0 {
			t.Errorf("same service name: err=%v DNS=%d", err, calls)
		}
	}
}
