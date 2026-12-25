// Package outbound provides controlled clients for outbound HTTP calls.
package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/internal/metrics"
	"github.com/forgeplex/appkit/internal/outboundstate"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const defaultSafeTimeout = 5 * time.Second

// HostFilter validates a target hostname before the initial request and before
// every redirect hop. Returning a non-nil error aborts the request.
type HostFilter func(host string) error

// Options configures a reusable outbound HTTP client. A supplied transport is
// cloned; custom RoundTrippers and TLS bypasses are intentionally unsupported.
// Zero values for the opt-in SSRF and safety fields preserve the standard
// NewClient behavior unchanged.
type Options struct {
	Timeout   time.Duration
	Transport *http.Transport

	// BlockPrivateNetworks enables SSRF defenses: disables HTTP proxies
	// (Proxy: nil), dials exclusively through NewSafeDialer to validate the
	// resolved IP and port at connect time, and restricts requests to HTTPS
	// on port 443 by default (override with AllowHTTP and AllowedPorts).
	BlockPrivateNetworks bool
	// AllowHTTP permits plaintext http:// requests (and adds port 80 to the
	// default port allowlist) when BlockPrivateNetworks is true.
	AllowHTTP bool
	// AllowedPorts overrides the default port allowlist when
	// BlockPrivateNetworks is true.
	AllowedPorts []int
	// MaxRedirects sets the maximum number of HTTP redirects to follow.
	// Zero preserves the default redirect-refusal behavior. Positive values
	// allow up to MaxRedirects hops while re-validating URL, scheme, port,
	// HostFilter, and connect-time address on every hop.
	MaxRedirects int
	// MaxBodyBytes caps decompressed response body reads, returning an
	// apperr error wrapping ErrResponseTooLarge when exceeded. Zero leaves
	// response bodies unbounded.
	MaxBodyBytes int64
	// UserAgent sets a default User-Agent header when the request omits one.
	UserAgent string
}

// SafeOptions configures an SSRF-hardened outbound HTTP client via NewSafeClient.
// Unlike Options (where zero values keep legacy NewClient defaults), NewSafeClient
// enables SSRF policy by default: Proxy: nil, connect-time NewSafeDialer checks,
// HTTPS-only (port 443), and a 5s default timeout.
type SafeOptions struct {
	// Timeout bounds a single request (including redirects and reading the
	// response body). Zero defaults to 5s.
	Timeout time.Duration
	// DialTimeout bounds TCP connection establishment. Zero defaults to Timeout.
	DialTimeout time.Duration
	// MaxBodyBytes caps decompressed response body reads. Zero leaves response
	// bodies unbounded.
	MaxBodyBytes int64
	// MaxRedirects sets the maximum number of redirects to follow. Zero refuses
	// redirects.
	MaxRedirects int
	// AllowedPorts overrides the default port allowlist (443, plus 80 when
	// AllowHTTP is true).
	AllowedPorts []int
	// AllowHTTP permits plaintext http:// requests (and adds port 80 to the
	// default port allowlist).
	AllowHTTP bool
	// AllowPrivate disables the non-public IP check (ops-only escape hatch for
	// local development and tests). Proxy: nil, scheme, port allowlist, and
	// TCP-only checks remain enforced.
	AllowPrivate bool
	// UserAgent sets a default User-Agent header when the request omits one.
	UserAgent string
	// Transport is an optional base transport to clone. Proxy and DialContext
	// are always overridden by the SSRF-safe dialer.
	Transport *http.Transport
}

// Client wraps a reusable HTTP client without exposing mutable security policy.
type Client struct {
	http         *http.Client
	safeMode     bool
	blockPrivate bool
	allowHTTP    bool
	allowedPorts map[int]bool
	maxRedirects int
	maxBodyBytes int64
	userAgent    string
}

type clientPolicy struct {
	timeout      time.Duration
	dialTimeout  time.Duration
	transport    *http.Transport
	safeMode     bool
	allowPrivate bool
	allowHTTP    bool
	allowedPorts []int
	maxRedirects int
	maxBodyBytes int64
	userAgent    string
}

