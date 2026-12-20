package appkit

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/callctx"
)

func TestPublicOperationPeer(t *testing.T) {
	var got netip.Addr
	m := ModuleFunc("files", func(r *Registry) error {
		r.MountOperation("Status", "GET /status", "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = callctx.ClientIP(r.Context())
			w.WriteHeader(204)
		}))
		return nil
	})
	host := func(options ...Option) *App {
		return New([]Module{m}, append([]Option{Security(SecurityMixed), ExposeOperations(OperationBinding{Operation: "files.Status", Audience: "public"})}, options...)...)
	}
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	cfg := PublicClientProxies(proxies...)
	proxies[0] = netip.MustParsePrefix("192.0.2.0/24")
	for _, bad := range [][]Option{{cfg, cfg}, {PublicClientProxies(netip.Prefix{})}, {PublicClientProxies(netip.MustParsePrefix("::ffff:192.0.2.0/120"))}} {
		if err := host(bad...).BuildHandlers(t.Context()); err == nil {
			t.Fatal("accepted invalid proxy configuration")
		}
	}
	for _, tc := range []struct {
		peer    string
		headers []string
		want    string
	}{
		{"192.0.2.20:80", []string{"203.0.113.2"}, "192.0.2.20"},
		{"[::ffff:10.1.0.1]:42", []string{"192.0.2.1, 198.51.100.8", "10.2.3.4"}, "198.51.100.8"},
		{"10.1.0.1", []string{"2001:db8::2, 10.2.3.4"}, "2001:db8::2"},
		{"10.1.0.1", []string{"192.0.2.1, bad"}, ""},
		{"10.1.0.1", []string{"10.2.3.4"}, ""},
		{"10.1.0.1", nil, ""},
		{"10.1.0.1", []string{strings.Repeat(" ", 4096), "192.0.2.1"}, ""},
		{"10.1.0.1", []string{"fe80::2%zone"}, ""},
		{"", []string{"192.0.2.1"}, ""},
	} {
		a := host(cfg)
		if err := a.BuildHandlers(t.Context()); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(callctx.WithClientIP(t.Context(), netip.MustParseAddr("192.0.2.4")), "GET", "/status", nil)
		req.RemoteAddr = tc.peer
		req.Header.Set("X-Real-IP", "203.0.113.3")
		for _, h := range tc.headers {
			req.Header.Add("X-Forwarded-For", h)
		}
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, req)
		want, _ := netip.ParseAddr(tc.want)
		if w.Code != 204 || got != want {
			t.Fatalf("peer %q got %v status %d want %v", tc.peer, got, w.Code, want)
		}
	}
}
