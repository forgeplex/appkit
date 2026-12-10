package outbound

import "net/netip"

// blockedPrefixes lists non-public IPv4 and IPv6 ranges that netip.Addr's
// built-in predicates (IsLoopback, IsPrivate, IsLinkLocal*, IsMulticast,
// IsUnspecified, IsGlobalUnicast) do not classify as non-public, yet can route
// back to internal infrastructure or transition tunnels.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // RFC 1122/6890 "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // RFC 6598 CGNAT (incl. cloud metadata e.g. 100.100.100.200)
	netip.MustParsePrefix("192.0.0.0/24"),    // RFC 6890 IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // RFC 5737 TEST-NET-1 documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // RFC 2544 network benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // RFC 5737 TEST-NET-2 documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // RFC 5737 TEST-NET-3 documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // RFC 1112 reserved / Class E (incl. 255.255.255.255)
	netip.MustParsePrefix("::/96"),           // Deprecated IPv4-compatible IPv6
	netip.MustParsePrefix("::ffff:0:0:0/96"), // RFC 2765 IPv4-translated IPv6
	netip.MustParsePrefix("64:ff9b::/96"),    // RFC 6052 NAT64 well-known prefix
	netip.MustParsePrefix("64:ff9b:1::/48"),  // RFC 8215 NAT64 local-use prefix
	netip.MustParsePrefix("100::/64"),        // RFC 6666 discard-only
	netip.MustParsePrefix("2001::/32"),       // RFC 4380 Teredo tunneling
	netip.MustParsePrefix("2001:2::/48"),     // RFC 5180 IPv6 benchmarking
	netip.MustParsePrefix("2001:10::/28"),    // RFC 4843 deprecated ORCHID
	netip.MustParsePrefix("2001:20::/28"),    // RFC 7343 ORCHIDv2
	netip.MustParsePrefix("2001:db8::/32"),   // RFC 3849 IPv6 documentation
	netip.MustParsePrefix("2002::/16"),       // RFC 3056 6to4 tunneling
}

// IsPublicAddr reports whether addr is a routable public unicast IP address.
//
// It unmaps IPv4-mapped IPv6 addresses (e.g. ::ffff:127.0.0.1) before checking,
// requires global unicast with no IPv6 zone identifier, and rejects loopback,
// private, link-local, CGNAT (100.64.0.0/10), multicast, unspecified,
// broadcast, documentation/benchmark/reserved, and IPv4/IPv6 transition ranges
// (IPv4-compatible, IPv4-translated, NAT64, Teredo, 6to4).
//
// Callers should apply this check to resolved socket addresses at connect time
// (via NewSafeDialer) rather than trusting hostnames before DNS resolution.
func IsPublicAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	switch {
	case addr.IsUnspecified(),
		addr.IsLoopback(),
		addr.IsLinkLocalUnicast(),
		addr.IsLinkLocalMulticast(),
		addr.IsInterfaceLocalMulticast(),
		addr.IsMulticast(),
		addr.IsPrivate(),
		!addr.IsGlobalUnicast():
		return false
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}
