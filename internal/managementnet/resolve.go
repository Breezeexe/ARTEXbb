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
// other. Only a definite "not found" without answers is compatible with a
// single-family host. A malformed answer invalidates the entire lookup.
func LookupBothFamilies(ctx context.Context, lookup func(context.Context, string, string) ([]netip.Addr, error), host string) ([]netip.Addr, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var ip4 []netip.Addr
	var err4 error
	var wg sync.WaitGroup
	wg.Go(func() { ip4, err4 = lookup(ctx, "ip4", host) })
	ip6, err6 := lookup(ctx, "ip6", host)
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateDNSFamily(ip4, err4, true); err != nil {
		return nil, err
	}
	if err := validateDNSFamily(ip6, err6, false); err != nil {
		return nil, err
	}
	if err4 != nil && err6 != nil {
		return nil, err6
	}
	return slices.Concat(ip4, ip6), nil
}

var errIndeterminateDNS = errors.New("indeterminate DNS answer")

func validateDNSFamily(addrs []netip.Addr, err error, ipv4 bool) error {
	if err != nil {
		var dns *net.DNSError
		if !errors.As(err, &dns) || dns == nil || !dns.IsNotFound || dns.IsTemporary || dns.IsTimeout {
			return err
		}
		if len(addrs) != 0 {
			return errIndeterminateDNS
		}
		return nil
	}
	if len(addrs) == 0 {
		return errIndeterminateDNS
	}
	for _, addr := range addrs {
		// A mapped address can be an IPv4 representation or an IPv6 record.
		// Keep it intact for the caller's public-address classification.
		if addr.Zone() != "" || ipv4 && !addr.Unmap().Is4() || !ipv4 && !addr.Is6() {
			return errIndeterminateDNS
		}
	}
	return nil
}
