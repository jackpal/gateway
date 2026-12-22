package gateway

// References
// * https://superuser.com/questions/622144/what-does-netstat-r-on-osx-tell-you-about-gateways
// * https://man.freebsd.org/cgi/man.cgi?query=netstat&sektion=1

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
)

const (
	ns_destination = "Destination"
	ns_flags       = "Flags"
	ns_netif       = "Netif"
	ns_gateway     = "Gateway"
	ns_interface   = "Interface"
)

type netstatFields map[string]int

type windowsRouteStruct struct {
	// Dotted IP address
	Gateway string

	// Dotted IP address
	Interface string
}

type linuxRouteStruct struct {
	// Name of interface
	Iface string

	// host-endian hex string
	Gateway string

	metric uint64
}

type unixRouteStruct struct {
	// Name of interface
	Iface string

	// Dotted IP address
	Gateway string
}

func fieldNum(fields []string, names ...string) int {
	// Return the zero-based index of given field in slice of field names
	for num, field := range fields {
		for _, name := range names {
			if name == field {
				return num
			}
		}
	}

	return -1
}

func discoverFields(output []byte) (int, netstatFields) {
	// Discover positions of fields of interest in netstat output
	nf := make(netstatFields, 4)

	outputLines := strings.Split(string(output), "\n")
	for lineNo, line := range outputLines {
		fields := strings.Fields(line)

		if len(fields) > 3 {
			d := fieldNum(fields, ns_destination, "Destination/Mask")
			f := fieldNum(fields, ns_flags)
			g := fieldNum(fields, ns_gateway)
			n := fieldNum(fields, ns_netif, "If", ns_interface, "Iface")
			if d >= 0 && f >= 0 && g >= 0 && n >= 0 {
				nf[ns_destination] = d
				nf[ns_flags] = f
				nf[ns_gateway] = g
				nf[ns_netif] = n

				return lineNo, nf
			}
		}
	}

	// Unable to parse column headers
	return -1, nil
}

func flagsContain(flags string, flag ...string) bool {
	// Check route table flags field for existence of specific flags
	contain := true

	for _, f := range flag {
		contain = contain && strings.Contains(flags, f)
	}

	return contain
}

func isIPv4(s string) bool {
	return net.ParseIP(s).To4() != nil
}

func parseToWindowsRouteStruct(output []byte) ([]windowsRouteStruct, error) {
	// Windows route output format is always like this:
	// ===========================================================================
	// Interface List
	// 8 ...00 12 3f a7 17 ba ...... Intel(R) PRO/100 VE Network Connection
	// 1 ........................... Software Loopback Interface 1
	// ===========================================================================
	// IPv4 Route Table
	// ===========================================================================
	// Active Routes:
	// Network Destination        Netmask          Gateway       Interface  Metric
	//           0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.100     20
	// ===========================================================================
	//
	// Windows commands are localized, so we can't just look for "Active Routes:" string
	// I'm trying to pick the active route,
	// then jump 2 lines and get the row
	// Not using regex because output is quite standard from Windows XP to 8 (NEEDS TESTING)
	//
	// If multiple default gateways are present, then the one with the lowest metric is returned.
	type gatewayEntry struct {
		gateway string
		iface   string
		metric  int
	}

	defaultRoutes := make([]gatewayEntry, 0, 2)
	lines := strings.Split(string(output), "\n")
	sep := 0
	var sectionTitle string
	for idx, line := range lines {
		if sep == 2 && !strings.HasPrefix(line, "=======") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				sectionTitle = trimmed
			}
		}
		if sep == 3 {
			if strings.Contains(sectionTitle, "IPv6") && !strings.Contains(sectionTitle, "IPv4") {
				return nil, &ErrNoGateway{}
			}
			// We just entered the 2nd section containing "Active Routes:"
			if len(lines) <= idx+2 {
				return nil, &ErrNoGateway{}
			}

			inputLine := lines[idx+2]
			if strings.HasPrefix(inputLine, "=======") {
				// End of routes
				break
			}
			// Real Windows prints "Active Routes:\n  None\nPersistent Routes:" when empty.
			if strings.HasSuffix(strings.TrimSpace(inputLine), ":") && !strings.HasPrefix(lines[idx+1], "=======") {
				break
			}
			fields := strings.Fields(inputLine)
			if len(fields) < 5 || !isIPv4(fields[0]) || !isIPv4(fields[1]) {
				return nil, &ErrCantParse{}
			}

			if fields[0] != "0.0.0.0" {
				// Routes to 0.0.0.0 are listed first
				// so we are done
				break
			}
			if fields[1] != "0.0.0.0" {
				continue
			}

			// Destination, netmask, interface, and metric are each a single token;
			// localized "On-link" gateways can span multiple tokens in any encoding.
			gateway := strings.Join(fields[2:len(fields)-2], " ")
			iface := fields[len(fields)-2]
			metric, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil {
				return nil, err
			}

			defaultRoutes = append(defaultRoutes, gatewayEntry{
				gateway: gateway,
				iface:   iface,
				metric:  metric,
			})
		}
		if strings.HasPrefix(line, "=======") {
			sep++
			continue
		}
	}

	if sep == 0 {
		// We saw no separator lines, so input must have been garbage.
		return nil, &ErrCantParse{}
	}

	if len(defaultRoutes) == 0 {
		return nil, &ErrNoGateway{}
	}

	slices.SortStableFunc(defaultRoutes,
		func(a, b gatewayEntry) int {
			return cmp.Compare(a.metric, b.metric)
		})

	result := make([]windowsRouteStruct, 0, len(defaultRoutes))
	for _, defaultRoute := range defaultRoutes {
		result = append(result, windowsRouteStruct{
			Gateway:   defaultRoute.gateway,
			Interface: defaultRoute.iface,
		})
	}
	return result, nil
}

