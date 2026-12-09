package outbound

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// Sentinel errors surfaced by SSRF-hardened dialers and outbound HTTP clients.
// Callers may test them with errors.Is in addition to apperr.Is.
var (
	// ErrBlockedAddress indicates a destination resolved to a non-public IP or
	// disallowed network type and was blocked by SSRF policy.
	ErrBlockedAddress = errors.New("outbound destination address is blocked")
	// ErrDisallowedPort indicates a destination port is not in the allowed port set.
	ErrDisallowedPort = errors.New("outbound destination port is not allowed")
	// ErrTooManyRedirects indicates the upstream exceeded Options.MaxRedirects.
	ErrTooManyRedirects = errors.New("outbound HTTP redirect limit exceeded")
	// ErrResponseTooLarge indicates the decompressed response body exceeded Options.MaxBodyBytes.
	ErrResponseTooLarge = errors.New("outbound HTTP response body exceeds limit")
)

// SafeDialerOptions configures connect-time SSRF enforcement for TCP dialers
// used by HTTP clients, SMTP adapters, webhooks, and log streams.
type SafeDialerOptions struct {
	// Timeout is the maximum amount of time a dial waits for a connection.
	Timeout time.Duration
	// KeepAlive specifies the interval between keep-alive probes.
	KeepAlive time.Duration
	// AllowedPorts restricts target TCP ports when non-empty. If empty, the
	// dialer permits any valid TCP port while still enforcing IP checks.
	AllowedPorts []int
	// AllowPrivate disables the non-public IP check. Intended solely as an
	// ops-only escape hatch for local development and tests; never expose to
	// untrusted tenant configuration. AllowedPorts and TCP-only checks remain
	// enforced even when AllowPrivate is true.
	AllowPrivate bool
}

// NewSafeDialer returns a *net.Dialer whose Control hook validates the resolved
// destination IP and port immediately before connect(2), preventing DNS
// rebinding attacks across HTTP, SMTP, and other TCP protocols.
func NewSafeDialer(opts SafeDialerOptions) *net.Dialer {
	enforcePorts := len(opts.AllowedPorts) > 0
	ports := make(map[int]bool, len(opts.AllowedPorts))
	for _, port := range opts.AllowedPorts {
		if port > 0 && port <= 65535 {
			ports[port] = true
		}
	}
	return &net.Dialer{
		Timeout:   opts.Timeout,
		KeepAlive: opts.KeepAlive,
		Control:   safeControl(opts.AllowPrivate, enforcePorts, ports),
	}
}

func safeControl(allowPrivate, enforcePorts bool, ports map[int]bool) func(string, string, syscall.RawConn) error {
	return func(network, address string, _ syscall.RawConn) error {
		switch network {
		case "tcp", "tcp4", "tcp6":
		default:
			return fmt.Errorf("%w: unsupported network %q", ErrBlockedAddress, network)
		}
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("%w: invalid destination address", ErrBlockedAddress)
		}
		if enforcePorts && !ports[int(ap.Port())] {
			return fmt.Errorf("%w: port %d", ErrDisallowedPort, ap.Port())
		}
		if !allowPrivate && !IsPublicAddr(ap.Addr()) {
			return fmt.Errorf("%w: non-public address", ErrBlockedAddress)
		}
		return nil
	}
}
