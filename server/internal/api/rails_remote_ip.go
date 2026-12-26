package api

import (
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// ActionDispatch::RemoteIp::TRUSTED_PROXIES, which Rails uses unless
// config.action_dispatch.trusted_proxies is set (this app doesn't).
var trustedProxies = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
}

var forwardedForSeparator = regexp.MustCompile(`[,\s]+`)

// railsRemoteIP is request.remote_ip: the last address in X-Forwarded-For
// that is not a trusted proxy, else the first one, else the peer's address.
// ok is false for what Go does not read as Rack and IPAddr do: a Client-IP
// header (Rails also checks it for spoofing), or a forwarded entry that is
// not a plain IPv4 address.
func railsRemoteIP(r *http.Request) (string, bool) {
	if _, ok := r.Header["Client-Ip"]; ok {
		return "", false
	}
	remoteAddr, ok := peerAddress(r.RemoteAddr)
	if !ok {
		return "", false
	}
	forwarded, ok := forwardedIPs(r)
	if !ok {
		return "", false
	}
	slices.Reverse(forwarded)
	for _, ip := range append(slices.Clone(forwarded), remoteAddr) {
		if !trustedProxy(ip) {
			return ip, true
		}
	}
	if len(forwarded) > 0 {
		return forwarded[len(forwarded)-1], true
	}
	return remoteAddr, true
}

func peerAddress(remoteAddr string) (string, bool) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" {
		return "", false
	}
	return host, true
}

func forwardedIPs(r *http.Request) ([]string, bool) {
	values, ok := r.Header["X-Forwarded-For"]
	if !ok {
		return nil, true
	}
	header := strings.TrimSpace(strings.Join(values, ","))
	if header == "" {
		return nil, true
	}
	ips := forwardedForSeparator.Split(header, -1)
	for _, ip := range ips {
		addr, err := netip.ParseAddr(ip)
		if err != nil || !addr.Is4() || addr.String() != ip {
			return nil, false
		}
	}
	return ips, true
}

func trustedProxy(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	for _, prefix := range trustedProxies {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
