//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package gateway

import (
	"net"
	"syscall"
	"testing"

	"golang.org/x/net/route"
)

func makeRouteAddrs(dst, gw, mask route.Addr) []route.Addr {
	n := max(syscall.RTAX_DST, syscall.RTAX_GATEWAY, syscall.RTAX_NETMASK)
	addrs := make([]route.Addr, n+1)
	addrs[syscall.RTAX_DST] = dst
	addrs[syscall.RTAX_GATEWAY] = gw
	addrs[syscall.RTAX_NETMASK] = mask
	return addrs
}

func TestFilterDefaultGateways(t *testing.T) {
	msgs := []route.Message{
		// Default IPv4 route (keep)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Index: 4,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{192, 168, 1, 1}},
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
			),
		},
		// Duplicate default IPv4 route (dedupe)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Index: 5,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{192, 168, 1, 1}},
				nil,
			),
		},
		// Host route to 0.0.0.0/32 with nil netmask (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY | syscall.RTF_HOST,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{10, 0, 0, 99}},
				nil,
			),
		},
		// IPv4 default via IPv6 gateway (skip in AF_INET)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet6Addr{IP: [16]byte{0xfe, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}},
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
			),
		},
		// Non-default 127/8 loopback route (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{127, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{127, 0, 0, 1}},
				&route.Inet4Addr{IP: [4]byte{255, 0, 0, 0}},
			),
		},
		// Zero dst but non-zero netmask (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{10, 0, 0, 1}},
				&route.Inet4Addr{IP: [4]byte{255, 0, 0, 0}},
			),
		},
		// Missing RTF_GATEWAY flag (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{10, 0, 0, 2}},
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
			),
		},
		// Missing RTF_UP flag (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_GATEWAY,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{10, 0, 0, 3}},
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
			),
		},
		// RTF_REJECT flag (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY | syscall.RTF_REJECT,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{10, 0, 0, 4}},
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
			),
		},
		// RTF_BLACKHOLE flag (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY | syscall.RTF_BLACKHOLE,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{10, 0, 0, 5}},
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
			),
		},
	}

	got := filterDefaultGateways(msgs, syscall.AF_INET)
	if len(got) != 1 || !got[0].Equal(net.IPv4(192, 168, 1, 1)) {
		t.Fatalf("got %v, want [192.168.1.1]", got)
	}

	routes := filterDefaultRoutes(msgs, syscall.AF_INET)
	if len(routes) != 2 || routes[0].ifIndex != 4 {
		t.Fatalf("got routes %+v, want first ifIndex 4", routes)
	}

	v6Msgs := []route.Message{
		// Host route ::/128 (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY | syscall.RTF_HOST,
			Addrs: makeRouteAddrs(
				&route.Inet6Addr{},
				&route.Inet6Addr{IP: [16]byte{0xfe, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 9}},
				nil,
			),
		},
		// Unspecified :: gateway (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Addrs: makeRouteAddrs(
				&route.Inet6Addr{},
				&route.Inet6Addr{},
				&route.Inet6Addr{},
			),
		},
		// macOS utun bare fe80:: placeholder after KAME scope stripping (skip)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Addrs: makeRouteAddrs(
				&route.Inet6Addr{},
				&route.Inet6Addr{IP: [16]byte{0xfe, 0x80}},
				&route.Inet6Addr{},
			),
		},
		// Valid IPv6 default (keep)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Addrs: makeRouteAddrs(
				&route.Inet6Addr{},
				&route.Inet6Addr{IP: [16]byte{0xfe, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}},
				&route.Inet6Addr{},
			),
		},
	}
	got6 := filterDefaultGateways(v6Msgs, syscall.AF_INET6)
	if len(got6) != 1 || got6[0].String() != "fe80::1" {
		t.Fatalf("got6 %v, want [fe80::1]", got6)
	}
}
