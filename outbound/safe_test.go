package outbound

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/forgeplex/appkit/apperr"
)

func TestIsPublicAddr(t *testing.T) {
	t.Parallel()

	blocked := []string{
		"0.0.0.0", "0.1.2.3", "::",
		"127.0.0.1", "127.1.2.3", "::1",
		"10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"fc00::1", "fd12:3456::1",
		"169.254.169.254", // Cloud metadata endpoint
		"fe80::1",
		"224.0.0.1", "ff02::1",
		"100.64.0.1", "100.100.100.200", // CGNAT / Alibaba Cloud metadata
		"192.0.0.1", "192.0.2.1", "198.18.0.1", "198.51.100.1", "203.0.113.1",
		"240.0.0.1", "255.255.255.255",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254",
		"::127.0.0.1",        // IPv4-compatible IPv6
		"::ffff:0:127.0.0.1", // IPv4-translated IPv6
		"64:ff9b::7f00:1",    // NAT64 well-known
		"64:ff9b:1::7f00:1",  // NAT64 local-use
		"100::1",             // Discard-only
		"2002:7f00:0001::",   // 6to4 wrapping 127.0.0.1
		"2001::1",            // Teredo
		"2001:2::1",          // IPv6 benchmarking
		"2001:10::1",         // Deprecated ORCHID
		"2001:20::1",         // ORCHIDv2
		"2001:db8::1",        // IPv6 documentation
		"2606:4700::1%eth0",  // Scoped IPv6 zone
	}
	for _, s := range blocked {
		addr := netip.MustParseAddr(s)
		if IsPublicAddr(addr) {
			t.Errorf("IsPublicAddr(%s) = true, want false", s)
		}
	}
	if IsPublicAddr(netip.Addr{}) {
		t.Error("IsPublicAddr(invalid) = true, want false")
	}

	allowed := []string{
		"1.1.1.1", "8.8.8.8", "93.184.216.34",
		"172.15.0.1", "172.32.0.1",
		"100.63.255.255", "100.128.0.1",
		"2606:4700:4700::1111", "2400:cb00::1",
		"::ffff:1.1.1.1",
	}
	for _, s := range allowed {
		addr := netip.MustParseAddr(s)
		if !IsPublicAddr(addr) {
			t.Errorf("IsPublicAddr(%s) = false, want true", s)
		}
	}
}

func TestNewSafeDialerControl(t *testing.T) {
	t.Parallel()

	d := NewSafeDialer(SafeDialerOptions{AllowedPorts: []int{443}})
	if d.Control == nil {
		t.Fatal("NewSafeDialer returned dialer with nil Control")
	}

	cases := []struct {
		network string
		address string
		wantErr error
	}{
		{"tcp4", "1.1.1.1:443", nil},
		{"tcp6", "[2606:4700:4700::1111]:443", nil},
		{"tcp4", "127.0.0.1:443", ErrBlockedAddress},
		{"tcp6", "[::1]:443", ErrBlockedAddress},
		{"tcp4", "169.254.169.254:443", ErrBlockedAddress},
		{"tcp4", "100.100.100.200:443", ErrBlockedAddress},
		{"tcp4", "1.1.1.1:22", ErrDisallowedPort},
		{"udp", "1.1.1.1:443", ErrBlockedAddress},
		{"tcp4", "not-an-address", ErrBlockedAddress},
	}
	for _, tc := range cases {
		err := d.Control(tc.network, tc.address, syscall.RawConn(nil))
		if tc.wantErr == nil {
			if err != nil {
				t.Errorf("Control(%q, %q) = %v, want nil", tc.network, tc.address, err)
			}
			continue
		}
		if !errors.Is(err, tc.wantErr) {
			t.Errorf("Control(%q, %q) = %v, want %v", tc.network, tc.address, err, tc.wantErr)
		}
	}

	// AllowPrivate disables IP checks only; port and TCP-only checks remain active.
	open := NewSafeDialer(SafeDialerOptions{AllowedPorts: []int{443}, AllowPrivate: true})
	if err := open.Control("tcp4", "127.0.0.1:443", syscall.RawConn(nil)); err != nil {
		t.Errorf("AllowPrivate loopback on allowed port = %v, want nil", err)
	}
	if err := open.Control("tcp4", "127.0.0.1:22", syscall.RawConn(nil)); !errors.Is(err, ErrDisallowedPort) {
		t.Errorf("AllowPrivate disallowed port = %v, want ErrDisallowedPort", err)
	}
	if err := open.Control("udp", "127.0.0.1:443", syscall.RawConn(nil)); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("AllowPrivate udp = %v, want ErrBlockedAddress", err)
	}

	// Empty AllowedPorts permits any TCP port while still blocking private IPs.
	anyPort := NewSafeDialer(SafeDialerOptions{})
	if err := anyPort.Control("tcp4", "1.1.1.1:587", syscall.RawConn(nil)); err != nil {
		t.Errorf("empty AllowedPorts public IP = %v, want nil", err)
	}
	if err := anyPort.Control("tcp4", "127.0.0.1:587", syscall.RawConn(nil)); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("empty AllowedPorts private IP = %v, want ErrBlockedAddress", err)
	}
}

