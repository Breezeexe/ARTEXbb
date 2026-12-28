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
