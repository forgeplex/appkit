package appkit

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/callctx"
)

type publicProxyConfig struct {
	prefixes []netip.Prefix
	repeated bool
}

// PublicClientProxies identifies the trusted proxy hops of managed public
// operations. Only an explicit proxy peer may supply X-Forwarded-For. Configure
// once per host. With no trusted proxies the connection peer is the client.
func PublicClientProxies(prefixes ...netip.Prefix) Option {
	trusted := append([]netip.Prefix{}, prefixes...)
	return func(c *appConfig) {
		c.publicPeers = publicProxyConfig{prefixes: trusted, repeated: c.publicPeers.prefixes != nil}
	}
}

func (p publicProxyConfig) valid() bool {
	return !p.repeated && !slices.ContainsFunc(p.prefixes, func(prefix netip.Prefix) bool { return !prefix.IsValid() || prefix.Addr().Is4In6() })
}

func (p publicProxyConfig) trusted(ip netip.Addr) bool {
	return slices.ContainsFunc(p.prefixes, func(prefix netip.Prefix) bool { return prefix.Contains(ip) })
}

// Do not charge an entire proxy for an unidentifiable client. An invalid
// address also masks any client identity inherited from an outer handler.
func (p publicProxyConfig) bind(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := callctx.WithClientIP(r.Context(), p.client(r))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (p publicProxyConfig) client(r *http.Request) netip.Addr {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	ip := peer.Addr()
	if err != nil {
		ip, _ = netip.ParseAddr(r.RemoteAddr)
	}
	if !ip.IsValid() || ip.Zone() != "" {
		return netip.Addr{}
	}
	ip = ip.Unmap()
	if !p.trusted(ip) {
		return ip
	}
	values := r.Header.Values("X-Forwarded-For")
	// Bound work across repeated fields, counting their comma separators.
	left := 4096
	for i, value := range values {
		if i != 0 {
			left--
		}
		if len(value) > left {
			return netip.Addr{}
		}
		left -= len(value)
	}
	for i := len(values) - 1; i >= 0; i-- {
		chain := values[i]
		for {
			pos := strings.LastIndexByte(chain, ',')
			hop, err := netip.ParseAddr(strings.TrimSpace(chain[pos+1:]))
			if err != nil || hop.Zone() != "" {
				return netip.Addr{}
			}
			hop = hop.Unmap()
			if !p.trusted(hop) {
				return hop
			}
			if pos < 0 {
				break
			}
			chain = chain[:pos]
		}
	}
	return netip.Addr{}
}
