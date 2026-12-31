package intercept

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/managementnet"
	"github.com/Autumn-27/artex/internal/targetgate"
)

// ValidateExemptionHost checks the normalized user-supplied host. Stored
// exemptions are rechecked at use, including every answer to a DNS lookup.
func ValidateExemptionHost(host string) error {
	_, err := exemptionHost(host)
	return err
}

func exemptionHost(raw string) (string, error) {
	kind, host, ok := normalizeHost(raw, true)
	if !ok || kind == TargetCIDR || kind == TargetDomain && !validHostname(host) {
		return "", fmt.Errorf("%w: expected an exact host name or IP address", ErrInvalidExemption)
	}
	if kind == TargetIP {
		addr, err := netip.ParseAddr(host)
		if err != nil {
			return "", ErrInvalidExemption
		}
		blocked, err := managementnet.IsNonPublicChecked(addr)
		if err != nil {
			return "", errors.New("local interface inventory unavailable")
		}
		if !blocked {
			return host, nil
		}
	} else if kind == TargetDomain && !managementnet.IsInternalName(host) {
		return host, nil
	}
	return "", fmt.Errorf("%w: %s", ErrInvalidExemption, externalReason)
}

func validateExemption(e db.TargetExemption) (string, error) {
	if e.Port < 1 || e.Port > 65535 {
		return "", fmt.Errorf("%w: expected a port between 1 and 65535", ErrInvalidExemption)
	}
	return exemptionHost(e.Host)
}

// ErrInvalidExemption is wrapped by the reason an exemption entry is refused.
var ErrInvalidExemption = errors.New("invalid exemption")

// SetDerivedExemptions installs the function that lists the endpoints of the
// platform's own services, as URLs or host:port: the LLM gateways, the search
// backend in use and the platform proxies. They are reserved for service
// clients; listing one here never authorizes a user operation.
func (i *Interceptor) SetDerivedExemptions(f func() []string) {
	if f == nil {
		i.SetServiceEndpoints(nil)
		return
	}
	i.SetServiceEndpoints(func() ([]string, error) { return f(), nil })
}

// SetServiceEndpoints installs the authoritative service inventory. Errors
// must remain distinguishable from a deployment with no reserved services.
func (i *Interceptor) SetServiceEndpoints(f func() ([]string, error)) {
	i.mu.Lock()
	i.derivedExempt = f
	i.mu.Unlock()
}

// SetReservedHosts installs the same all-port reservations for every client.
// These never appear among operator grants or exact service sockets.
func (i *Interceptor) SetReservedHosts(source func() ([]string, error)) {
	i.mu.Lock()
	i.reservedHosts = source
	i.mu.Unlock()
}

func (i *Interceptor) serviceHosts() ([]string, error) {
	if i == nil {
		return nil, nil
	}
	i.mu.RLock()
	source := i.reservedHosts
	i.mu.RUnlock()
	if source == nil {
		return nil, nil
	}
	raw, err := source()
	if err != nil {
		return nil, targetgate.ErrUnavailable
	}
	hosts := make([]string, 0, len(raw))
	for _, entry := range raw {
		host, err := targetgate.ReservedHost(entry)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}
	return hosts, nil
}

// proxyPorts are the ports net/http dials for a proxy URL without one, for the
// schemes schemePorts has no default for.
var proxyPorts = map[string]int{"socks5": 1080, "socks5h": 1080}

// DerivedExemptions returns the exemptions derived from the configuration, as
// exact host and port. An endpoint without a port gets the one net/http dials
// (the scheme's default, 1080 for socks5); one with neither is not listed.
func (i *Interceptor) DerivedExemptions() []db.TargetExemption {
	endpoints, _ := i.ServiceEndpoints()
	return endpoints
}