// NewClient builds a client with TLS verification, HTTP(S)-only requests,
// redirect refusal, and bounded telemetry. It adds no application-level retries;
// standard library transport behavior is otherwise unchanged unless opt-in
// safety options (such as BlockPrivateNetworks, MaxRedirects, or MaxBodyBytes)
// are configured.
func NewClient(options Options) (*Client, error) {
	return newClientWithPolicy(clientPolicy{
		timeout:      options.Timeout,
		transport:    options.Transport,
		safeMode:     options.BlockPrivateNetworks,
		allowPrivate: false,
		allowHTTP:    options.AllowHTTP,
		allowedPorts: options.AllowedPorts,
		maxRedirects: options.MaxRedirects,
		maxBodyBytes: options.MaxBodyBytes,
		userAgent:    options.UserAgent,
	})
}

// NewSafeClient builds an SSRF-hardened Client suitable for requests whose
// destination comes from untrusted or tenant-controlled input (webhooks,
// actions, log streams, OIDC metadata). It always disables HTTP proxies,
// enforces connect-time IP/port validation via NewSafeDialer, defaults to
// HTTPS-only port 443, and defaults Timeout to 5s.
func NewSafeClient(options SafeOptions) (*Client, error) {
	if options.Timeout < 0 {
		return nil, apperr.InvalidArgument("outbound HTTP timeout must not be negative")
	}
	timeout := options.Timeout
	if timeout == 0 {
		timeout = defaultSafeTimeout
	}
	return newClientWithPolicy(clientPolicy{
		timeout:      timeout,
		dialTimeout:  options.DialTimeout,
		transport:    options.Transport,
		safeMode:     true,
		allowPrivate: options.AllowPrivate,
		allowHTTP:    options.AllowHTTP,
		allowedPorts: options.AllowedPorts,
		maxRedirects: options.MaxRedirects,
		maxBodyBytes: options.MaxBodyBytes,
		userAgent:    options.UserAgent,
	})
}

func newClientWithPolicy(p clientPolicy) (*Client, error) {
	if p.timeout < 0 {
		return nil, apperr.InvalidArgument("outbound HTTP timeout must not be negative")
	}
	if p.dialTimeout < 0 {
		return nil, apperr.InvalidArgument("outbound HTTP dial timeout must not be negative")
	}
	if p.maxRedirects < 0 {
		return nil, apperr.InvalidArgument("outbound HTTP max redirects must not be negative")
	}
	if p.maxBodyBytes < 0 {
		return nil, apperr.InvalidArgument("outbound HTTP max body bytes must not be negative")
	}
	for _, port := range p.allowedPorts {
		if port <= 0 || port > 65535 {
			return nil, apperr.InvalidArgument("outbound HTTP allowed port %d is out of range", port)
		}
	}

	transport, err := cloneTransport(p.transport)
	if err != nil {
		return nil, err
	}

	client := &Client{
		safeMode:     p.safeMode,
		blockPrivate: p.safeMode && !p.allowPrivate,
		allowHTTP:    p.allowHTTP,
		maxRedirects: p.maxRedirects,
		maxBodyBytes: p.maxBodyBytes,
		userAgent:    p.userAgent,
	}

	if p.safeMode {
		ports := make(map[int]bool)
		if len(p.allowedPorts) > 0 {
			for _, port := range p.allowedPorts {
				ports[port] = true
			}
		} else {
			ports[443] = true
			if p.allowHTTP {
				ports[80] = true
			}
		}
		client.allowedPorts = ports

		portList := make([]int, 0, len(ports))
		for port := range ports {
			portList = append(portList, port)
		}
		dialTimeout := p.dialTimeout
		if dialTimeout == 0 {
			if p.timeout > 0 {
				dialTimeout = p.timeout
			} else {
				dialTimeout = 30 * time.Second
			}
		}
		dialer := NewSafeDialer(SafeDialerOptions{
			Timeout:      dialTimeout,
			KeepAlive:    30 * time.Second,
			AllowedPorts: portList,
			AllowPrivate: p.allowPrivate,
		})
		// Proxy must always be nil in safe mode; routing through a proxy makes
		// net.Dialer.Control observe the proxy's address instead of the target's.
		transport.Proxy = nil
		transport.DialContext = dialer.DialContext
		transport.Dial = nil
	}

	client.http = &http.Client{
		Transport: InstrumentTransport(transport),
		Timeout:   p.timeout,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if client.maxRedirects == 0 {
				outboundstate.RefuseRedirect(request)
				return apperr.PermissionDenied("outbound HTTP redirects are forbidden")
			}
			if len(via) > client.maxRedirects {
				outboundstate.RefuseRedirect(request)
				return apperr.PermissionDenied("outbound HTTP redirect limit exceeded").WithCause(ErrTooManyRedirects)
			}
			if err := client.checkURL(request.URL, hostFilterFromContext(request.Context())); err != nil {
				outboundstate.RefuseRedirect(request)
				return err
			}
			if len(via) > 0 && via[0] != nil && via[0].URL != nil &&
				(!strings.EqualFold(via[0].URL.Scheme, request.URL.Scheme) || !strings.EqualFold(via[0].URL.Host, request.URL.Host)) {
				for name := range request.Header {
					switch strings.ToLower(name) {
					case "authorization", "cookie", "proxy-authorization", "x-service-authorization", "x-api-key", "x-auth-token":
						delete(request.Header, name)
					}
				}
			}
			return nil
		},
	}
	return client, nil
}