func parseToLinuxRouteStructs(output []byte) ([]linuxRouteStruct, error) {
	// parseLinuxProcNetRoute parses the route file located at /proc/net/route
	// and returns the IP address of the default gateway. The default gateway
	// is the one with Destination value of 0.0.0.0.
	//
	// The Linux route file has the following format:
	//
	// $ cat /proc/net/route
	//
	// Iface   Destination Gateway     Flags   RefCnt  Use Metric  Mask
	// eno1    00000000    C900A8C0    0003    0   0   100 00000000    0   00
	// eno1    0000A8C0    00000000    0001    0   0   100 00FFFFFF    0   00
	const (
		sep              = "\t"   // field separator
		destinationField = 1      // field containing hex destination address
		gatewayField     = 2      // field containing hex gateway address
		flagsField       = 3      // field containing hex route flags
		metricField      = 6      // field containing decimal route metric
		maskField        = 7      // field containing hex mask
		rtfUp            = 0x0001 // RTF_UP
		rtfReject        = 0x0200 // RTF_REJECT
	)
	scanner := bufio.NewScanner(bytes.NewReader(output))

	// Skip header line
	if !scanner.Scan() {
		err := scanner.Err()
		if err == nil {
			return nil, &ErrNoGateway{}
		}

		return nil, err
	}

	var result []linuxRouteStruct
	for scanner.Scan() {
		row := scanner.Text()
		tokens := strings.Split(row, sep)
		if len(tokens) < 11 {
			return nil, &ErrInvalidRouteFileFormat{row: row}
		}

		// The default interface is the one that's 0 for both destination and mask.
		if !(tokens[destinationField] == "00000000" && tokens[maskField] == "00000000") {
			continue
		}

		// Skip wildcard/unreachable routes and routes that are down or rejected.
		if tokens[0] == "*" {
			continue
		}
		flags, err := strconv.ParseUint(tokens[flagsField], 16, 32)
		if err != nil || flags&rtfUp == 0 || flags&rtfReject != 0 {
			continue
		}

		metric, err := strconv.ParseUint(tokens[metricField], 10, 64)
		if err != nil {
			continue
		}

		result = append(result, linuxRouteStruct{
			Iface:   tokens[0],
			Gateway: tokens[gatewayField],
			metric:  metric,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, &ErrNoGateway{}
	}
	slices.SortStableFunc(result, func(a, b linuxRouteStruct) int {
		return cmp.Compare(a.metric, b.metric)
	})
	return result, nil
}

func parseWindowsGatewayIPs(output []byte) ([]net.IP, error) {
	parsedOutputs, err := parseToWindowsRouteStruct(output)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(parsedOutputs))
	result := make([]net.IP, 0, len(parsedOutputs))
	for _, parsedOutput := range parsedOutputs {
		// Skip "On-link" (localized text) and non-IPv4 gateways.
		ip := net.ParseIP(parsedOutput.Gateway)
		if ip == nil || ip.To4() == nil {
			continue
		}
		key := ip.String()
		if !seen[key] {
			seen[key] = true
			result = append(result, ip)
		}
	}
	if len(result) == 0 {
		return nil, &ErrNoGateway{}
	}
	return result, nil
}

func parseWindowsInterfaceIP(output []byte) ([]net.IP, error) {
	parsedOutputs, err := parseToWindowsRouteStruct(output)
	if err != nil {
		return nil, err
	}

	result := make([]net.IP, 0, len(parsedOutputs))
	for _, parsedOutput := range parsedOutputs {
		// Skip "On-link" gateways to stay consistent with parseWindowsGatewayIPs.
		gw := net.ParseIP(parsedOutput.Gateway)
		if gw == nil || gw.To4() == nil {
			continue
		}
		ip := net.ParseIP(parsedOutput.Interface)
		if ip == nil {
			return nil, &ErrCantParse{}
		}
		result = append(result, ip)
	}
	if len(result) == 0 {
		return nil, &ErrNoGateway{}
	}
	return result, nil
}

type windowsIPv6Route struct {
	ifIndex int
	metric  int
	gateway net.IP
}

func parseWindowsIPv6Routes(output []byte) ([]windowsIPv6Route, error) {
	// Windows IPv6 route table format (from 'route print -6'):
	//
	// ===========================================================================
	// IPv6 Route Table
	// ===========================================================================
	// Active Routes:
	//  If Metric Network Destination      Gateway
	//  12    281  ::/0                    fe80::1
	//  12    281  ::1/128                 On-link
	// ===========================================================================
	//
	// Section headings are localized, so locate the last non-dotted "IPv6"
	// table title immediately followed by a "====" separator and read only its
	// first colon-terminated subsection (Active Routes). Parse numeric route
	// rows before checking trailing colons so gateways ending in "::" are not
	// mistaken for subsection headings.
	lines := strings.Split(string(output), "\n")
	sawIPv6 := false
	inIPv6 := false
	ipv6Sep := 0
	subsections := 0
	var routes []windowsIPv6Route

	for i, line := range lines {
		line = strings.TrimSpace(line)

		if !strings.Contains(line, "...") && strings.Contains(line, "IPv6") && i+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i+1]), "====") {
			sawIPv6 = true
			inIPv6 = true
			ipv6Sep = 0
			subsections = 0
			routes = nil
			continue
		}

		if !inIPv6 {
			continue
		}

		if strings.HasPrefix(line, "====") {
			ipv6Sep++
			if ipv6Sep >= 2 {
				inIPv6 = false
			}
			continue
		}

		if ipv6Sep != 1 {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) >= 4 {
			if ifIndex, err1 := strconv.Atoi(fields[0]); err1 == nil {
				if metric, err2 := strconv.Atoi(fields[1]); err2 == nil {
					if fields[2] == "::/0" {
						// Strip any IPv6 zone ID suffix and skip "On-link" or non-IPv6/unspecified gateways.
						gatewayStr, _, _ := strings.Cut(fields[3], "%")
						ip := net.ParseIP(gatewayStr)
						if ip != nil && ip.To4() == nil && !ip.IsUnspecified() {
							routes = append(routes, windowsIPv6Route{
								ifIndex: ifIndex,
								metric:  metric,
								gateway: ip,
							})
						}
					}
					continue
				}
			}
		}

		if strings.HasSuffix(line, ":") || strings.HasSuffix(line, "：") {
			subsections++
			if subsections >= 2 {
				// Entered Persistent Routes without an intervening separator.
				inIPv6 = false
			}
			continue
		}
	}

	if !sawIPv6 {
		return nil, &ErrCantParse{}
	}
	if len(routes) == 0 {
		return nil, &ErrNoGateway{}
	}

	slices.SortStableFunc(routes, func(a, b windowsIPv6Route) int {
		return cmp.Compare(a.metric, b.metric)
	})
	return routes, nil
}

