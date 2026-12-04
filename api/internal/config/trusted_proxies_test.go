package config_test

import (
	"strings"
	"testing"

	"github.com/moduleforge/mod-users/api/internal/config"
)

func TestParseTrustedProxies(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                            "",
		" , ,":                        "",
		"10.0.0.1":                    "10.0.0.1/32",
		"10.9.8.7/8":                  "10.0.0.0/8",
		"2001:db8::1":                 "2001:db8::1/128",
		"2001:db8::/32, 192.0.2.0/24": "2001:db8::/32|192.0.2.0/24",
	} {
		ps, err := config.ParseTrustedProxies(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		var got []string
		for _, p := range ps {
			got = append(got, p.String())
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%q = %v, want %s", in, got, want)
		}
	}
	for _, bad := range []string{
		"proxy.example.test", "10.0.0.0/33", "10.0.0.1:8080", "fe80::1%eth0", "::ffff:10.0.0.1",
		"::ffff:10.0.0.0/104", "10.0.0.1, 300.1.1.1", "10.0.0.0/",
	} {
		if _, err := config.ParseTrustedProxies(bad); err == nil {
			t.Errorf("%q: accepted, want an error", bad)
		}
	}
}