func TestSafeDialerBlocksRealLoopbackDial(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	strict := NewSafeDialer(SafeDialerOptions{Timeout: time.Second, AllowedPorts: []int{port}})
	if conn, err := strict.DialContext(context.Background(), "tcp", u.Host); err == nil {
		_ = conn.Close()
		t.Fatal("strict dialer connected to loopback")
	} else if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("strict dialer error = %v, want ErrBlockedAddress", err)
	}

	dev := NewSafeDialer(SafeDialerOptions{Timeout: time.Second, AllowedPorts: []int{port}, AllowPrivate: true})
	conn, err := dev.DialContext(context.Background(), "tcp", u.Host)
	if err != nil {
		t.Fatalf("dev dialer failed on loopback: %v", err)
	}
	_ = conn.Close()
}

func TestSafeModeAlwaysClearsProxy(t *testing.T) {
	t.Parallel()

	proxyURL, _ := url.Parse("http://proxy.internal:8080")
	base := &http.Transport{Proxy: http.ProxyURL(proxyURL)}

	c1, err := NewClient(Options{BlockPrivateNetworks: true, Transport: base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c1.CloseIdleConnections)
	tr1 := c1.http.Transport.(*instrumentedTransport).base.(*http.Transport)
	if tr1.Proxy != nil {
		t.Fatal("NewClient(BlockPrivateNetworks: true) must force Transport.Proxy to nil")
	}

	c2, err := NewSafeClient(SafeOptions{AllowPrivate: true, Transport: base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c2.CloseIdleConnections)
	tr2 := c2.http.Transport.(*instrumentedTransport).base.(*http.Transport)
	if tr2.Proxy != nil {
		t.Fatal("NewSafeClient must force Transport.Proxy to nil even with AllowPrivate")
	}
}

func TestValidateURLAndSafePolicy(t *testing.T) {
	t.Parallel()

	c, err := NewClient(Options{BlockPrivateNetworks: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.CloseIdleConnections)

	cases := []struct {
		raw      string
		wantCode string
		wantErr  error
	}{
		{"https://api.example.com/x", "", nil},
		{"https://api.example.com:443/x", "", nil},
		{"http://api.example.com/x", apperr.CodeInvalidArgument, nil},
		{"ftp://api.example.com/x", apperr.CodeInvalidArgument, nil},
		{"file:///etc/passwd", apperr.CodeInvalidArgument, nil},
		{"https://u:p@api.example.com/x", apperr.CodeInvalidArgument, nil},
		{"https://api.example.com/x#frag", apperr.CodeInvalidArgument, nil},
		{"https://api.example.com:8443/x", apperr.CodeInvalidArgument, ErrDisallowedPort},
		{"https://127.0.0.1/x", apperr.CodePermissionDenied, ErrBlockedAddress},
		{"https://[::1]/x", apperr.CodePermissionDenied, ErrBlockedAddress},
		{"https://[::ffff:127.0.0.1]/x", apperr.CodePermissionDenied, ErrBlockedAddress},
		{"https://169.254.169.254/latest/meta-data/", apperr.CodePermissionDenied, ErrBlockedAddress},
		{"https://100.100.100.200/latest/meta-data/", apperr.CodePermissionDenied, ErrBlockedAddress},
	}
	for _, tc := range cases {
		err := c.ValidateURL(tc.raw)
		if tc.wantCode == "" {
			if err != nil {
				t.Errorf("ValidateURL(%q) = %v, want nil", tc.raw, err)
			}
			continue
		}
		if !apperr.Is(err, tc.wantCode) {
			t.Errorf("ValidateURL(%q) = %v, want code %s", tc.raw, err, tc.wantCode)
		}
		if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
			t.Errorf("ValidateURL(%q) = %v, want %v", tc.raw, err, tc.wantErr)
		}
	}

	// AllowHTTP permits http:// on port 80 as well as https:// on port 443.
	cHTTP, err := NewClient(Options{BlockPrivateNetworks: true, AllowHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cHTTP.CloseIdleConnections)
	if err := cHTTP.ValidateURL("http://api.example.com/x"); err != nil {
		t.Errorf("AllowHTTP ValidateURL(http://...:80) = %v, want nil", err)
	}
	if err := cHTTP.ValidateURL("http://api.example.com:8080/x"); !errors.Is(err, ErrDisallowedPort) {
		t.Errorf("AllowHTTP ValidateURL(http://...:8080) = %v, want ErrDisallowedPort", err)
	}
}

func TestBlockPrivateNetworksConnectTimeBlocksLocalhostWithoutLeakingIP(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	c, err := NewClient(Options{
		BlockPrivateNetworks: true,
		AllowHTTP:            true,
		AllowedPorts:         []int{port},
		Timeout:              2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.CloseIdleConnections)

	// "localhost" is a hostname (not an IP literal), so it passes ValidateURL
	// and must be blocked at connect time by NewSafeDialer.Control.
	target := "http://localhost:" + u.Port() + "/secret?token=abc"
	if err := c.ValidateURL(target); err != nil {
		t.Fatalf("ValidateURL(localhost) = %v, expected pass before DNS", err)
	}

	_, err = c.Do(mustRequest(t, http.MethodGet, target))
	if !apperr.Is(err, apperr.CodePermissionDenied) || !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("Do(localhost) = %v, want PERMISSION_DENIED + ErrBlockedAddress", err)
	}
	if strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "token=abc") {
		t.Fatalf("blocked address error leaked internal details: %v", err)
	}
}

func safeDevClient(t *testing.T, srv *httptest.Server, opts SafeOptions) *Client {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	opts.AllowHTTP = true
	opts.AllowPrivate = true
	if len(opts.AllowedPorts) == 0 {
		opts.AllowedPorts = []int{port}
	}
	c, err := NewSafeClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.CloseIdleConnections)
	return c
}

func TestSafeClientRedirectsAndHostFilter(t *testing.T) {
	t.Parallel()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, srv.URL+"/next", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, srv.URL+"/loop", http.StatusFound)
		case "/to-bad-port":
			http.Redirect(w, r, "http://127.0.0.1:22/nope", http.StatusFound)
		case "/next":
			_, _ = w.Write([]byte("arrived"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Default MaxRedirects=0 refuses redirects.
	cZero := safeDevClient(t, srv, SafeOptions{})
	if _, err := cZero.Do(mustRequest(t, http.MethodGet, srv.URL+"/start")); !apperr.Is(err, apperr.CodePermissionDenied) {
		t.Fatalf("default redirect error = %v, want PERMISSION_DENIED", err)
	}

	// Positive MaxRedirects follows valid hops.
	cFollow := safeDevClient(t, srv, SafeOptions{MaxRedirects: 2})
	resp, err := cFollow.Do(mustRequest(t, http.MethodGet, srv.URL+"/start"))
	if err != nil {
		t.Fatalf("follow redirect failed: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(body) != "arrived" {
		t.Fatalf("redirect response = %q, err = %v", body, err)
	}

	// Exceeding MaxRedirects returns ErrTooManyRedirects.
	if _, err := cFollow.Do(mustRequest(t, http.MethodGet, srv.URL+"/loop")); !apperr.Is(err, apperr.CodePermissionDenied) || !errors.Is(err, ErrTooManyRedirects) {
		t.Fatalf("redirect loop error = %v, want ErrTooManyRedirects", err)
	}

	// Redirect to disallowed port is rejected on the redirect hop.
	if _, err := cFollow.Do(mustRequest(t, http.MethodGet, srv.URL+"/to-bad-port")); !apperr.Is(err, apperr.CodeInvalidArgument) || !errors.Is(err, ErrDisallowedPort) {
		t.Fatalf("redirect to bad port error = %v, want ErrDisallowedPort", err)
	}

	// HostFilter runs on hop 1 and hop 2 concurrently without racing.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var hops int
			hopErr := errors.New("second hop denied")
			_, err := cFollow.DoWithHostFilter(mustRequest(t, http.MethodGet, srv.URL+"/start"), func(string) error {
				hops++
				if hops >= 2 {
					return hopErr
				}
				return nil
			})
			if !apperr.Is(err, apperr.CodePermissionDenied) || !errors.Is(err, hopErr) {
				t.Errorf("DoWithHostFilter error = %v, want %v", err, hopErr)
			}
			if hops != 2 {
				t.Errorf("HostFilter calls = %d, want 2", hops)
			}
		}()
	}
	wg.Wait()
}

func TestMaxBodyBytesEnforcesDecompressedLimit(t *testing.T) {
	t.Parallel()

	plainPayload := strings.Repeat("a", 100)
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte(strings.Repeat("b", 1000)))
	_ = gw.Close()
	gzBytes := gzBuf.Bytes() // much smaller than 1000 bytes on the wire

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gzip" {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gzBytes)
			return
		}
		_, _ = w.Write([]byte(plainPayload))
	}))
	defer srv.Close()

	// Exact limit succeeds.
	cExact := safeDevClient(t, srv, SafeOptions{MaxBodyBytes: 100})
	resp, err := cExact.Do(mustRequest(t, http.MethodGet, srv.URL+"/plain"))
	if err != nil {
		t.Fatalf("Do exact limit: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || len(body) != 100 {
		t.Fatalf("exact limit read = %d bytes, err = %v", len(body), err)
	}

	// Exceeding limit by 1 byte returns apperr wrapping ErrResponseTooLarge.
	cShort := safeDevClient(t, srv, SafeOptions{MaxBodyBytes: 99})
	resp, err = cShort.Do(mustRequest(t, http.MethodGet, srv.URL+"/plain"))
	if err != nil {
		t.Fatalf("Do over limit: %v", err)
	}
	_, readErr := io.ReadAll(resp.Body)
	if !apperr.Is(readErr, apperr.CodeUnavailable) || !errors.Is(readErr, ErrResponseTooLarge) {
		t.Fatalf("over-limit read error = %v, want UNAVAILABLE + ErrResponseTooLarge", readErr)
	}
	// Subsequent read after exceeding stays in error state.
	var extra [8]byte
	if _, againErr := resp.Body.Read(extra[:]); !errors.Is(againErr, ErrResponseTooLarge) {
		t.Fatalf("repeat read after limit = %v, want ErrResponseTooLarge", againErr)
	}
	_ = resp.Body.Close()

	// Gzip response smaller than limit on the wire (e.g. ~35 bytes) but larger
	// when decompressed (1000 bytes) must be rejected when MaxBodyBytes=200.
	cGzip := safeDevClient(t, srv, SafeOptions{MaxBodyBytes: 200})
	resp, err = cGzip.Do(mustRequest(t, http.MethodGet, srv.URL+"/gzip"))
	if err != nil {
		t.Fatalf("Do gzip: %v", err)
	}
	_, gzErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !apperr.Is(gzErr, apperr.CodeUnavailable) || !errors.Is(gzErr, ErrResponseTooLarge) {
		t.Fatalf("gzip decompressed over-limit error = %v, want ErrResponseTooLarge", gzErr)
	}
}

