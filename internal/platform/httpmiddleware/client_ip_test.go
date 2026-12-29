package httpmiddleware

import (
	"net/netip"
	"testing"
)

func TestClientIPUsesSocketPeerUnlessProxyIsTrusted(t *testing.T) {
	trustedProxy := netip.MustParsePrefix("10.0.0.0/8")
	tests := []struct {
		name           string
		remoteAddr     string
		forwardedFor   []string
		trustedProxies []netip.Prefix
		want           string
	}{
		{
			name:         "ignores forwarded header from untrusted peer",
			remoteAddr:   "198.51.100.10:4321",
			forwardedFor: []string{"203.0.113.99"},
			want:         "198.51.100.10",
		},
		{
			name:           "uses client behind trusted proxy",
			remoteAddr:     "10.0.0.8:8080",
			forwardedFor:   []string{"203.0.113.7"},
			trustedProxies: []netip.Prefix{trustedProxy},
			want:           "203.0.113.7",
		},
		{
			name:           "walks proxy chain from nearest hop",
			remoteAddr:     "10.0.0.8:8080",
			forwardedFor:   []string{"198.51.100.99, 203.0.113.7, 10.1.0.4"},
			trustedProxies: []netip.Prefix{trustedProxy},
			want:           "203.0.113.7",
		},
		{
			name:           "falls back to peer for malformed forwarding chain",
			remoteAddr:     "10.0.0.8:8080",
			forwardedFor:   []string{"spoofed"},
			trustedProxies: []netip.Prefix{trustedProxy},
			want:           "10.0.0.8",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ClientIP(tt.remoteAddr, tt.forwardedFor, tt.trustedProxies)
			if !ok || got.String() != tt.want {
				t.Fatalf("ClientIP() = %q, %t; want %q, true", got, ok, tt.want)
			}
		})
	}
}

func TestClientIPRejectsInvalidSocketPeer(t *testing.T) {
	if got, ok := ClientIP("not-an-address", nil, nil); ok {
		t.Fatalf("ClientIP() = %q, true; want false", got)
	}
}
