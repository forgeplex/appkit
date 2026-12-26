package httpserver

import (
	"net/url"
	"strings"
	"testing"
)

func FuzzParseValidHost(f *testing.F) {
	seeds := []string{
		"",
		"sso.example.com",
		"acme.sso.example.com",
		"dev.localhost:8081",
		"[::1]:8080",
		"[::1]",
		"acme.sso.example.com:@evil.com",
		"acme.sso.example.com:99999",
		"acme.sso.example.com:0",
		"acme.sso.example.com:notaport",
		"acme.sso.example.com/path",
		"acme.sso.example.com?q=1",
		"acme.sso.example.com#frag",
		"user@sso.example.com",
		"acme.sso.example.com\r\nX-Injected: 1",
		"acme.sso.example.com:080",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		canonical, hostname, ok := parseValidHost(raw)
		if !ok {
			return
		}
		if canonical == "" || hostname == "" {
			t.Fatalf("parseValidHost(%q) returned empty canonical=%q hostname=%q", raw, canonical, hostname)
		}
		if strings.ContainsAny(canonical, "@/?#\\ \t\r\n") {
			t.Fatalf("parseValidHost(%q) allowed unsafe char in %q", raw, canonical)
		}
		origin := HostTenantOrigin{Host: canonical, Scheme: "https"}
		baseURL := origin.BaseURL()
		u, err := url.Parse(baseURL)
		if err != nil {
			t.Fatalf("HostTenantOrigin.BaseURL() = %q failed url.Parse: %v (raw=%q)", baseURL, err, raw)
		}
		if u.User != nil {
			t.Fatalf("HostTenantOrigin.BaseURL() = %q contains userinfo (raw=%q)", baseURL, raw)
		}
		if u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
			t.Fatalf("HostTenantOrigin.BaseURL() = %q has unexpected path/query/frag (raw=%q)", baseURL, raw)
		}
		if !strings.EqualFold(u.Host, canonical) {
			t.Fatalf("url.Parse(%q).Host = %q, want %q (raw=%q)", baseURL, u.Host, canonical, raw)
		}
	})
}

func FuzzTenantSlugFromHost(f *testing.F) {
	f.Add("acme.sso.example.com", "sso.example.com")
	f.Add("acme.sso.example.com:8443", "sso.example.com")
	f.Add("acme.sso.example.com:@evil.com", "sso.example.com")
	f.Add("-bad.sso.example.com", "sso.example.com")
	f.Add("a.b.sso.example.com", "sso.example.com")
	f.Fuzz(func(t *testing.T, host, baseDomain string) {
		slug, ok := TenantSlugFromHost(host, baseDomain)
		if !ok {
			return
		}
		if !ValidTenantSlug(slug) {
			t.Fatalf("TenantSlugFromHost(%q, %q) returned invalid slug %q", host, baseDomain, slug)
		}
		if _, _, valid := parseValidHost(host); !valid {
			t.Fatalf("TenantSlugFromHost(%q, %q) accepted invalid host", host, baseDomain)
		}
	})
}