func parseWindowsIPv6GatewayIPs(output []byte) ([]net.IP, error) {
	routes, err := parseWindowsIPv6Routes(output)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(routes))
	result := make([]net.IP, 0, len(routes))
	for _, r := range routes {
		key := r.gateway.String()
		if !seen[key] {
			seen[key] = true
			result = append(result, r.gateway)
		}
	}
	return result, nil
}

func parseWindowsIPv6InterfaceIP(output []byte) (net.IP, error) {
	return parseWindowsIPv6InterfaceIPImpl(output, &interfaceGetterImpl{})
}

func parseWindowsIPv6InterfaceIPImpl(output []byte, ifaceGetter interfaceGetter) (net.IP, error) {
	routes, err := parseWindowsIPv6Routes(output)
	if err != nil {
		return nil, err
	}

	for _, r := range routes {
		if r.ifIndex > 0 {
			return getInterfaceIP6ByIndex(r.ifIndex, ifaceGetter)
		}
	}
	return nil, &ErrNoGateway{}
}

func parseLinuxGatewayIPs(output []byte) ([]net.IP, error) {
	parsedStructs, err := parseToLinuxRouteStructs(output)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(parsedStructs))
	result := make([]net.IP, 0, len(parsedStructs))
	for _, parsedStruct := range parsedStructs {
		// cast hex address to uint32
		d, err := strconv.ParseUint(parsedStruct.Gateway, 16, 32)
		if err != nil {
			return nil, fmt.Errorf(
				"parsing default interface address field hex %q: %w",
				parsedStruct.Gateway,
				err,
			)
		}
		// Linux prints __be32 with %08X in host byte order.
		ipd32 := make(net.IP, 4)
		binary.NativeEndian.PutUint32(ipd32, uint32(d))
		key := ipd32.String()
		if !seen[key] {
			seen[key] = true
			result = append(result, ipd32)
		}
	}
	return result, nil
}

