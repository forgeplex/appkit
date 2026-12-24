package httpbinding

import (
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BidiSubprotocol is offered and selected by the V2 WebSocket transport.
// Native HTTP upgrades are free to negotiate their own protocol.
const BidiSubprotocol = "appkit.contract.bidi.v1"

// ResponseHeader is shared by DSL validation and the writer. Dynamic is
// true only for a declared string placeholder, never for a value to send.
// Do not include header values in errors or accept transport, identity,
// proxy instruction or browser security headers as application metadata.
func ResponseHeader(name, value string, dynamic bool) (string, error) {
	const invalid = "invalid or reserved response header"
	key := http.CanonicalHeaderKey(name)
	switch key {
	case "Cache-Control", "Content-Disposition", "Etag", "Last-Modified", "Link", "Location", "Retry-After", "Vary":
	case "X-Step-Up", "X-Caller", "X-Action-Auth-Id", "X-Service-Authorization", "X-Tenant-Id", "X-Merchant-Id",
		"X-Request-Id", "X-Idempotency-Key", "X-Real-Ip", "X-Client-Ip", "X-Frame-Options", "X-Content-Type-Options",
		"X-Xss-Protection", "X-Sendfile", "X-Rewrite-Url", "X-Original-Url":
		return "", errors.New(invalid)
	default:
		if !strings.HasPrefix(key, "X-") || !validCustomHeader(key[2:]) {
			return "", errors.New(invalid)
		}
		for _, prefix := range []string{"X-Actor-", "X-Forwarded-", "X-Accel-", "X-Auth-", "X-Envoy-", "X-Proxy-", "X-Appkit-"} {
			if strings.HasPrefix(key, prefix) {
				return "", errors.New(invalid)
			}
		}
	}
	if dynamic != (value == "") || strings.TrimSpace(value) != value || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", errors.New("invalid response header value")
	}
	return key, nil
}

func validCustomHeader(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") || strings.HasSuffix(s, "-") {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '-') {
			return false
		}
	}
	return true
}