func cloneTransport(base *http.Transport) (*http.Transport, error) {
	if base == nil {
		var ok bool
		base, ok = http.DefaultTransport.(*http.Transport)
		if !ok || base == nil {
			return nil, apperr.Internal(errors.New("default transport is not a standard HTTP transport"))
		}
	}
	transport := base.Clone()
	if transport.DialTLS != nil || transport.DialTLSContext != nil || len(transport.TLSNextProto) != 0 {
		return nil, apperr.InvalidArgument("outbound HTTP client forbids custom TLS dialers and protocol handlers")
	}
	if transport.Protocols != nil && transport.Protocols.UnencryptedHTTP2() {
		return nil, apperr.InvalidArgument("outbound HTTP client forbids unencrypted HTTP/2")
	}
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	} else {
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	}
	tlsConfig := transport.TLSClientConfig
	if tlsConfig.InsecureSkipVerify || tlsConfig.KeyLogWriter != nil ||
		(tlsConfig.MinVersion != 0 && tlsConfig.MinVersion < tls.VersionTLS12) ||
		(tlsConfig.MaxVersion != 0 && tlsConfig.MaxVersion < tls.VersionTLS12) {
		return nil, apperr.InvalidArgument("outbound HTTP client requires verified TLS 1.2 or newer")
	}
	if tlsConfig.MinVersion == 0 {
		tlsConfig.MinVersion = tls.VersionTLS12
	}
	if tlsConfig.RootCAs != nil {
		tlsConfig.RootCAs = tlsConfig.RootCAs.Clone()
	}
	return transport, nil
}

// Do performs one request. The request context controls cancellation and
// deadline; response bodies remain the caller's responsibility to close.
func (c *Client) Do(request *http.Request) (*http.Response, error) {
	return c.do(request, nil)
}

// DoWithHostFilter performs one request while invoking filter(hostname) on the
// initial URL and on every redirect hop before dialing. Passing a nil filter is
// equivalent to Do.
func (c *Client) DoWithHostFilter(request *http.Request, filter HostFilter) (*http.Response, error) {
	return c.do(request, filter)
}

func (c *Client) do(request *http.Request, filter HostFilter) (*http.Response, error) {
	if c == nil || c.http == nil || request == nil || request.URL == nil {
		return nil, apperr.InvalidArgument("outbound HTTP client and request are required")
	}
	if err := c.checkURL(request.URL, filter); err != nil {
		return nil, err
	}
	req := request
	ctx := req.Context()
	if filter != nil {
		ctx = withHostFilter(ctx, filter)
	}
	if c.userAgent != "" && req.Header.Get("User-Agent") == "" {
		req = req.Clone(ctx)
		if req.Header == nil {
			req.Header = make(http.Header)
		}
		req.Header.Set("User-Agent", c.userAgent)
	} else if filter != nil {
		req = req.WithContext(ctx)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if errors.Is(err, ErrBlockedAddress) {
			return nil, apperr.PermissionDenied("outbound destination address is blocked").WithCause(ErrBlockedAddress)
		}
		if errors.Is(err, ErrDisallowedPort) {
			return nil, apperr.InvalidArgument("outbound destination port is not allowed").WithCause(ErrDisallowedPort)
		}
		if errors.Is(err, ErrTooManyRedirects) {
			return nil, apperr.PermissionDenied("outbound HTTP redirect limit exceeded").WithCause(ErrTooManyRedirects)
		}
		if ae, ok := errors.AsType[*apperr.Error](err); ok {
			return nil, ae
		}
		return nil, apperr.Unavailable(safeTransportError{cause: err})
	}
	if c.maxBodyBytes > 0 && resp != nil && resp.Body != nil && resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body = newLimitedBody(resp.Body, c.maxBodyBytes)
	}
	return resp, nil
}

