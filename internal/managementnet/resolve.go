package managementnet

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
)

// LookupBothFamilies asks for A and AAAA separately under the same deadline.
// A combined lookup can mask an error in one family with an answer from the
// other. Only a definite "not found" is compatible with a single-family host.
func LookupBothFamilies(ctx context.Context, lookup func(context.Context, string, string) ([]netip.Addr, error), host string) ([]netip.Addr, error) {
	var ip4 []netip.Addr
	var err4 error
	var wg sync.WaitGroup
	wg.Go(func() { ip4, err4 = lookup(ctx, "ip4", host) })
	ip6, err6 := lookup(ctx, "ip6", host)
	wg.Wait()

	for _, err := range []error{err4, err6} {
		var dns *net.DNSError
		if err != nil && (!errors.As(err, &dns) || !dns.IsNotFound) {
			return nil, err
		}
	}
	switch {
	case err4 != nil:
		return ip6, err6
	case err6 != nil:
		return ip4, nil
	default:
		return slices.Concat(ip4, ip6), nil
	}
}