func parseLinuxInterfaceIP(output []byte) (net.IP, error) {
	// Return the first IPv4 address we encounter.
	return parseLinuxInterfaceIPImpl(output, &interfaceGetterImpl{})
}

func parseLinuxInterfaceIPImpl(output []byte, ifaceGetter interfaceGetter) (net.IP, error) {
	// Mockable implemenation
	parsedStructs, err := parseToLinuxRouteStructs(output)
	if err != nil {
		return nil, err
	}

	return getInterfaceIP4(parsedStructs[0].Iface, ifaceGetter)
}

// linuxIPv6RouteStruct represents a parsed entry from /proc/net/ipv6_route
type linuxIPv6RouteStruct struct {
	// Name of interface
	Iface string

	// 32-character hex string representing 128-bit IPv6 address
	Gateway string

	metric uint64
}

func parseToLinuxIPv6RouteStructs(output []byte) ([]linuxIPv6RouteStruct, error) {
	// Parse /proc/net/ipv6_route which has the format:
	//
	// dest dest_prefix src src_prefix nexthop metric refcnt use flags iface
	// 00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000242acfffe110003 00000064 00000000 00000000 00000003 eth0
	//
	// Fields are space-separated. All hex values.
	// The default route has destination and source prefix lengths of 00.
	const (
		destinationField     = 0
		destinationPrefField = 1
		srcPrefField         = 3
		gatewayField         = 4
		metricField          = 5
		flagsField           = 8
		ifaceField           = 9
		allZeros             = "00000000000000000000000000000000"
		rtfUp                = 0x0001
		rtfReject            = 0x0200
	)
	scanner := bufio.NewScanner(bytes.NewReader(output))

	var result []linuxIPv6RouteStruct
	for scanner.Scan() {
		row := scanner.Text()
		fields := strings.Fields(row)
		if len(fields) < 10 {
			continue
		}

		// Default route: destination is all zeros, destination and source prefix lengths are 00
		if fields[destinationField] != allZeros || fields[destinationPrefField] != "00" || fields[srcPrefField] != "00" {
			continue
		}

		// Skip if gateway is also all zeros (no real gateway)
		if fields[gatewayField] == allZeros {
			continue
		}

		flags, err := strconv.ParseUint(fields[flagsField], 16, 32)
		if err != nil || flags&rtfUp == 0 || flags&rtfReject != 0 {
			continue
		}

		metric, err := strconv.ParseUint(fields[metricField], 16, 64)
		if err != nil {
			continue
		}

		result = append(result, linuxIPv6RouteStruct{
			Iface:   fields[ifaceField],
			Gateway: fields[gatewayField],
			metric:  metric,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, &ErrNoGateway{}
	}
	slices.SortStableFunc(result, func(a, b linuxIPv6RouteStruct) int {
		return cmp.Compare(a.metric, b.metric)
	})
	return result, nil
}

func parseIPv6Hex(hexStr string) (net.IP, error) {
	if len(hexStr) != 32 {
		return nil, fmt.Errorf("invalid IPv6 hex string length: %d", len(hexStr))
	}
	b, err := hex.DecodeString(hexStr)
	if err != nil {
		return nil, fmt.Errorf("parsing IPv6 hex %q: %w", hexStr, err)
	}
	return net.IP(b), nil
}

func parseLinuxIPv6GatewayIPs(output []byte) ([]net.IP, error) {
	parsedStructs, err := parseToLinuxIPv6RouteStructs(output)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	result := make([]net.IP, 0, len(parsedStructs))
	for _, parsedStruct := range parsedStructs {
		ip, err := parseIPv6Hex(parsedStruct.Gateway)
		if err != nil {
			return nil, err
		}
		key := ip.String()
		if !seen[key] {
			seen[key] = true
			result = append(result, ip)
		}
	}
	return result, nil
}

func parseLinuxIPv6InterfaceIP(output []byte) (net.IP, error) {
	return parseLinuxIPv6InterfaceIPImpl(output, &interfaceGetterImpl{})
}

func parseLinuxIPv6InterfaceIPImpl(output []byte, ifaceGetter interfaceGetter) (net.IP, error) {
	parsedStructs, err := parseToLinuxIPv6RouteStructs(output)
	if err != nil {
		return nil, err
	}

	return getInterfaceIP6(parsedStructs[0].Iface, ifaceGetter)
}

func parseUnixInterfaceIP(output []byte) (net.IP, error) {
	// Return the first IPv4 address we encounter.
	return parseUnixInterfaceIPImpl(output, &interfaceGetterImpl{})
}

func parseUnixInterfaceIPImpl(output []byte, ifaceGetter interfaceGetter) (net.IP, error) {
	parsedStructs, err := parseNetstatToRouteStruct(output)
	if err != nil {
		return nil, err
	}

	for _, s := range parsedStructs {
		if s.Iface == "" {
			continue
		}
		// Reject IPv6 gateways (e.g. IPv6-only Solaris output) while keeping
		// non-IP placeholder gateways tolerated by existing tests.
		if ip := net.ParseIP(s.Gateway); ip != nil && ip.To4() == nil {
			continue
		}
		return getInterfaceIP4(s.Iface, ifaceGetter)
	}
	return nil, &ErrNoGateway{}
}

func getInterfaceIP4(name string, ifaceGetter interfaceGetter) (net.IP, error) {
	// Given interface name and an interface to "net" package
	// lookup ip4 for the given interface
	iface, err := ifaceGetter.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	return findInterfaceIP4(iface, name, ifaceGetter)
}

func getInterfaceIP4ByIndex(index int, ifaceGetter interfaceGetter) (net.IP, error) {
	iface, err := ifaceGetter.InterfaceByIndex(index)
	if err != nil {
		return nil, err
	}
	label := any(index)
	if iface.Name != "" {
		label = iface.Name
	}
	return findInterfaceIP4(iface, label, ifaceGetter)
}

func findInterfaceIP4(iface *net.Interface, label any, ifaceGetter interfaceGetter) (net.IP, error) {
	addrs, err := ifaceGetter.Addrs(iface)
	if err != nil {
		return nil, err
	}

	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}

		ip := ipnet.IP.To4()
		if ip != nil {
			return ip, nil
		}
	}

	return nil, fmt.Errorf("no IPv4 address found for interface %v", label)
}