// ValidateURL validates raw against this client's URL policy (scheme, host,
// credentials, allowed ports, and literal non-public IP blocking when enabled)
// without performing DNS resolution or any network I/O.
func (c *Client) ValidateURL(raw string) error {
	if c == nil || c.http == nil {
		return apperr.InvalidArgument("outbound HTTP client is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return apperr.InvalidArgument("outbound HTTP URL is invalid")
	}
	return c.checkURL(u, nil)
}

func (c *Client) checkURL(u *url.URL, filter HostFilter) error {
	if u == nil {
		return apperr.InvalidArgument("outbound HTTP request requires a URL")
	}
	if c.safeMode {
		switch u.Scheme {
		case "https":
		case "http":
			if !c.allowHTTP {
				return apperr.InvalidArgument("outbound HTTP request requires HTTPS")
			}
		default:
			return apperr.InvalidArgument("outbound HTTP request requires an HTTP(S) URL")
		}
	} else if u.Scheme != "http" && u.Scheme != "https" {
		return apperr.InvalidArgument("outbound HTTP request requires an HTTP(S) URL without credentials or fragment")
	}
	host := u.Hostname()
	if host == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return apperr.InvalidArgument("outbound HTTP request requires an HTTP(S) URL without credentials or fragment")
	}
	if c.safeMode {
		var port int
		if rawPort := u.Port(); rawPort != "" {
			p, err := strconv.Atoi(rawPort)
			if err != nil || p <= 0 || p > 65535 {
				return apperr.InvalidArgument("outbound destination port is not allowed").WithCause(ErrDisallowedPort)
			}
			port = p
		} else if u.Scheme == "https" {
			port = 443
		} else {
			port = 80
		}
		if !c.allowedPorts[port] {
			return apperr.InvalidArgument("outbound destination port is not allowed").WithCause(ErrDisallowedPort)
		}
	}
	if c.blockPrivate {
		if ip, err := netip.ParseAddr(host); err == nil && !IsPublicAddr(ip) {
			return apperr.PermissionDenied("outbound destination address is blocked").WithCause(ErrBlockedAddress)
		}
	}
	if filter != nil {
		if err := filter(host); err != nil {
			if ae, ok := errors.AsType[*apperr.Error](err); ok {
				return ae
			}
			return apperr.PermissionDenied("outbound destination host is not allowed").WithCause(err)
		}
	}
	return nil
}

type hostFilterContextKey struct{}

func withHostFilter(ctx context.Context, filter HostFilter) context.Context {
	return context.WithValue(ctx, hostFilterContextKey{}, filter)
}

func hostFilterFromContext(ctx context.Context) HostFilter {
	filter, _ := ctx.Value(hostFilterContextKey{}).(HostFilter)
	return filter
}

type limitedBody struct {
	rc        io.ReadCloser
	remaining int64
	exceeded  bool
}

