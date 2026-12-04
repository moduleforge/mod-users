// Package clientip resolves the client address a request's per-client-IP rate
// limits key on.
//
// The client address is the connection peer (r.RemoteAddr). X-Forwarded-For
// is trusted only when the peer is a configured front-door proxy
// (AUTH_TRUSTED_PROXIES): the client is then the rightmost X-Forwarded-For
// address that is not itself a configured proxy. Entries to the left of that
// address are client-supplied and never read, so a client cannot choose its
// own key by prepending addresses. A header that is absent, malformed where it
// is read, or made up only of proxy addresses yields the peer.
//
// Per-client-IP limits key on LimitKey rather than on the exact address: an
// IPv6 client is keyed by its /64 prefix, the usual end-site allocation, so a
// client holding a /64 cannot take a fresh budget by rotating addresses within
// it. An IPv4 address keys on itself.
//
// The resolver never rewrites r.RemoteAddr: the loopback-only setup-token
// endpoint relies on it being the real peer.
package clientip

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Resolver resolves a request's client address. The zero value and a nil
// *Resolver trust no proxy, so every request resolves to its peer.
type Resolver struct {
	proxies []netip.Prefix
}

// New returns a Resolver that trusts X-Forwarded-For from the peers inside
// trustedProxies. The prefixes are copied.
func New(trustedProxies []netip.Prefix) *Resolver {
	return &Resolver{proxies: append([]netip.Prefix(nil), trustedProxies...)}
}

// Resolve returns the client address of r as a canonical IP string (an
// IPv4-mapped IPv6 address in its IPv4 form, without a zone). When
// r.RemoteAddr is not an IP address (a non-TCP listener), Resolve returns it
// unchanged, so every such request shares one key.
func (res *Resolver) Resolve(r *http.Request) string {
	peer, ok := parseAddr(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}
	if !res.trusted(peer) {
		return peer.String()
	}
	if client, ok := res.forwardedClient(r.Header.Values("X-Forwarded-For")); ok {
		return client.String()
	}
	return peer.String()
}

// LimitKey returns the key per-client-IP limits use for the client address r
// resolves to: see the package-level LimitKey.
func (res *Resolver) LimitKey(r *http.Request) string {
	return LimitKey(res.Resolve(r))
}

// LimitKey maps a client address, as Resolve returns it, to its per-client-IP
// limiter key. An IPv6 address maps to its /64 prefix ("2001:db8:1:2::/64");
// an IPv4 address, an IPv4-mapped IPv6 address (unmapped) and a value that is
// not an IP address (a non-TCP peer) map to themselves.
func LimitKey(client string) string {
	addr, err := netip.ParseAddr(client)
	if err != nil {
		return client
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}

// trusted reports whether addr is a configured front-door proxy.
func (res *Resolver) trusted(addr netip.Addr) bool {
	if res == nil {
		return false
	}
	for _, p := range res.proxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// forwardedClient walks the X-Forwarded-For entries from the right, across
// every header line in order, and returns the first address that is not a
// configured proxy. It reports false when it meets a malformed entry first or
// when every entry is a proxy.
func (res *Resolver) forwardedClient(lines []string) (netip.Addr, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		rest := lines[i]
		for {
			entry := rest
			cut := strings.LastIndexByte(rest, ',')
			if cut >= 0 {
				entry, rest = rest[cut+1:], rest[:cut]
			}
			addr, ok := parseAddr(strings.TrimSpace(entry))
			if !ok {
				return netip.Addr{}, false
			}
			if !res.trusted(addr) {
				return addr, true
			}
			if cut < 0 {
				break
			}
		}
	}
	return netip.Addr{}, false
}

// parseAddr parses an IP address, bare or with a port ("192.0.2.1:443",
// "[2001:db8::1]:443"), and normalizes it: an IPv4-mapped IPv6 address
// becomes IPv4 and a zone is dropped.
func parseAddr(s string) (netip.Addr, bool) {
	if s == "" {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		host, _, splitErr := net.SplitHostPort(s)
		if splitErr != nil {
			return netip.Addr{}, false
		}
		if addr, err = netip.ParseAddr(host); err != nil {
			return netip.Addr{}, false
		}
	}
	return addr.Unmap().WithZone(""), true
}