func parseUnixInterfaceIPv6Impl(output []byte, ifaceGetter interfaceGetter) (net.IP, error) {
	idx := bytes.Index(output, []byte("Internet6:"))
	if idx == -1 {
		return nil, &ErrNoGateway{}
	}
	parsedStructs, err := parseNetstatToRouteStruct(output[idx:])
	if err != nil {
		return nil, err
	}

	return getInterfaceIP6(parsedStructs[0].Iface, ifaceGetter)
}

func getInterfaceIP6(name string, ifaceGetter interfaceGetter) (net.IP, error) {
	// Given interface name and an interface to "net" package
	// lookup ip6 for the given interface
	iface, err := ifaceGetter.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	return findInterfaceIP6(iface, name, ifaceGetter)
}

func getInterfaceIP6ByIndex(index int, ifaceGetter interfaceGetter) (net.IP, error) {
	iface, err := ifaceGetter.InterfaceByIndex(index)
	if err != nil {
		return nil, err
	}
	label := any(index)
	if iface.Name != "" {
		label = iface.Name
	}
	return findInterfaceIP6(iface, label, ifaceGetter)
}

func findInterfaceIP6(iface *net.Interface, label any, ifaceGetter interfaceGetter) (net.IP, error) {
	addrs, err := ifaceGetter.Addrs(iface)
	if err != nil {
		return nil, err
	}

	var linkLocal net.IP
	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}

		// Skip IPv4 addresses
		if ipnet.IP.To4() != nil {
			continue
		}

		ip := ipnet.IP.To16()
		if ip == nil {
			continue
		}
		if ip.IsGlobalUnicast() {
			return ip, nil
		}
		if linkLocal == nil {
			linkLocal = ip
		}
	}

	// Fall back to link-local if no global address found
	if linkLocal != nil {
		return linkLocal, nil
	}

	return nil, fmt.Errorf("no IPv6 address found for interface %v", label)
}

func parseUnixGatewayIPs(output []byte) ([]net.IP, error) {
	// Extract default gateway IP from netstat route table
	parsedStructs, err := parseNetstatToRouteStruct(output)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(parsedStructs))
	result := make([]net.IP, 0, len(parsedStructs))
	for _, parsedStruct := range parsedStructs {
		ip := net.ParseIP(parsedStruct.Gateway)
		if ip == nil {
			return nil, &ErrCantParse{}
		}
		if ip.To4() == nil {
			continue
		}
		key := ip.String()
		if !seen[key] {
			seen[key] = true
			result = append(result, ip)
		}
	}
	if len(result) == 0 {
		return nil, &ErrNoGateway{}
	}
	return result, nil
}

