package managementnet

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestLookupBothFamiliesConfirmsNotFound(t *testing.T) {
	missing := &net.DNSError{Err: "no such host", IsNotFound: true}
	temporary := &net.DNSError{Err: "server misbehaving", IsTemporary: true}
	permanent := errors.New("invalid DNS response")
	v4 := netip.MustParseAddr("93.184.216.5")
	v6 := netip.MustParseAddr("2606:4700::5")
	for _, tc := range []struct {
		name       string
		err4, err6 error
		want       []netip.Addr
		wantErr    error
	}{
		{"both answer", nil, nil, []netip.Addr{v4, v6}, nil},
		{"only A", nil, missing, []netip.Addr{v4}, nil},
		{"only AAAA", missing, nil, []netip.Addr{v6}, nil},
		{"neither", missing, missing, nil, missing},
		{"A fails, AAAA empty", temporary, missing, nil, temporary},
		{"A empty, AAAA fails", missing, temporary, nil, temporary},
		{"A answers, AAAA fails", nil, permanent, nil, permanent},
		{"A fails, AAAA answers", permanent, nil, nil, permanent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started4 := make(chan struct{})
			started6 := make(chan struct{})
			lookup := func(_ context.Context, family, _ string) ([]netip.Addr, error) {
				addr, err, started, other := v4, tc.err4, started4, started6
				switch family {
				case "ip4":
				case "ip6":
					addr, err, started, other = v6, tc.err6, started6, started4
				default:
					return nil, errors.New("unexpected combined lookup")
				}
				close(started)
				select {
				case <-other:
				case <-time.After(5 * time.Second):
					return nil, errors.New("families were not queried in parallel")
				}
				if err != nil {
					return nil, err
				}
				return []netip.Addr{addr}, nil
			}
			ips, err := LookupBothFamilies(t.Context(), lookup, "x.example.")
			if !slices.Equal(ips, tc.want) || err != tc.wantErr {
				t.Fatalf("got %v, %v; want %v, %v", ips, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestLookupBothFamiliesRejectsIndeterminateAnswers(t *testing.T) {
	missing := &net.DNSError{Err: "no such host", IsNotFound: true}
	v4 := netip.MustParseAddr("93.184.216.5")
	v6 := netip.MustParseAddr("2606:4700::5")
	for _, tt := range []struct {
		name   string
		family string
		addrs  []netip.Addr
		err    error
	}{
		{name: "empty A", family: "ip4"},
		{name: "empty AAAA", family: "ip6"},
		{name: "A with not found", family: "ip4", addrs: []netip.Addr{v4}, err: missing},
		{name: "AAAA with not found", family: "ip6", addrs: []netip.Addr{v6}, err: missing},
		{name: "partial data with error", family: "ip6", addrs: []netip.Addr{v6}, err: errors.New("incomplete DNS response")},
		{name: "temporary not found", family: "ip6", err: &net.DNSError{IsNotFound: true, IsTemporary: true}},
		{name: "invalid address", family: "ip4", addrs: []netip.Addr{v4, {}}},
		{name: "zoned address", family: "ip6", addrs: []netip.Addr{v6, v6.WithZone("lo")}},
		{name: "IPv6 in A", family: "ip4", addrs: []netip.Addr{v4, v6}},
		{name: "IPv4 in AAAA", family: "ip6", addrs: []netip.Addr{v6, v4}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ips, err := LookupBothFamilies(t.Context(), func(_ context.Context, family, _ string) ([]netip.Addr, error) {
				if family == tt.family {
					return tt.addrs, tt.err
				}
				if family == "ip4" {
					return []netip.Addr{v4}, nil
				}
				return []netip.Addr{v6}, nil
			}, "x.example.")
			if err == nil || len(ips) != 0 {
				t.Fatalf("got %v, %v; want an error and no usable addresses", ips, err)
			}
		})
	}
}

func TestLookupBothFamiliesKeepsMappedIPv4(t *testing.T) {
	mapped := netip.MustParseAddr("::ffff:93.184.216.5")
	for _, family := range []string{"ip4", "ip6"} {
		t.Run(family, func(t *testing.T) {
			ips, err := LookupBothFamilies(t.Context(), func(_ context.Context, queried, _ string) ([]netip.Addr, error) {
				if queried == family {
					return []netip.Addr{mapped}, nil
				}
				return nil, &net.DNSError{IsNotFound: true}
			}, "x.example.")
			if err != nil || !slices.Equal(ips, []netip.Addr{mapped}) {
				t.Fatalf("got %v, %v; want [%s], nil", ips, err, mapped)
			}
		})
	}
}

func TestLookupBothFamiliesRejectsAnswersAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ips, err := LookupBothFamilies(ctx, func(_ context.Context, family, _ string) ([]netip.Addr, error) {
		if family == "ip4" {
			return []netip.Addr{netip.MustParseAddr("93.184.216.5")}, nil
		}
		cancel()
		return nil, &net.DNSError{IsNotFound: true}
	}, "x.example.")
	if !errors.Is(err, context.Canceled) || len(ips) != 0 {
		t.Fatalf("got %v, %v; want no addresses and context cancellation", ips, err)
	}
}
