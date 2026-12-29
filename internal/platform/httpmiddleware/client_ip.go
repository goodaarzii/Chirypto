package httpmiddleware

import (
	"net"
	"net/netip"
	"strings"
)

const (
	maximumForwardedForBytes = 4096
	maximumForwardedForHops  = 32
)

func ClientIP(remoteAddr string, forwardedFor []string, trustedProxies []netip.Prefix) (netip.Addr, bool) {
	peer, ok := parseIP(remoteAddr)
	if !ok {
		return netip.Addr{}, false
	}
	if !isTrustedProxy(peer, trustedProxies) {
		return peer, true
	}

	var forwarded []netip.Addr
	forwardedBytes := 0
	for _, value := range forwardedFor {
		forwardedBytes += len(value)
		if forwardedBytes > maximumForwardedForBytes {
			return peer, true
		}
		for _, part := range strings.Split(value, ",") {
			if len(forwarded) >= maximumForwardedForHops {
				return peer, true
			}
			address, valid := parseIP(strings.TrimSpace(part))
			if !valid {
				return peer, true
			}
			forwarded = append(forwarded, address)
		}
	}
	if len(forwarded) == 0 {
		return peer, true
	}

	client := peer
	for index := len(forwarded) - 1; index >= 0; index-- {
		if !isTrustedProxy(client, trustedProxies) {
			return client, true
		}
		client = forwarded[index]
	}
	return client, true
}

func parseIP(value string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(value)
	if err == nil {
		value = host
	}
	address, err := netip.ParseAddr(value)
	if err != nil || address.Zone() != "" {
		return netip.Addr{}, false
	}
	return address.Unmap(), true
}

func isTrustedProxy(address netip.Addr, trustedProxies []netip.Prefix) bool {
	for _, prefix := range trustedProxies {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}
