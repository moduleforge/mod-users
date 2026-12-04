package clientip

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func prefixes(t *testing.T, ss ...string) []netip.Prefix {
	t.Helper()
	out := make([]netip.Prefix, 0, len(ss))
	for _, s := range ss {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func TestResolve(t *testing.T) {
	t.Parallel()
	proxies := prefixes(t, "10.0.0.0/8", "2001:db8:ffff::/48", "203.0.113.7/32")
	for _, tc := range []struct {
		name    string
		proxies []netip.Prefix
		remote  string
		xff     []string
		want    string
	}{
		{"no proxies: the peer", nil, "198.51.100.4:5555", nil, "198.51.100.4"},
		{"no proxies: the header is ignored", nil, "198.51.100.4:5555", []string{"192.0.2.9"}, "198.51.100.4"},
		{"untrusted peer: its header is ignored", proxies, "198.51.100.4:5555", []string{"192.0.2.9"}, "198.51.100.4"},
		{"trusted peer, no header: the peer", proxies, "10.1.2.3:80", nil, "10.1.2.3"},
		{"trusted peer: the forwarded client", proxies, "10.1.2.3:80", []string{"192.0.2.9"}, "192.0.2.9"},
		{
			"proxy chain: the rightmost address that is not a proxy", proxies, "10.1.2.3:80",
			[]string{"192.0.2.9, 203.0.113.7, 10.9.9.9"}, "192.0.2.9",
		},
		{
			"spoofed leftmost entries are ignored", proxies, "10.1.2.3:80",
			[]string{"1.1.1.1, 8.8.8.8, 192.0.2.9, 10.9.9.9"}, "192.0.2.9",
		},
		{
			"several header lines read as one list, right to left", proxies, "10.1.2.3:80",
			[]string{"1.1.1.1, 192.0.2.9", "10.9.9.9"}, "192.0.2.9",
		},
		{
			"malformed entries left of the client are never read", proxies, "10.1.2.3:80",
			[]string{"not-an-ip, 192.0.2.9"}, "192.0.2.9",
		},
		{"malformed header: the peer", proxies, "10.1.2.3:80", []string{"not-an-ip"}, "10.1.2.3"},
		{"malformed entry before the client: the peer", proxies, "10.1.2.3:80", []string{"192.0.2.9, junk, 10.9.9.9"}, "10.1.2.3"},
		{"empty header value: the peer", proxies, "10.1.2.3:80", []string{""}, "10.1.2.3"},
		{"trailing comma: the peer", proxies, "10.1.2.3:80", []string{"192.0.2.9,"}, "10.1.2.3"},
		{"only proxies in the header: the peer", proxies, "10.1.2.3:80", []string{"10.4.4.4, 203.0.113.7"}, "10.1.2.3"},
		{"forwarded entry with a port", proxies, "10.1.2.3:80", []string{"192.0.2.9:4711"}, "192.0.2.9"},
		{"IPv6 peer", nil, "[2001:db8::5]:443", nil, "2001:db8::5"},
		{"IPv6 peer with a zone", nil, "[fe80::1%eth0]:443", nil, "fe80::1"},
		{"IPv6 proxy and IPv6 client", proxies, "[2001:db8:ffff::1]:443", []string{"2001:db8:1::42"}, "2001:db8:1::42"},
		{"bracketed IPv6 entry with a port", proxies, "[2001:db8:ffff::1]:443", []string{"[2001:db8:1::42]:9"}, "2001:db8:1::42"},
		{"IPv4-mapped peer matches an IPv4 proxy", proxies, "[::ffff:10.1.2.3]:80", []string{"192.0.2.9"}, "192.0.2.9"},
		{"IPv4-mapped client is reported as IPv4", proxies, "10.1.2.3:80", []string{"::ffff:192.0.2.9"}, "192.0.2.9"},
		{"a non-IP peer is returned unchanged", proxies, "pipe", []string{"192.0.2.9"}, "pipe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequest("POST", "/v1/auth/token", nil)
			r.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := New(tc.proxies).Resolve(r); got != tc.want {
				t.Fatalf("Resolve = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveNilResolverTrustsNoProxy(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "10.1.2.3:80"
	r.Header.Set("X-Forwarded-For", "192.0.2.9")
	var res *Resolver
	if got := res.Resolve(r); got != "10.1.2.3" {
		t.Fatalf("nil resolver = %q, want the peer", got)
	}
	if got := (&Resolver{}).Resolve(r); got != "10.1.2.3" {
		t.Fatalf("zero resolver = %q, want the peer", got)
	}
}

func TestResolveDoesNotRewriteRemoteAddr(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "10.1.2.3:80"
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	New(prefixes(t, "10.0.0.0/8")).Resolve(r)
	if r.RemoteAddr != "10.1.2.3:80" {
		t.Fatalf("RemoteAddr = %q, want it unchanged", r.RemoteAddr)
	}
}

func TestNewCopiesPrefixes(t *testing.T) {
	t.Parallel()
	ps := prefixes(t, "10.0.0.0/8")
	res := New(ps)
	ps[0] = netip.MustParsePrefix("192.0.2.0/24")
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "10.1.2.3:80"
	r.Header.Set("X-Forwarded-For", "198.51.100.1")
	if got := res.Resolve(r); got != "198.51.100.1" {
		t.Fatalf("Resolve = %q, want the forwarded client (the resolver kept its own copy)", got)
	}
}

func TestLimitKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"IPv6 low bits ignored", "2001:db8:1:2::1", "2001:db8:1:2::/64"},
		{"same /64", "2001:db8:1:2:ffff:ffff:ffff:ffff", "2001:db8:1:2::/64"},
		{"other /64", "2001:db8:1:3::1", "2001:db8:1:3::/64"},
		{"IPv4 exact", "192.0.2.1", "192.0.2.1"},
		{"IPv4-mapped exact", "::ffff:192.0.2.1", "192.0.2.1"},
		{"non-IP passes through", "@", "@"},
	} {
		if got := LimitKey(tc.in); got != tc.want {
			t.Errorf("%s: LimitKey(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestResolverLimitKeyFollowsForwardedClient(t *testing.T) {
	t.Parallel()
	res := New(prefixes(t, "10.0.0.0/8"))
	key := func(xff string) string {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.RemoteAddr = "10.1.2.3:80"
		r.Header.Set("X-Forwarded-For", xff)
		return res.LimitKey(r)
	}
	a, b, c := key("2001:db8:1:2::1"), key("2001:db8:1:2::2"), key("2001:db8:1:3::1")
	if a != b || a == c {
		t.Errorf("keys = %q, %q, %q: want the first two equal and the third different", a, b, c)
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = "[2001:db8:1:2::7]:80"
	if got, want := res.Resolve(r), "2001:db8:1:2::7"; got != want {
		t.Errorf("Resolve = %q, want the exact address %q", got, want)
	}
}