func newLimitedBody(rc io.ReadCloser, limit int64) *limitedBody {
	return &limitedBody{rc: rc, remaining: limit}
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.exceeded {
		return 0, errResponseTooLarge()
	}
	if len(p) == 0 {
		return 0, nil
	}
	if b.remaining == 0 {
		var probe [1]byte
		n, err := b.rc.Read(probe[:])
		if n > 0 {
			b.exceeded = true
			return 0, errResponseTooLarge()
		}
		if err != nil {
			return 0, err
		}
		return 0, nil
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.rc.Read(p)
	b.remaining -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error {
	return b.rc.Close()
}

func errResponseTooLarge() error {
	return apperr.New(
		apperr.CodeUnavailable,
		http.StatusBadGateway,
		"outbound HTTP response body exceeds limit",
	).WithCause(ErrResponseTooLarge)
}

// CloseIdleConnections releases pooled connections owned by this client.
func (c *Client) CloseIdleConnections() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}

type safeTransportError struct{ cause error }

func (e safeTransportError) Error() string { return "outbound HTTP transport failed" }
func (e safeTransportError) Unwrap() error { return e.cause }

type instrumentedTransport struct{ base http.RoundTripper }

// InstrumentTransport adds bounded HTTP client spans and metrics without
// changing the base transport's security, timeout or redirect policy. A nil
// transport uses http.DefaultTransport; wrapping its own result is idempotent.
// It propagates only W3C trace context, never baggage or incoming trace headers.
// Ordinary spans end at response-body EOF/Close; an HTTP 101 span ends at the
// handshake and leaves the upgraded bidirectional body unchanged.
func InstrumentTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if _, ok := base.(*instrumentedTransport); ok {
		return base
	}
	return &instrumentedTransport{base: base}
}

func (t *instrumentedTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t *instrumentedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request == nil {
		return nil, apperr.InvalidArgument("outbound HTTP request is required")
	}
	method := normalizeMethod(request.Method)
	ctx, span := otel.Tracer("github.com/forgeplex/appkit/outbound").Start(
		request.Context(), "HTTP "+method, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("http.request.method", method)),
	)
	started := time.Now()
	state := &outboundstate.State{}
	ctx = outboundstate.WithContext(ctx, state)
	cloned := request.Clone(ctx)
	if cloned.Header == nil {
		cloned.Header = make(http.Header)
	}
	for name := range cloned.Header {
		switch strings.ToLower(name) {
		case "traceparent", "tracestate", "baggage":
			delete(cloned.Header, name)
		}
	}
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(cloned.Header))
	response, err := t.base.RoundTrip(cloned)
	statusClass := "other"
	failedStatus := false
	if response != nil {
		// Keep the actual request's sanitized headers, adding only observation
		// state to an independent copy. CheckRedirect can then report refusal
		// even when http.Client.Timeout hides the instrumented response body.
		sent := response.Request
		if sent == nil {
			sent = cloned
		}
		response.Request = sent.WithContext(outboundstate.WithContext(sent.Context(), state))
		failedStatus = response.StatusCode >= http.StatusBadRequest
		if response.StatusCode >= 100 && response.StatusCode < 600 {
			statusClass = fmt.Sprintf("%dxx", response.StatusCode/100)
		}
		span.SetAttributes(attribute.Int("http.response.status_code", response.StatusCode))
	}
	var finishOnce sync.Once
	finish := func(callErr error) {
		finishOnce.Do(func() {
			if callErr == nil && state.RedirectRefused.Load() {
				callErr = apperr.PermissionDenied("outbound HTTP redirects are forbidden")
			}
			if callErr == nil && failedStatus {
				callErr = errors.New("outbound HTTP response failed")
			}
			if callErr != nil {
				span.RecordError(errors.New("outbound HTTP request failed"))
				span.SetStatus(codes.Error, "outbound HTTP request failed")
			}
			metrics.HTTPClientCall(ctx, method, statusClass, callErr, started)
			span.End()
		})
	}
	if err != nil {
		finish(err)
	} else if response == nil || response.Body == nil || response.StatusCode == http.StatusSwitchingProtocols {
		finish(nil)
	} else {
		response.Body = &observedBody{ReadCloser: response.Body, finish: finish}
	}
	return response, err
}

type observedBody struct {
	io.ReadCloser
	finish func(error)
}

func (body *observedBody) Read(p []byte) (int, error) {
	n, err := body.ReadCloser.Read(p)
	if err != nil {
		if errors.Is(err, io.EOF) {
			body.finish(nil)
		} else {
			body.finish(err)
		}
	}
	return n, err
}

func (body *observedBody) Close() error {
	err := body.ReadCloser.Close()
	body.finish(err)
	return err
}

func normalizeMethod(method string) string {
	switch strings.ToUpper(method) {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE":
		return strings.ToUpper(method)
	default:
		return "OTHER"
	}
}

var _ http.RoundTripper = (*instrumentedTransport)(nil)