// ServiceEndpoints returns normalized host/port pairs without credentials.
// A nil list means no provider was installed. An installed provider returning
// an empty inventory yields a non-nil, empty slice.
func (i *Interceptor) ServiceEndpoints() ([]db.TargetExemption, error) {
	if i == nil {
		return nil, nil
	}
	i.mu.RLock()
	f := i.derivedExempt
	i.mu.RUnlock()
	if f == nil {
		return nil, nil
	}
	rawEndpoints, err := f()
	if err != nil {
		return nil, errors.New("service inventory unavailable")
	}
	out := []db.TargetExemption{}
	seen := map[string]bool{}
	for _, raw := range rawEndpoints {
		t, ok := NormalizeTarget(raw)
		if scheme, _, found := strings.Cut(strings.TrimSpace(raw), "://"); ok && found && t.Port == 0 {
			t.Port = proxyPorts[strings.ToLower(scheme)]
		}
		if !ok || t.Port == 0 || t.Kind == TargetCIDR || seen[db.TargetKey(t.Host, t.Port)] {
			continue
		}
		seen[db.TargetKey(t.Host, t.Port)] = true
		out = append(out, db.TargetExemption{Host: t.Host, Port: t.Port})
	}
	return out, nil
}

// Exemptions returns the saved list and its digest, including inactive legacy
// entries. An operator must be able to see what a replacement will remove.
func (i *Interceptor) Exemptions() ([]db.TargetExemption, string, error) {
	return i.targets.Exemptions()
}

// SetExemptions validates list and stores it as the exemption list; the change
// is appended to the exemption log with changedBy. An entry is an exact host
// and port: a name or an IP literal, no wildcard, no suffix, no CIDR, and a
// port between 1 and 65535. It returns the list as stored (hosts normalised,
// duplicates dropped) and its digest.
func (i *Interceptor) SetExemptions(list []db.TargetExemption, changedBy string) ([]db.TargetExemption, string, error) {
	out := []db.TargetExemption{}
	seen := map[string]bool{}
	for _, e := range list {
		host, err := validateExemption(e)
		if err != nil {
			return nil, "", err
		}
		if key := db.TargetKey(host, e.Port); !seen[key] {
			seen[key] = true
			out = append(out, db.TargetExemption{Host: host, Port: e.Port, Note: strings.TrimSpace(strings.ReplaceAll(e.Note, "\x00", ""))})
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, "", err
	}
	digest := digestInput(raw)
	if err := i.db.ReplaceTargetExemptions(out, changedBy, digest); err != nil {
		return nil, "", err
	}
	return out, digest, nil
}

// exemptions is the exemption list as one gated call sees it. storedName holds
// the host of every stored exemption: a stored exemption on the name on any of
// its ports approves a lookup of the name (LookupAllowed), while a connection
// needs one on its exact host and port (stored).
type exemptions struct {
	derived    map[string]bool // db.TargetKey(host, port)
	services   []db.TargetExemption
	stored     map[string]bool
	storedName map[string]bool // host as stored
	digest     string          // of the stored list
}

func (i *Interceptor) loadExemptions() (exemptions, error) {
	stored, digest, err := i.Exemptions()
	if err != nil {
		return exemptions{}, err
	}
	ex := exemptions{derived: map[string]bool{}, stored: map[string]bool{}, storedName: map[string]bool{}, digest: digest}
	ex.services, err = i.ServiceEndpoints()
	if err != nil {
		return exemptions{}, err
	}
	hosts, err := i.serviceHosts()
	if err != nil {
		return exemptions{}, err
	}
	for _, host := range hosts {
		ex.derived[db.TargetKey(host, 0)] = true
	}
	for _, e := range ex.services {
		ex.derived[db.TargetKey(e.Host, e.Port)] = true
	}
	for _, e := range stored {
		host, err := validateExemption(e)
		if errors.Is(err, ErrInvalidExemption) {
			continue
		}
		if err != nil {
			return exemptions{}, err
		}
		if host != e.Host {
			continue // never reinterpret a legacy entry as a different host
		}
		ex.stored[db.TargetKey(e.Host, e.Port)] = true
		ex.storedName[e.Host] = true
	}
	return ex, nil
}

// IsNonPublicAddr classifies an address for external actions.
func IsNonPublicAddr(addr netip.Addr) bool { return managementnet.IsNonPublic(addr) }

func voidsExemption(ip string) bool {
	a, err := netip.ParseAddr(ip)
	return err != nil || IsNonPublicAddr(a)
}