// Parse any netstat -rn output
func parseNetstatToRouteStruct(output []byte) ([]unixRouteStruct, error) {
	startLine, nsFields := discoverFields(output)

	if startLine == -1 {
		// Unable to find required column headers in netstat output
		return nil, &ErrCantParse{}
	}

	dstIdx := nsFields[ns_destination]
	flagsIdx := nsFields[ns_flags]
	gwIdx := nsFields[ns_gateway]
	ifaceIdx := nsFields[ns_netif]
	minFields := max(3, dstIdx+1, flagsIdx+1, gwIdx+1)

	outputLines := strings.Split(string(output), "\n")

	var result []unixRouteStruct
	sawEntry := false
	for lineNo, line := range outputLines {
		if lineNo <= startLine || strings.Contains(line, "-----") {
			// Skip until past column headers and heading underlines (solaris)
			continue
		}

		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if sawEntry {
				break
			}
			continue
		}
		if strings.HasPrefix(trimmed, "Internet") || strings.HasPrefix(trimmed, "Routing Table:") {
			break
		}

		fields := strings.Fields(trimmed)
		if len(fields) < minFields {
			if len(result) > 0 {
				break
			}
			continue
		}
		sawEntry = true

		flags := fields[flagsIdx]
		if fields[dstIdx] == "default" && flagsContain(flags, "U", "G") && !flagsContain(flags, "R") && !flagsContain(flags, "B") {
			iface := ""
			if ifaceIdx < len(fields) {
				iface = fields[ifaceIdx]
			}
			result = append(result, unixRouteStruct{
				Iface:   iface,
				Gateway: fields[gwIdx],
			})
		}
	}
	if len(result) == 0 {
		return nil, &ErrNoGateway{}
	}
	return result, nil
}

func parseSolarisIPv6GatewayIPs(output []byte) ([]net.IP, error) {
	// Solaris netstat -rn output has a section "Routing Table: IPv6"
	idx := bytes.Index(output, []byte("Routing Table: IPv6"))
	if idx == -1 {
		return nil, &ErrNoGateway{}
	}
	output = output[idx:]

	parsedStructs, err := parseNetstatToRouteStruct(output)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(parsedStructs))
	result := make([]net.IP, 0, len(parsedStructs))
	for _, parsedStruct := range parsedStructs {
		ip := net.ParseIP(parsedStruct.Gateway)
		if ip == nil || ip.To4() != nil || ip.IsUnspecified() {
			continue
		}
		key := ip.String()
		if !seen[key] {
			seen[key] = true
			result = append(result, ip)
		}
	}
	if len(result) == 0 {
		return nil, &ErrNoGateway{}
	}
	return result, nil
}

func parseSolarisIPv6InterfaceIP(output []byte) (net.IP, error) {
	return parseSolarisIPv6InterfaceIPImpl(output, &interfaceGetterImpl{})
}

func parseSolarisIPv6InterfaceIPImpl(output []byte, ifaceGetter interfaceGetter) (net.IP, error) {
	idx := bytes.Index(output, []byte("Routing Table: IPv6"))
	if idx == -1 {
		return nil, &ErrNoGateway{}
	}
	output = output[idx:]

	parsedStructs, err := parseNetstatToRouteStruct(output)
	if err != nil {
		return nil, err
	}

	for _, s := range parsedStructs {
		if s.Iface == "" {
			continue
		}
		ip := net.ParseIP(s.Gateway)
		if ip == nil || ip.To4() != nil || ip.IsUnspecified() {
			continue
		}
		return getInterfaceIP6(s.Iface, ifaceGetter)
	}
	return nil, &ErrNoGateway{}
}

// Linux Netlink UAPI constants (endian-independent wire format without unsafe).
const (
	nlmsgHdrLen   = 16
	nlmsgError    = 2
	nlmsgDone     = 3
	rtmNewRoute   = 24
	rtMsgLen      = 12
	rtAttrHdrLen  = 4
	nlAFInet      = 2
	nlAFInet6     = 10
	rtTableUnspec = 0
	rtTableMain   = 254
	rtnUnicast    = 1
	rtaDst        = 1
	rtaOif        = 4
	rtaGateway    = 5
	rtaPriority   = 6
	rtaMultipath  = 9
	rtaTable      = 15
	rtnhHdrLen    = 8
	rtnhFDead     = 0x1
	nlmFDumpIntr  = 0x10
)

var errDumpInterrupted = errors.New("netlink dump interrupted")

type linuxNetlinkRoute struct {
	Gateway  net.IP
	OifIndex int
	Priority uint32
}

func nlAlign4(n int) int {
	return (n + 3) &^ 3
}

