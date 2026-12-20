//go:build darwin

package gateway

import (
	"syscall"
	"testing"

	"golang.org/x/net/route"
)

func TestDarwinScopedRouteOrdering(t *testing.T) {
	msgs := []route.Message{
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY | syscall.RTF_IFSCOPE,
			Index: 6,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{},
				&route.Inet4Addr{IP: [4]byte{192, 168, 1, 254}},
				&route.Inet4Addr{},
			),
		},
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Index: 4,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{},
				&route.Inet4Addr{IP: [4]byte{10, 0, 0, 1}},
				&route.Inet4Addr{},
			),
		},
	}

	got := filterDefaultGateways(msgs, syscall.AF_INET)
	if len(got) != 2 || got[0].String() != "10.0.0.1" || got[1].String() != "192.168.1.254" {
		t.Fatalf("got %v, want [10.0.0.1 192.168.1.254]", got)
	}

	// Keep scoped route when no unscoped gateway exists.
	gotScoped := filterDefaultGateways(msgs[:1], syscall.AF_INET)
	if len(gotScoped) != 1 || gotScoped[0].String() != "192.168.1.254" {
		t.Fatalf("gotScoped %v, want [192.168.1.254]", gotScoped)
	}
}
