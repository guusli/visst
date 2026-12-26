package ebimport

import (
	"net/netip"
	"strings"
)

var (
	nat64Network          = netip.MustParsePrefix("64:ff9b::/96")
	ipv4TranslatedNetwork = netip.MustParsePrefix("::ffff:0:0:0/96")
	sixToFourNetwork      = netip.MustParsePrefix("2002::/16")
	ipv4CompatibleNetwork = netip.MustParsePrefix("::/96")
)

// nonPublicNetworks is NetworkAddress::NON_PUBLIC_NETWORKS, with what
// IPAddr#private?, #loopback? and #link_local? cover.
var nonPublicNetworks = prefixes(
	"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
	"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
	"::/128", "64:ff9b:1::/48", "100::/64", "2001:2::/48", "2001:db8::/32", "ff00::/8",
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7",
	"127.0.0.0/8", "::1/128",
	"169.254.0.0/16", "fe80::/10",
)

func prefixes(texts ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(texts))
	for i, text := range texts {
		out[i] = netip.MustParsePrefix(text)
	}
	return out
}

// publicAddress is NetworkAddress.public?: a globally reachable address,
// an IPv6 literal carrying an IPv4 address read as that address. IPAddr
// also reads an address with a prefix length; that form is not public in
// any case Rails stores (last_psu_ip is a plain address).
func publicAddress(address string) bool {
	ip, err := netip.ParseAddr(strings.TrimSpace(address))
	if err != nil || ip.Zone() != "" {
		return false
	}
	ip = embeddedIPv4(ip)
	for _, network := range nonPublicNetworks {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

func embeddedIPv4(ip netip.Addr) netip.Addr {
	if !ip.Is6() {
		return ip
	}
	if ip.Is4In6() {
		return ip.Unmap()
	}
	bytes := ip.As16()
	low := [4]byte{bytes[12], bytes[13], bytes[14], bytes[15]}
	lowValue := uint32(low[0])<<24 | uint32(low[1])<<16 | uint32(low[2])<<8 | uint32(low[3])
	switch {
	case nat64Network.Contains(ip), ipv4TranslatedNetwork.Contains(ip):
		return netip.AddrFrom4(low)
	case ipv4CompatibleNetwork.Contains(ip) && lowValue > 1:
		return netip.AddrFrom4(low)
	case sixToFourNetwork.Contains(ip):
		return netip.AddrFrom4([4]byte{bytes[2], bytes[3], bytes[4], bytes[5]})
	}
	return ip
}
