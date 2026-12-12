package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/internal/outboundstate"
)

const defaultResponseLimit = 1 << 20

// Response holds a buffered HTTP result. StatusCode and Header remain available
// on read or decode failure. Body is populated only after a complete read or
// successful decode.
type Response[T any] struct {
	StatusCode int
	Header     http.Header
	Body       T
}

// Execute sends a request and closes the response after buffering it. As with
// Do, non-2xx responses are data. A nil filter accepts hosts allowed by the
// client. Use Do or DoWithHostFilter for streaming and protocol upgrades.
//
// Execute defaults to 1 MiB if MaxBodyBytes is unset and 5s if neither a client
// timeout nor a request deadline is set. Only GET and HEAD may follow redirects.
// It never retries an ambiguous write. A transport or read error does not imply
// that a write failed upstream.
func (c *Client) Execute(req *http.Request, filter HostFilter) (Response[[]byte], error) {
	var result Response[[]byte]
	if c == nil || c.http == nil || req == nil {
		return result, apperr.InvalidArgument("outbound HTTP client and request are required")
	}

	// Keep the transport, connection pool and instrumentation shared. Only the
	// per-call policy changes, so concurrent Do calls retain their own budgets.
	client := *c
	hc := *c.http
	client.http = &hc
	if client.maxBodyBytes == 0 {
		client.maxBodyBytes = defaultResponseLimit
	}
	if _, ok := req.Context().Deadline(); !ok && hc.Timeout == 0 {
		hc.Timeout = defaultSafeTimeout
	}
	if req.Method != "" && req.Method != http.MethodGet && req.Method != http.MethodHead {
		req = req.WithContext(req.Context())
		req.GetBody = nil
		// net/http treats even a bodyless POST with an idempotency header as
		// replayable on a reused connection. Give it a one-shot empty body.
		_, keyed := req.Header["Idempotency-Key"]
		_, legacyKeyed := req.Header["X-Idempotency-Key"]
		if (keyed || legacyKeyed) && (req.Body == nil || req.Body == http.NoBody) {
			req.Body = io.NopCloser(http.NoBody)
		}
		hc.CheckRedirect = func(next *http.Request, _ []*http.Request) error {
			outboundstate.RefuseRedirect(next)
			return apperr.PermissionDenied("outbound HTTP redirects are forbidden")
		}
	}

	resp, err := client.DoWithHostFilter(req, filter)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	result.StatusCode, result.Header = resp.StatusCode, resp.Header
	if resp.StatusCode == http.StatusSwitchingProtocols {
		return result, apperr.New(apperr.CodeUnavailable, http.StatusBadGateway, "unexpected outbound HTTP protocol upgrade")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		if errors.Is(err, ErrResponseTooLarge) {
			return result, err
		}
		return result, apperr.Unavailable(safeTransportError{cause: err})
	}
	result.Body = body
	return result, nil
}

// JSONRequest describes an external HTTP call. A nil Body omits the request
// body. Other values use encoding/json, including json.RawMessage for preencoded
// payloads. The caller retains ownership of Header.
type JSONRequest struct {
	Method     string
	URL        string
	Header     http.Header
	Body       any
	HostFilter HostFilter
}

// DoJSON sends one request via Execute and decodes a single non-null JSON value
// on success. HEAD, 204 and 205 return the zero value of T. Non-2xx responses
// return an error with the HTTP status available in Response. Use Execute to
// inspect a provider-specific error body or send an already signed request.
func DoJSON[T any](ctx context.Context, client *Client, input JSONRequest) (Response[T], error) {
	var result Response[T]
	var body io.Reader
	if input.Body != nil {
		data, err := json.Marshal(input.Body)
		if err != nil {
			return result, apperr.InvalidArgument("outbound JSON request cannot be encoded")
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, input.Method, input.URL, body)
	if err != nil {
		return result, apperr.InvalidArgument("outbound HTTP request is invalid")
	}
	for key, values := range input.Header {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}

	raw, err := client.Execute(req, input.HostFilter)
	result.StatusCode, result.Header = raw.StatusCode, raw.Header
	if err != nil {
		return result, err
	}
	if raw.StatusCode < 200 || raw.StatusCode >= 300 {
		return result, apperr.New(apperr.CodeUnavailable, http.StatusBadGateway, "outbound HTTP response was not successful")
	}
	if req.Method == http.MethodHead || raw.StatusCode == http.StatusNoContent || raw.StatusCode == http.StatusResetContent {
		return result, nil
	}

	var value T
	dec := json.NewDecoder(bytes.NewReader(raw.Body))
	dec.UseNumber()
	if bytes.Equal(bytes.TrimSpace(raw.Body), []byte("null")) ||
		dec.Decode(&value) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return result, apperr.New(apperr.CodeUnavailable, http.StatusBadGateway, "invalid outbound JSON response")
	}
	result.Body = value
	return result, nil
}
