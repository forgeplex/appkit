package httpserver

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract"
)

// SSEProxy binds a generated server-stream producer to one authenticated origin.
// Each invocation gets a fresh stream, credential, budget and application cursor.
type SSEProxy struct {
	origin string
	config SSEClientConfig
	secure contract.SecureClientOptions
}

// NewSSEProxy validates transport options without dialing the peer. System,
// method and cursor come exclusively from each generated method invocation.
func NewSSEProxy(origin string, cfg SSEClientConfig, secure contract.SecureClientOptions) (*SSEProxy, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" && u.Path != "/" || u.RawPath != "" || secure.AllowInsecureHTTP {
		return nil, apperr.InvalidArgument("SSE proxy requires an HTTPS origin")
	}
	cfg.System, cfg.Method, cfg.LastEventID = "proxy", "proxy", ""
	if err := validateSSEClientConfig(cfg); err != nil {
		return nil, err
	}
	if _, err := contract.NewSecureHTTPClient(origin, secure); err != nil {
		return nil, err
	}
	return &SSEProxy{origin: strings.TrimSuffix(origin, "/"), config: cfg, secure: secure}, nil
}

// ForwardSSE forwards DTOs synchronously. The sender must honor ctx. There is
// no additional queue, reconnect or replay. Close errors remain inspectable.
func ForwardSSE[Request, Event any](ctx context.Context, proxy *SSEProxy, system, method, path, cursor string, request Request, send func(context.Context, Event) error) (result error) {
	if proxy == nil || ctx == nil || send == nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "?#") {
		return apperr.InvalidArgument("invalid SSE proxy invocation")
	}
	cfg := proxy.config
	cfg.System, cfg.Method, cfg.LastEventID = system, method, cursor
	ctx, cancel := context.WithTimeout(ctx, cfg.Stream.MaxDuration)
	defer cancel()
	stream, err := DialSecureSSE[Request, Event](ctx, proxy.origin+path, cfg, proxy.secure, request)
	if err != nil {
		return err
	}
	defer func() {
		if err := stream.Close(); err != nil {
			result = errors.Join(result, err)
		}
	}()
	for {
		ev, err := stream.Recv(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := send(ctx, ev.Data); err != nil {
			return err
		}
	}
}
