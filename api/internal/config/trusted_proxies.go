package config

import (
	"fmt"
	"net/netip"
	"strings"
)

// ParseTrustedProxies parses AUTH_TRUSTED_PROXIES: a comma-separated list of
// front-door proxy addresses, each an IP address (a single host) or a CIDR
// prefix. Blank entries are skipped, so an empty value trusts no proxy. A
// prefix is reduced to its network address. An entry with a zone, or an
// IPv4-mapped IPv6 entry, is refused: write an IPv4 proxy in its IPv4 form.
// Any malformed entry fails the whole list.
func ParseTrustedProxies(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, raw := range strings.Split(s, ",") {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		p, err := parseProxyEntry(entry)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func parseProxyEntry(entry string) (netip.Prefix, error) {
	var p netip.Prefix
	if strings.Contains(entry, "/") {
		parsed, err := netip.ParsePrefix(entry)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("%q is not an IP address or CIDR prefix", entry)
		}
		p = parsed.Masked()
	} else {
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("%q is not an IP address or CIDR prefix", entry)
		}
		if addr.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("%q carries a zone", entry)
		}
		p = netip.PrefixFrom(addr, addr.BitLen())
	}
	if p.Addr().Is4In6() {
		return netip.Prefix{}, fmt.Errorf("%q is an IPv4-mapped IPv6 address; use the IPv4 form", entry)
	}
	return p, nil
}
