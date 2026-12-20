//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package gateway

import (
	"net"
	"syscall"
	"testing"

	"golang.org/x/net/route"
)

func makeRouteAddrs(dst, gw, mask route.Addr) []route.Addr {
	n := syscall.RTAX_NETMASK
	if syscall.RTAX_GATEWAY > n {
		n = syscall.RTAX_GATEWAY
	}
	if syscall.RTAX_DST > n {
		n = syscall.RTAX_DST
	}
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
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{192, 168, 1, 1}},
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
			),
		},
		// Duplicate default IPv4 route (dedupe)
		&route.RouteMessage{
			Flags: syscall.RTF_UP | syscall.RTF_GATEWAY,
			Addrs: makeRouteAddrs(
				&route.Inet4Addr{IP: [4]byte{0, 0, 0, 0}},
				&route.Inet4Addr{IP: [4]byte{192, 168, 1, 1}},
				nil,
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
	}

	got := filterDefaultGateways(msgs)
	if len(got) != 1 || !got[0].Equal(net.IPv4(192, 168, 1, 1)) {
		t.Fatalf("got %v, want [192.168.1.1]", got)
	}
}