func TestDefaultUserAgentDoesNotMutateCallerRequest(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-UA", r.Header.Get("User-Agent"))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := safeDevClient(t, srv, SafeOptions{UserAgent: "appkit-test/1.0"})

	req := mustRequest(t, http.MethodGet, srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do default UA: %v", err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("X-Seen-UA"); got != "appkit-test/1.0" {
		t.Errorf("server saw User-Agent = %q, want appkit-test/1.0", got)
	}
	if req.Header.Get("User-Agent") != "" {
		t.Errorf("caller request User-Agent was mutated to %q", req.Header.Get("User-Agent"))
	}

	reqCustom := mustRequest(t, http.MethodGet, srv.URL)
	reqCustom.Header.Set("User-Agent", "custom-ua/2.0")
	resp, err = c.Do(reqCustom)
	if err != nil {
		t.Fatalf("Do custom UA: %v", err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("X-Seen-UA"); got != "custom-ua/2.0" {
		t.Errorf("server saw User-Agent = %q, want custom-ua/2.0", got)
	}
}

func TestInvalidSafeAndExtendedOptions(t *testing.T) {
	t.Parallel()

	for name, opts := range map[string]Options{
		"negative max redirects": {MaxRedirects: -1},
		"negative max body":      {MaxBodyBytes: -1},
		"port zero":              {BlockPrivateNetworks: true, AllowedPorts: []int{0}},
		"port too high":          {BlockPrivateNetworks: true, AllowedPorts: []int{70000}},
	} {
		t.Run("NewClient/"+name, func(t *testing.T) {
			if _, err := NewClient(opts); !apperr.Is(err, apperr.CodeInvalidArgument) {
				t.Fatalf("NewClient(%s) = %v, want INVALID_ARGUMENT", name, err)
			}
		})
	}

	for name, opts := range map[string]SafeOptions{
		"negative timeout":       {Timeout: -time.Second},
		"negative dial timeout":  {DialTimeout: -time.Second},
		"negative max redirects": {MaxRedirects: -1},
		"negative max body":      {MaxBodyBytes: -1},
		"port negative":          {AllowedPorts: []int{-80}},
	} {
		t.Run("NewSafeClient/"+name, func(t *testing.T) {
			if _, err := NewSafeClient(opts); !apperr.Is(err, apperr.CodeInvalidArgument) {
				t.Fatalf("NewSafeClient(%s) = %v, want INVALID_ARGUMENT", name, err)
			}
		})
	}
}