// parseLinuxNetlinkDefaultRoutes extracts default gateway routes from a Linux
// RTM_GETROUTE Netlink RIB dump, sorted ascending by route metric (RTA_PRIORITY).
func parseLinuxNetlinkDefaultRoutes(rib []byte, family uint8) ([]linuxNetlinkRoute, error) {
	var ipLen int
	switch family {
	case nlAFInet:
		ipLen = net.IPv4len
	case nlAFInet6:
		ipLen = net.IPv6len
	default:
		return nil, &ErrCantParse{}
	}

	var routes []linuxNetlinkRoute
	var policyTable uint32
	var policyRoutes []linuxNetlinkRoute
	b := rib
	for len(b) >= nlmsgHdrLen {
		msgLen := int(binary.NativeEndian.Uint32(b[0:4]))
		msgType := binary.NativeEndian.Uint16(b[4:6])
		msgFlags := binary.NativeEndian.Uint16(b[6:8])
		if msgFlags&nlmFDumpIntr != 0 {
			return nil, errDumpInterrupted
		}
		if msgLen < nlmsgHdrLen || msgLen > len(b) {
			return nil, &ErrCantParse{}
		}
		data := b[nlmsgHdrLen:msgLen]
		aligned := nlAlign4(msgLen)
		if aligned >= len(b) {
			b = nil
		} else {
			b = b[aligned:]
		}

		if msgType == nlmsgDone {
			if len(data) >= 4 && int32(binary.NativeEndian.Uint32(data[0:4])) != 0 {
				return nil, &ErrCantParse{}
			}
			break
		}
		if msgType == nlmsgError {
			return nil, &ErrCantParse{}
		}
		if msgType != rtmNewRoute {
			continue
		}
		if len(data) < rtMsgLen {
			return nil, &ErrCantParse{}
		}

		rtFamily := data[0]
		dstLen := data[1]
		srcLen := data[2]
		rtTos := data[3]
		table := uint32(data[4])
		rtType := data[7]
		rtFlags := binary.NativeEndian.Uint32(data[8:12])
		if rtFamily != family || dstLen != 0 || srcLen != 0 || rtTos != 0 || rtType != rtnUnicast || rtFlags&rtnhFDead != 0 {
			continue
		}

		var (
			gateway    net.IP
			oifIndex   int
			priority   uint32
			nonZeroDst bool
			mpRoutes   []linuxNetlinkRoute
		)

		ab := data[rtMsgLen:]
		for len(ab) >= rtAttrHdrLen {
			attrLen := int(binary.NativeEndian.Uint16(ab[0:2]))
			attrType := binary.NativeEndian.Uint16(ab[2:4]) & 0x3fff
			if attrLen < rtAttrHdrLen || attrLen > len(ab) {
				return nil, &ErrCantParse{}
			}
			val := ab[rtAttrHdrLen:attrLen]
			aAligned := nlAlign4(attrLen)
			if aAligned >= len(ab) {
				ab = nil
			} else {
				ab = ab[aAligned:]
			}

			switch attrType {
			case rtaTable:
				if len(val) == 4 {
					table = binary.NativeEndian.Uint32(val)
				}
			case rtaDst:
				for _, v := range val {
					if v != 0 {
						nonZeroDst = true
						break
					}
				}
			case rtaGateway:
				if len(val) == ipLen {
					gateway = make(net.IP, ipLen)
					copy(gateway, val)
				}
			case rtaOif:
				if len(val) == 4 {
					oifIndex = int(binary.NativeEndian.Uint32(val))
				}
			case rtaPriority:
				if len(val) == 4 {
					priority = binary.NativeEndian.Uint32(val)
				}
			case rtaMultipath:
				hops, err := parseNetlinkMultipath(val, family, ipLen)
				if err != nil {
					return nil, err
				}
				mpRoutes = append(mpRoutes, hops...)
			}
		}
		if len(ab) > 0 {
			return nil, &ErrCantParse{}
		}

		if nonZeroDst {
			continue
		}

		var parsed []linuxNetlinkRoute
		if gateway != nil && !(family == nlAFInet6 && gateway.IsUnspecified()) {
			parsed = append(parsed, linuxNetlinkRoute{
				Gateway:  gateway,
				OifIndex: oifIndex,
				Priority: priority,
			})
		} else if len(mpRoutes) > 0 {
			for _, h := range mpRoutes {
				h.Priority = priority
				parsed = append(parsed, h)
			}
		}
		if len(parsed) == 0 {
			continue
		}
		if table == rtTableMain {
			routes = append(routes, parsed...)
			continue
		}
		// Android keeps the default route in a per-network policy table
		// (selected by uid/fwmark rules) rather than in main. Remember the
		// lowest-numbered non-main table as a fallback for when main has no
		// default route at all.
		if len(policyRoutes) == 0 || table < policyTable {
			policyTable = table
			policyRoutes = parsed
		} else if table == policyTable {
			policyRoutes = append(policyRoutes, parsed...)
		}
	}
	if len(b) > 0 {
		return nil, &ErrCantParse{}
	}

	if len(routes) == 0 {
		routes = policyRoutes
	}
	if len(routes) == 0 {
		return nil, &ErrNoGateway{}
	}

	slices.SortStableFunc(routes, func(a, b linuxNetlinkRoute) int {
		return cmp.Compare(a.Priority, b.Priority)
	})

	return routes, nil
}

