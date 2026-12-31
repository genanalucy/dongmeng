package domain

import "net/netip"

// ClientNetwork is what every limit counts as one client: an IPv4 address, or
// the /64 of IPv6 addresses that one home or phone gets.
func ClientNetwork(ip netip.Addr) string {
	if !ip.IsValid() {
		return "unknown"
	}
	if ip.Is6() {
		if prefix, err := ip.Prefix(64); err == nil {
			return prefix.String()
		}
	}
	return ip.String()
}
