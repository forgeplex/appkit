package outbound

import (
	"net/netip"
	"testing"
)

func FuzzIsPublicAddr(f *testing.F) {
	f.Add([]byte{127, 0, 0, 1}, "")
	f.Add([]byte{10, 0, 0, 1}, "")
	f.Add([]byte{100, 64, 0, 1}, "")
	f.Add([]byte{169, 254, 169, 254}, "")
	f.Add([]byte{8, 8, 8, 8}, "")
	f.Add([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 127, 0, 0, 1}, "")
	f.Add([]byte{0xfe, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}, "eth0")

	f.Fuzz(func(t *testing.T, raw []byte, zone string) {
		addr, ok := netip.AddrFromSlice(raw)
		if !ok {
			return
		}
		if zone != "" && addr.Is6() {
			withZone := addr.WithZone(zone)
			if IsPublicAddr(withZone) {
				t.Fatalf("IPv6 address with zone %q must never be public", withZone)
			}
		}
		pub := IsPublicAddr(addr)
		// Invariant 1: IPv4-mapped IPv6 must agree with its unmapped IPv4 form.
		if addr.Is4In6() {
			if pub != IsPublicAddr(addr.Unmap()) {
				t.Fatalf("4-in-6 mismatch: IsPublicAddr(%s)=%v vs Unmap(%s)=%v", addr, pub, addr.Unmap(), IsPublicAddr(addr.Unmap()))
			}
		}
		// Invariant 2: standard non-public predicates must never be accepted.
		u := addr.Unmap()
		if pub && (u.IsLoopback() || u.IsPrivate() || u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() || u.IsMulticast() || u.IsUnspecified() || !u.IsGlobalUnicast()) {
			t.Fatalf("non-public addr %s classified as public", addr)
		}
	})
}