func parseNetlinkMultipath(b []byte, family uint8, ipLen int) ([]linuxNetlinkRoute, error) {
	var hops []linuxNetlinkRoute
	for len(b) >= rtnhHdrLen {
		rtnhLen := int(binary.NativeEndian.Uint16(b[0:2]))
		rtnhFlags := b[2]
		rtnhIfindex := int(int32(binary.NativeEndian.Uint32(b[4:8])))
		if rtnhLen < rtnhHdrLen || rtnhLen > len(b) {
			return nil, &ErrCantParse{}
		}
		ab := b[rtnhHdrLen:rtnhLen]
		aligned := nlAlign4(rtnhLen)
		if aligned >= len(b) {
			b = nil
		} else {
			b = b[aligned:]
		}
		if rtnhFlags&rtnhFDead != 0 {
			continue
		}
		var gw net.IP
		for len(ab) >= rtAttrHdrLen {
			attrLen := int(binary.NativeEndian.Uint16(ab[0:2]))
			attrType := binary.NativeEndian.Uint16(ab[2:4]) & 0x3fff
			if attrLen < rtAttrHdrLen || attrLen > len(ab) {
				return nil, &ErrCantParse{}
			}
			val := ab[rtAttrHdrLen:attrLen]
			aAligned := nlAlign4(attrLen)
			if aAligned >= len(ab) {
				ab = nil
			} else {
				ab = ab[aAligned:]
			}
			if attrType == rtaGateway && len(val) == ipLen {
				gw = make(net.IP, ipLen)
				copy(gw, val)
			}
		}
		if len(ab) > 0 {
			return nil, &ErrCantParse{}
		}
		if gw != nil && !(family == nlAFInet6 && gw.IsUnspecified()) {
			hops = append(hops, linuxNetlinkRoute{
				Gateway:  gw,
				OifIndex: rtnhIfindex,
			})
		}
	}
	if len(b) > 0 {
		return nil, &ErrCantParse{}
	}
	return hops, nil
}

func parseLinuxNetlinkGatewayIPsByFamily(rib []byte, family uint8) ([]net.IP, error) {
	routes, err := parseLinuxNetlinkDefaultRoutes(rib, family)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(routes))
	result := make([]net.IP, 0, len(routes))
	for _, r := range routes {
		key := r.Gateway.String()
		if !seen[key] {
			seen[key] = true
			result = append(result, r.Gateway)
		}
	}
	return result, nil
}

func parseLinuxNetlinkGatewayIPs(rib []byte) ([]net.IP, error) {
	return parseLinuxNetlinkGatewayIPsByFamily(rib, nlAFInet)
}

func parseLinuxNetlinkIPv6GatewayIPs(rib []byte) ([]net.IP, error) {
	return parseLinuxNetlinkGatewayIPsByFamily(rib, nlAFInet6)
}

func parseLinuxNetlinkInterfaceIP(rib []byte) (net.IP, error) {
	return parseLinuxNetlinkInterfaceIPImpl(rib, &interfaceGetterImpl{})
}

func parseLinuxNetlinkInterfaceIPImpl(rib []byte, ifaceGetter interfaceGetter) (net.IP, error) {
	routes, err := parseLinuxNetlinkDefaultRoutes(rib, nlAFInet)
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		if r.OifIndex > 0 {
			return getInterfaceIP4ByIndex(r.OifIndex, ifaceGetter)
		}
	}
	return nil, &ErrNoGateway{}
}

func parseLinuxNetlinkIPv6InterfaceIP(rib []byte) (net.IP, error) {
	return parseLinuxNetlinkIPv6InterfaceIPImpl(rib, &interfaceGetterImpl{})
}

func parseLinuxNetlinkIPv6InterfaceIPImpl(rib []byte, ifaceGetter interfaceGetter) (net.IP, error) {
	routes, err := parseLinuxNetlinkDefaultRoutes(rib, nlAFInet6)
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		if r.OifIndex > 0 {
			return getInterfaceIP6ByIndex(r.OifIndex, ifaceGetter)
		}
	}
	return nil, &ErrNoGateway{}
}
