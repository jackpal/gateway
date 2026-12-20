//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package gateway

import (
	"net"
	"slices"
	"syscall"

	"golang.org/x/net/route"
)

// macOS installs scoped IPv6 default routes such as "default fe80::%utun0 UGcIg"
// whose gateway IP becomes bare fe80:: after x/net/route strips the embedded
// KAME scope ID. Skip this placeholder address.
var linkLocalZero = [16]byte{0xfe, 0x80}

type bsdDefaultRoute struct {
	gateway net.IP
	ifIndex int
	scoped  bool
}

func isZeroRouteAddr(addr route.Addr) bool {
	switch sa := addr.(type) {
	case *route.Inet4Addr:
		return sa.IP == [4]byte{}
	case *route.Inet6Addr:
		return sa.IP == [16]byte{}
	default:
		return false
	}
}

func isZeroRouteAddrForFamily(addr route.Addr, family int) bool {
	switch family {
	case syscall.AF_INET:
		sa, ok := addr.(*route.Inet4Addr)
		return ok && sa.IP == [4]byte{}
	case syscall.AF_INET6:
		sa, ok := addr.(*route.Inet6Addr)
		return ok && sa.IP == [16]byte{}
	default:
		return false
	}
}

func filterDefaultRoutes(msgs []route.Message, family int) []bsdDefaultRoute {
	var routes []bsdDefaultRoute
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok {
			continue
		}
		if rm.Flags&syscall.RTF_UP == 0 || rm.Flags&syscall.RTF_GATEWAY == 0 {
			continue
		}
		if rm.Flags&(syscall.RTF_HOST|syscall.RTF_REJECT|syscall.RTF_BLACKHOLE) != 0 {
			continue
		}
		if len(rm.Addrs) <= syscall.RTAX_GATEWAY || rm.Addrs[syscall.RTAX_DST] == nil || rm.Addrs[syscall.RTAX_GATEWAY] == nil {
			continue
		}
		if !isZeroRouteAddrForFamily(rm.Addrs[syscall.RTAX_DST], family) {
			continue
		}
		if len(rm.Addrs) > syscall.RTAX_NETMASK && rm.Addrs[syscall.RTAX_NETMASK] != nil && !isZeroRouteAddr(rm.Addrs[syscall.RTAX_NETMASK]) {
			continue
		}
		var ip net.IP
		switch sa := rm.Addrs[syscall.RTAX_GATEWAY].(type) {
		case *route.Inet4Addr:
			if family != syscall.AF_INET {
				continue
			}
			ip = net.IPv4(sa.IP[0], sa.IP[1], sa.IP[2], sa.IP[3])
		case *route.Inet6Addr:
			if family != syscall.AF_INET6 || sa.IP == [16]byte{} || sa.IP == linkLocalZero {
				continue
			}
			ip = make(net.IP, net.IPv6len)
			copy(ip, sa.IP[:])
		}
		if ip != nil {
			routes = append(routes, bsdDefaultRoute{
				gateway: ip,
				ifIndex: rm.Index,
				scoped:  isScopedRoute(rm.Flags),
			})
		}
	}

	// Prefer unscoped default routes over interface-scoped routes while keeping
	// scoped routes when no unscoped IP gateway exists (e.g. behind a VPN).
	slices.SortStableFunc(routes, func(a, b bsdDefaultRoute) int {
		if a.scoped == b.scoped {
			return 0
		}
		if !a.scoped {
			return -1
		}
		return 1
	})
	return routes
}

func dedupeBSDGateways(routes []bsdDefaultRoute) []net.IP {
	seen := make(map[string]bool, len(routes))
	result := make([]net.IP, 0, len(routes))
	for _, r := range routes {
		key := r.gateway.String()
		if !seen[key] {
			seen[key] = true
			result = append(result, r.gateway)
		}
	}
	return result
}

func filterDefaultGateways(msgs []route.Message, family int) []net.IP {
	return dedupeBSDGateways(filterDefaultRoutes(msgs, family))
}

func discoverDefaultRoutesByFamily(family int) ([]bsdDefaultRoute, error) {
	rib, err := route.FetchRIB(family, syscall.NET_RT_DUMP, 0)
	if err != nil {
		return nil, err
	}

	msgs, err := route.ParseRIB(syscall.NET_RT_DUMP, rib)
	if err != nil {
		return nil, err
	}

	routes := filterDefaultRoutes(msgs, family)
	if len(routes) == 0 {
		return nil, &ErrNoGateway{}
	}
	return routes, nil
}

func discoverGatewaysByFamily(family int) ([]net.IP, error) {
	routes, err := discoverDefaultRoutesByFamily(family)
	if err != nil {
		return nil, err
	}
	return dedupeBSDGateways(routes), nil
}

func discoverGatewaysOSSpecific() (ips []net.IP, err error) {
	return discoverGatewaysByFamily(syscall.AF_INET)
}

func discoverGatewaysIPv6OSSpecific() (ips []net.IP, err error) {
	return discoverGatewaysByFamily(syscall.AF_INET6)
}

func discoverGatewayInterfaceOSSpecific() (ip net.IP, err error) {
	routes, err := discoverDefaultRoutesByFamily(syscall.AF_INET)
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		if r.ifIndex > 0 {
			return getInterfaceIP4ByIndex(r.ifIndex, &interfaceGetterImpl{})
		}
	}
	return nil, &ErrNoGateway{}
}

func discoverGatewayInterfaceIPv6OSSpecific() (ip net.IP, err error) {
	routes, err := discoverDefaultRoutesByFamily(syscall.AF_INET6)
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		if r.ifIndex > 0 {
			return getInterfaceIP6ByIndex(r.ifIndex, &interfaceGetterImpl{})
		}
	}
	return nil, &ErrNoGateway{}
}
