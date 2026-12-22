//go:build linux
// +build linux

package gateway

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
)

const (
	// See http://man7.org/linux/man-pages/man8/route.8.html
	file     = "/proc/net/route"
	fileIPv6 = "/proc/net/ipv6_route"

	maxNetlinkRetries = 3
)

func readRoutes() ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, fmt.Errorf("can't access %s: %w", file, err)
	}
	defer f.Close()

	bytes, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("can't read %s: %w", file, err)
	}

	return bytes, nil
}

func readRoutesIPv6() ([]byte, error) {
	f, err := os.Open(fileIPv6)
	if err != nil {
		return nil, fmt.Errorf("can't access %s: %w", fileIPv6, err)
	}
	defer f.Close()

	bytes, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("can't read %s: %w", fileIPv6, err)
	}

	return bytes, nil
}

func queryNetlink[T any](family int, parse func([]byte) (T, error)) (T, error) {
	var zero T
	for range maxNetlinkRetries {
		rib, err := syscall.NetlinkRIB(syscall.RTM_GETROUTE, family)
		if err != nil {
			return zero, err
		}
		res, err := parse(rib)
		if !errors.Is(err, errDumpInterrupted) {
			return res, err
		}
	}
	return zero, errDumpInterrupted
}

func combineFallbackError(primaryErr, fallbackErr error) error {
	var noGW *ErrNoGateway
	if errors.As(primaryErr, &noGW) {
		return primaryErr
	}
	if errors.As(fallbackErr, &noGW) {
		return fallbackErr
	}
	return errors.Join(primaryErr, fallbackErr)
}

func discoverGatewaysOSSpecific() (ips []net.IP, err error) {
	bytes, procErr := readRoutes()
	if procErr == nil {
		ips, err = parseLinuxGatewayIPs(bytes)
		if err == nil {
			return ips, nil
		}
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			return nil, err
		}
		// /proc/net/route is readable but carries no main-table default
		// (Android keeps the default in a per-network policy table), so
		// consult the netlink dump before giving up.
		procErr = err
	}
	ips, nlErr := queryNetlink(syscall.AF_INET, parseLinuxNetlinkGatewayIPs)
	if nlErr != nil {
		return nil, combineFallbackError(procErr, nlErr)
	}
	return ips, nil
}

func discoverGatewayInterfaceOSSpecific() (ip net.IP, err error) {
	bytes, procErr := readRoutes()
	if procErr == nil {
		ip, err = parseLinuxInterfaceIP(bytes)
		if err == nil {
			return ip, nil
		}
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			return nil, err
		}
		// See discoverGatewaysOSSpecific: the default may be a policy-table
		// route that /proc/net/route does not show.
		procErr = err
	}
	ip, nlErr := queryNetlink(syscall.AF_INET, parseLinuxNetlinkInterfaceIP)
	if nlErr != nil {
		return nil, combineFallbackError(procErr, nlErr)
	}
	return ip, nil
}

// IPv6 prefers Netlink so RT_TABLE_MAIN takes precedence over secondary tables
// that /proc/net/ipv6_route mixes together. If Netlink fails or finds no route
// (for example, RTA_NH_ID-only nexthop objects or a non-main table when main is
// empty), fall back to /proc/net/ipv6_route to avoid regressing v1.2.4 behavior.
func discoverGatewaysIPv6OSSpecific() (ips []net.IP, err error) {
	ips, nlErr := queryNetlink(syscall.AF_INET6, parseLinuxNetlinkIPv6GatewayIPs)
	if nlErr == nil {
		return ips, nil
	}
	bytes, procErr := readRoutesIPv6()
	if procErr != nil {
		return nil, combineFallbackError(nlErr, procErr)
	}
	ips, procErr = parseLinuxIPv6GatewayIPs(bytes)
	if procErr != nil {
		return nil, combineFallbackError(nlErr, procErr)
	}
	return ips, nil
}

func discoverGatewayInterfaceIPv6OSSpecific() (ip net.IP, err error) {
	ip, nlErr := queryNetlink(syscall.AF_INET6, parseLinuxNetlinkIPv6InterfaceIP)
	if nlErr == nil {
		return ip, nil
	}
	bytes, procErr := readRoutesIPv6()
	if procErr != nil {
		return nil, combineFallbackError(nlErr, procErr)
	}
	ip, procErr = parseLinuxIPv6InterfaceIP(bytes)
	if procErr != nil {
		return nil, combineFallbackError(nlErr, procErr)
	}
	return ip, nil
}
